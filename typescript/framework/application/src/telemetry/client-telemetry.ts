import { runInContext, tryContext } from '@putnami/runtime';
import type { TelemetryAttributes } from './telemetry.collector';
import type { SpanShape } from './span-conventions';
import { getCollector } from './telemetry.utils';
import { getTraceSampler } from './trace-sampling';

const TRACEPARENT = /^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$/;
/**
 * The header a client copies its traceparent value into. Proxies leave it
 * alone, so a server still finds the client span when a proxy rewrote the
 * parent ID of traceparent. Pinned with the rule that reads it by
 * protocols/telemetry/fixtures/conventions/proxy-safe-traceparent.json.
 */
export const PUTNAMI_TRACEPARENT_HEADER = 'x-putnami-traceparent';
const ZERO_TRACE_ID = '00000000000000000000000000000000';
const ZERO_SPAN_ID = '0000000000000000';
const MAX_TRACESTATE_LENGTH = 512;
const MAX_BAGGAGE_LENGTH = 8192;
/** OTLP span kinds. */
const SPAN_KINDS = { internal: 1, server: 2, client: 3, producer: 4, consumer: 5 } as const;

export interface TelemetryTraceContext {
  traceId: string;
  spanId: string;
  traceFlags: string;
  tracestate?: string;
  baggage?: string;
}

interface AmbientTelemetryContext extends Record<string, unknown> {
  __putnamiTrace?: TelemetryTraceContext;
}

export interface TelemetrySpanOptions {
  name: string;
  /** `internal` is a step inside the current service, such as reading the session. */
  kind: 'internal' | 'server' | 'client' | 'producer' | 'consumer';
  attributes?: TelemetryAttributes;
  /** Standard W3C headers on an inbound request. */
  remoteHeaders?: Headers;
  /** A parent read from another carrier, such as the attributes of an event. */
  remoteContext?: TelemetryTraceContext;
  /** Without a remote parent, start a new root instead of a child of the ambient span. */
  newRoot?: boolean;
  /**
   * The ids a request took at entry (telemetry/request-logs): a server span
   * adopts the span id, and the trace id when it has no parent on another
   * trace.
   */
  ids?: { readonly traceId: string; readonly spanId: string };
  /**
   * The status of a span that finishes without a code: `ok` by default, or
   * `unset`, as the sub-resource span conventions of protocols/telemetry ask.
   */
  successStatus?: 'ok' | 'unset';
}

export interface TelemetrySpanResult {
  attributes?: TelemetryAttributes;
  /** Stable local framework code. Untrusted remote messages are never accepted. */
  code?: string;
  /**
   * The span as a sub-resource convention pins it: its name, kind, attributes
   * and status replace the ones the span started with, and a span without a
   * status ends unset rather than ok.
   */
  shape?: SpanShape;
}

export interface ActiveTelemetrySpan {
  readonly context: TelemetryTraceContext;
  /**
   * Runs the action in a child of the current context, with this span as its
   * parent. Writes to the context stay in that child: use it for work that
   * runs alongside siblings, such as a client attempt.
   */
  run<T>(action: () => T | Promise<T>): T | Promise<T>;
  /**
   * Runs a sequential step of the current context with this span as its
   * parent, then restores the previous parent. The step reads and writes the
   * context itself, so what it sets there, such as a cookie or a DI scope,
   * stays for the rest of the request. The context holds one parent at a
   * time: await the step, and give work the step does not await its own
   * span through run().
   */
  within<T>(action: () => Promise<T>): Promise<T>;
  inject(headers: Headers): void;
  finish(result?: TelemetrySpanResult): void;
}

/**
 * Start a dependency-free W3C span backed by the active Putnami collector.
 *
 * A span with a parent, remote or ambient, takes the parent's sampled flag. A
 * root span asks the trace sampler the telemetry plugin installs; without one
 * it is sampled. Under the sampler's parent policy `decide`, a span whose
 * `remoteHeaders` parent came from outside also asks the sampler, and keeps
 * the parent's trace ID. The span records only when sampled, and injects its
 * flag either way, so the services it calls follow its decision.
 */
export function startTelemetrySpan(options: TelemetrySpanOptions): ActiveTelemetrySpan {
  const ambient = tryContext<AmbientTelemetryContext>();
  const fromHeaders =
    options.remoteContext === undefined && options.remoteHeaders ? readRemoteParent(options.remoteHeaders) : undefined;
  const remote = options.remoteContext ?? fromHeaders?.context;
  const parent = remote ?? (options.newRoot ? undefined : ambient?.__putnamiTrace);
  const ids = options.ids;
  const traceId = parent?.traceId ?? ids?.traceId ?? randomHex(16);
  const decides = !parent || (fromHeaders?.outside === true && getTraceSampler()?.decidesOutsideParents() === true);
  const context: TelemetryTraceContext = {
    traceId,
    spanId: ids !== undefined && ids.traceId === traceId ? ids.spanId : randomHex(8),
    traceFlags: parent && !decides ? parent.traceFlags : rootTraceFlags(traceId),
  };
  if (parent?.tracestate) context.tracestate = parent.tracestate;
  if (parent?.baggage) context.baggage = parent.baggage;
  const started = Date.now();
  let finished = false;

  return {
    context,
    run: <T>(action: () => T | Promise<T>): T | Promise<T> => {
      const inherited = tryContext<AmbientTelemetryContext>();
      const derived = Object.assign(Object.create(inherited ?? null) as AmbientTelemetryContext, {
        __putnamiTrace: context,
        traceId: context.traceId,
      });
      return runInContext(derived, action);
    },
    within: async <T>(action: () => Promise<T>): Promise<T> => {
      const target = tryContext<AmbientTelemetryContext>();
      if (!target) return action();
      const previous = target.__putnamiTrace;
      target.__putnamiTrace = context;
      try {
        return await action();
      } finally {
        target.__putnamiTrace = previous;
      }
    },
    inject: (headers) => injectContext(headers, context),
    finish: (result = {}) => {
      if (finished) return;
      finished = true;
      if (!isSampled(context.traceFlags)) return;
      const shape = result.shape;
      if (shape) {
        getCollector()?.addSpan({
          traceId: context.traceId,
          spanId: context.spanId,
          ...(parent?.spanId ? { parentSpanId: parent.spanId } : {}),
          name: shape.name,
          kind: shape.kind,
          startTimeUnixNano: nanoFromMillis(started),
          endTimeUnixNano: nanoFromMillis(Date.now()),
          attributes: shape.attributes,
          statusCode: shape.status?.code ?? 0,
          ...(shape.status?.message ? { statusMessage: shape.status.message } : {}),
        });
        return;
      }
      getCollector()?.addSpan({
        traceId: context.traceId,
        spanId: context.spanId,
        ...(parent?.spanId ? { parentSpanId: parent.spanId } : {}),
        name: options.name,
        kind: SPAN_KINDS[options.kind],
        startTimeUnixNano: nanoFromMillis(started),
        endTimeUnixNano: nanoFromMillis(Date.now()),
        attributes: { ...(options.attributes ?? {}), ...(result.attributes ?? {}) },
        statusCode: result.code ? 2 : options.successStatus === 'unset' ? 0 : 1,
        ...(result.code ? { statusMessage: result.code } : {}),
      });
    },
  };
}

/**
 * Attach a started span to an existing request context without replacing its DI identity.
 * With `correlate: false` the context keeps its own `traceId`, the one its log records carry.
 */
export function attachTelemetryContext(
  target: Record<string, unknown>,
  span: ActiveTelemetrySpan,
  options: { correlate?: boolean } = {},
): void {
  target['__putnamiTrace'] = span.context;
  if (options.correlate !== false) target['traceId'] = span.context.traceId;
}

/** The trace context of the span active in the current async context, if any. */
export function activeTelemetryContext(): TelemetryTraceContext | undefined {
  return tryContext<AmbientTelemetryContext>()?.__putnamiTrace;
}

/**
 * Runs the action outside any span: work it starts, such as a fetch, finds no
 * active span to record a child of. The OTLP exporter pushes this way, so its
 * own requests are never traced.
 */
export function runUntraced<T>(action: () => T): T {
  const inherited = tryContext<AmbientTelemetryContext>();
  if (!inherited?.__putnamiTrace) return action();
  const derived = Object.assign(Object.create(inherited) as AmbientTelemetryContext, { __putnamiTrace: undefined });
  return runInContext(derived, action) as T;
}

/**
 * Writes the active span's context into `headers`, in `traceparent` and
 * `x-putnami-traceparent`, and leaves them alone outside a span. A request a
 * sub-resource span already stands for, such as the HTTP call of a storage
 * operation, carries that span's context this way without a span of its own.
 */
export function injectTelemetryContext(headers: Headers): void {
  const context = activeTelemetryContext();
  if (context) injectContext(headers, context);
}

/** Whether a trace context is sampled: its flags carry the sampled bit. */
export function telemetryContextSampled(context: TelemetryTraceContext): boolean {
  return isSampled(context.traceFlags);
}

function rootTraceFlags(traceId: string): string {
  const sampler = getTraceSampler();
  return !sampler || sampler.decide(traceId) ? '01' : '00';
}

export function isSampled(traceFlags: string): boolean {
  return (Number.parseInt(traceFlags, 16) & 1) === 1;
}

/** The remote parent of a server span, and whether it came from outside. */
interface RemoteParent {
  context: TelemetryTraceContext;
  /** No Putnami client sent it: no valid x-putnami-traceparent on its trace. */
  outside: boolean;
}

/**
 * Read the remote parent of a server span from W3C headers.
 *
 * Without a valid traceparent there is no parent. When x-putnami-traceparent
 * carries the same trace ID and another parent ID, a proxy rewrote
 * traceparent, and the parent is the one in x-putnami-traceparent; otherwise
 * it is traceparent's. Without a valid x-putnami-traceparent on the same
 * trace, the parent came from outside: every Putnami client sends both
 * headers.
 */
function readRemoteParent(headers: Headers): RemoteParent | undefined {
  const primary = parseTraceparent(headers.get('traceparent') ?? undefined);
  if (!primary) return undefined;
  const second = parseTraceparent(headers.get(PUTNAMI_TRACEPARENT_HEADER) ?? undefined);
  const onTrace = second !== undefined && second.traceId === primary.traceId;
  const parent = onTrace && second.spanId !== primary.spanId ? second : primary;
  const tracestate = boundedHeader(headers.get('tracestate'), MAX_TRACESTATE_LENGTH);
  const baggage = boundedHeader(headers.get('baggage'), MAX_BAGGAGE_LENGTH);
  const context: TelemetryTraceContext = {
    traceId: parent.traceId,
    spanId: parent.spanId,
    traceFlags: parent.traceFlags,
  };
  if (tracestate) context.tracestate = tracestate;
  if (baggage) context.baggage = baggage;
  return { context, outside: !onTrace };
}

/**
 * Whether the remote parent the headers carry came from outside: a valid
 * traceparent with no valid x-putnami-traceparent on the same trace. A
 * request with no valid traceparent has no remote parent and gives `false`.
 * The rule is the telemetry/otlp-push-contract one, shared with the Go runtime.
 */
export function remoteParentOutside(headers: Headers): boolean {
  return readRemoteParent(headers)?.outside === true;
}

/**
 * The trace id a request takes at entry (telemetry/request-logs): a valid
 * traceparent's, else the 32-hex trace part of X-Cloud-Trace-Context, else
 * none, and the server draws a random one. The proxy-safe rule picks the
 * parent span, never another trace: the trace id is traceparent's.
 */
export function requestTraceId(headers: Headers): string | undefined {
  const primary = parseTraceparent(headers.get('traceparent') ?? undefined);
  if (primary) return primary.traceId;
  const cloud = headers.get('x-cloud-trace-context');
  if (!cloud) return undefined;
  const slash = cloud.indexOf('/');
  const id = (slash < 0 ? cloud : cloud.slice(0, slash)).trim().toLowerCase();
  return HEX32_ID.test(id) && id !== ZERO_TRACE_ID ? id : undefined;
}

const HEX32_ID = /^[0-9a-f]{32}$/;

function parseTraceparent(
  value: string | undefined,
): Pick<TelemetryTraceContext, 'traceId' | 'spanId' | 'traceFlags'> | undefined {
  const match = TRACEPARENT.exec(value ?? '');
  if (!match || match[1] === ZERO_TRACE_ID || match[2] === ZERO_SPAN_ID) return undefined;
  return { traceId: match[1], spanId: match[2], traceFlags: match[3] };
}

function injectContext(headers: Headers, context: TelemetryTraceContext): void {
  const traceparent = `00-${context.traceId}-${context.spanId}-${context.traceFlags}`;
  headers.set('traceparent', traceparent);
  headers.set(PUTNAMI_TRACEPARENT_HEADER, traceparent);
  if (context.tracestate) headers.set('tracestate', context.tracestate);
  else headers.delete('tracestate');
  if (context.baggage) headers.set('baggage', context.baggage);
  else headers.delete('baggage');
}

function boundedHeader(value: string | null, maximum: number): string | undefined {
  if (!value || value.length > maximum || /[\0\r\n]/.test(value)) return undefined;
  return value;
}

/**
 * Random bytes for trace and span IDs, drawn from the platform CSPRNG in
 * batches: one draw serves about 170 root spans. Each byte serves one ID only.
 */
const RANDOM_POOL_BYTES = 4096;
const randomPool = Buffer.alloc(RANDOM_POOL_BYTES);
let randomOffset = RANDOM_POOL_BYTES;

/** `bytes` unused bytes of the random pool, as lowercase hex. */
export function randomHex(bytes: number): string {
  if (randomOffset + bytes > RANDOM_POOL_BYTES) {
    crypto.getRandomValues(randomPool);
    randomOffset = 0;
  }
  const start = randomOffset;
  randomOffset += bytes;
  return randomPool.toString('hex', start, randomOffset);
}

/** Milliseconds since the epoch as nanoseconds, in decimal. */
function nanoFromMillis(value: number): string {
  // A positive whole number of milliseconds, as Date.now() gives, needs no BigInt.
  return Number.isSafeInteger(value) && value > 0 ? `${value}000000` : (BigInt(value) * 1_000_000n).toString();
}
