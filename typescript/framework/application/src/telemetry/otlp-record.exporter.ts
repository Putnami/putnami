/**
 * OTLP Record Exporter — pushes a package's own event records to a collector
 * as OTLP log records, on a channel apart from the service's logs.
 *
 * A record is an event, not a log line: it has its own instrumentation scope,
 * an event name, typed attributes, the trace it belongs to, and no body. It
 * never goes through a logger, so the minimum log level an export directive
 * sets does not filter it, and its bounded queue is its own, so a burst of
 * records cannot evict the service's logs from the `OtlpLogSink` queue, nor
 * the reverse.
 *
 * The transport is the log sink's: the same resource, the same credential
 * (the registered telemetry token source, which presents the workload token
 * to the platform collector), the same Retry-After for logs. `emit` never
 * touches the network; records are pushed on a background ticker, once a batch
 * waits, and on close, at most 512 a request. Delivery is at most once: a
 * batch the collector answers with a 429 that carries a Retry-After goes back
 * to the queue, any other refused batch is not retried, the queue drops the
 * oldest records past its bound, and `close()` drops what its deadline leaves.
 *
 *   const records = new OtlpRecordExporter({ endpoint, scopeName: 'putnami.analytics', scopeVersion: '1' });
 *   records.emit({ timeUnixNano, eventName: 'putnami.analytics.event', attributes: { 'analytics.name': 'page_view' } });
 *   // on shutdown: await records.close();
 */

import { runUntraced } from './client-telemetry';
import { getSignalDelays } from './export-directive';
import {
  attr,
  doubleVal,
  intVal,
  logRecord,
  logsRequest,
  marshalCanonical,
  type OtlpNode,
  PATH_LOGS,
  putnamiResource,
  resourceLogs,
  scope,
  scopeLogs,
  sortAttrs,
  stringVal,
} from './otlp';
import { CollectorAccess, telemetryDiagnostics } from './telemetry.credential';
import { type Environment, environmentEndpoint, type ServiceIdentity, serviceIdentity } from './telemetry.environment';
import { postOtlp } from './telemetry.sender';

const DEFAULT_FLUSH_INTERVAL_MS = 10_000;
const DEFAULT_MAX_QUEUE = 10_000;

/** How long `close()` pushes by default before it drops what is left. */
export const RECORD_CLOSE_DEADLINE_MS = 2000;

/**
 * The number of waiting records that makes the exporter push ahead of its
 * timer, and the most records one request carries.
 */
export const RECORD_BATCH_SIZE = 512;

/** One event record. */
export interface OtlpEventRecord {
  /** The event time, nanoseconds since the epoch, as a decimal string. */
  timeUnixNano: string;
  /** The OTLP event name. */
  eventName: string;
  /** The attributes: a string, an integer sent as an OTLP intValue, or another number as a doubleValue. */
  attributes: Readonly<Record<string, string | number>>;
  /** The trace the record belongs to, 32 lowercase hex characters. */
  traceId?: string;
  /** The span the record was emitted in, 16 lowercase hex characters. */
  spanId?: string;
}

/** What {@link OtlpRecordExporter} needs. */
export interface OtlpRecordExporterOptions {
  /** Collector base URL (e.g. "https://collector:4318"). */
  endpoint: string;
  /** The instrumentation scope every record is pushed under. */
  scopeName: string;
  /** The scope's version. */
  scopeVersion?: string;
  /** The service.name fallback, as for the log sink. */
  serviceName?: string;
  /** Periodic flush cadence in ms. Defaults to 10s. */
  flushIntervalMs?: number;
  /** Maximum buffered records. Defaults to 10000; the oldest are dropped beyond it. */
  maxQueue?: number;
  /**
   * Told how many records never reached the collector, whenever some are
   * lost: past the queue bound, in a batch the collector refused or never
   * answered or that had no credential, and at `close()`.
   */
  onDrop?: (records: number) => void;
}

/** The INFO severity of the OTLP log data model. */
const SEVERITY_INFO = { num: 9, text: 'INFO' } as const;

export class OtlpRecordExporter {
  private buf: OtlpEventRecord[] = [];
  private dropped = 0;
  private flushScheduled = false;
  private pushes: Promise<void> = Promise.resolve();
  private timer: ReturnType<typeof setInterval> | undefined;
  private readonly maxQueue: number;
  private readonly identity: ServiceIdentity;
  private readonly access: CollectorAccess;
  /** Set by `close()`: no batch starts past it, whichever push runs it. */
  private closeDeadline: number | undefined;

  /**
   * An exporter to the collector the environment names
   * (`OTEL_EXPORTER_OTLP_ENDPOINT`), as the log sink `application()` attaches;
   * undefined when it names none or turns telemetry off (`OTEL_SDK_DISABLED`).
   */
  static fromEnvironment(
    options: Omit<OtlpRecordExporterOptions, 'endpoint'>,
    env: Environment = process.env,
  ): OtlpRecordExporter | undefined {
    const endpoint = environmentEndpoint(env);
    return endpoint ? new OtlpRecordExporter({ ...options, endpoint }) : undefined;
  }

  constructor(private readonly options: OtlpRecordExporterOptions) {
    this.maxQueue = options.maxQueue ?? DEFAULT_MAX_QUEUE;
    this.identity = serviceIdentity(options.serviceName);
    this.access = new CollectorAccess(options.endpoint);
    this.timer = setInterval(() => {
      this.flush().catch(() => undefined);
    }, options.flushIntervalMs ?? DEFAULT_FLUSH_INTERVAL_MS);
    if (this.timer && typeof this.timer === 'object' && 'unref' in this.timer) {
      this.timer.unref();
    }
  }

  /** The records waiting to be pushed. */
  get pending(): number {
    return this.buf.length;
  }

  /**
   * Buffers one record. Never touches the network itself: once a batch of
   * {@link RECORD_BATCH_SIZE} records waits, it schedules a push ahead of the
   * timer. Past the bound, the oldest records are dropped and reported.
   */
  emit(record: OtlpEventRecord): void {
    if (this.timer === undefined) return;
    this.buf.push(record);
    if (this.buf.length > this.maxQueue) {
      const over = this.buf.length - this.maxQueue;
      this.dropped += over;
      this.buf = this.buf.slice(over);
      this.options.onDrop?.(over);
    }
    if (this.buf.length >= RECORD_BATCH_SIZE && !this.flushScheduled) {
      this.flushScheduled = true;
      void this.serially(() => {
        this.flushScheduled = false;
        return this.push();
      });
    }
  }

  /** Pushes what is buffered, after the pushes in flight. Never rejects. */
  flush(): Promise<void> {
    return this.serially(() => this.push());
  }

  /**
   * Stops the ticker, then pushes what is buffered, one batch after the other,
   * until `deadlineMs` has passed, including a push already scheduled or
   * running. Later records are ignored. The records left
   * behind, because the deadline passed or the collector's Retry-After for
   * logs holds, are dropped, reported to `onDrop`, and named in a warning.
   * The one push in flight past the deadline takes at most its credential
   * lookup and the 5-second send timeout; a credential lookup that starts
   * after `close()` is bounded by the deadline. A second call keeps the first
   * deadline.
   */
  async close(deadlineMs: number = RECORD_CLOSE_DEADLINE_MS): Promise<void> {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = undefined;
    }
    this.closeDeadline ??= Date.now() + Math.max(0, deadlineMs);
    await this.serially(() => this.finalPush());
  }

  private async finalPush(): Promise<void> {
    await this.push();
    if (this.buf.length === 0) return;
    const records = this.buf.length;
    this.buf = [];
    this.options.onDrop?.(records);
    const reason = getSignalDelays().delayed(this.options.endpoint, PATH_LOGS)
      ? 'the collector asked to wait'
      : 'the shutdown deadline passed';
    telemetryDiagnostics().warn(`dropped event records at shutdown: ${reason}`, {
      endpoint: this.options.endpoint,
      scope: this.options.scopeName,
      records,
    });
  }

  private serially(step: () => Promise<void>): Promise<void> {
    this.pushes = this.pushes.then(() => runUntraced(step)).catch(() => undefined);
    return this.pushes;
  }

  private reportDropped(): void {
    if (this.dropped === 0) return;
    const records = this.dropped;
    this.dropped = 0;
    telemetryDiagnostics().warn('dropped event records: the queue was full', {
      endpoint: this.options.endpoint,
      scope: this.options.scopeName,
      records,
    });
  }

  /**
   * Pushes the buffer in requests of at most {@link RECORD_BATCH_SIZE}
   * records, so a backlog never makes one body a collector refuses for its
   * size. While the collector's Retry-After holds, what is left stays queued,
   * and a batch the collector answered with a 429 goes back to the head of the
   * queue, within its bound, when that 429 carries a Retry-After. A batch the
   * collector refuses otherwise or never answers, or one without a credential,
   * is dropped and reported to `onDrop`. Once `close()` set its deadline, no
   * batch starts after it, and the credential is awaited no longer than it.
   */
  private async push(): Promise<void> {
    this.reportDropped();
    while (this.buf.length > 0) {
      if (getSignalDelays().delayed(this.options.endpoint, PATH_LOGS)) return;
      if (this.pastCloseDeadline()) return;
      const batch = this.buf.slice(0, RECORD_BATCH_SIZE);
      this.buf = this.buf.slice(batch.length);
      // biome-ignore lint/performance/noAwaitInLoops: batches go one after the other, as every push of this exporter does.
      const sent = await this.send(batch);
      if (sent === 'delayed' || sent === 'deadline') {
        this.requeue(batch);
        return;
      }
      if (sent === 'dropped') {
        this.options.onDrop?.(batch.length);
      }
    }
  }

  private pastCloseDeadline(): boolean {
    return this.closeDeadline !== undefined && Date.now() >= this.closeDeadline;
  }

  /** `work`'s answer, or undefined when `close()`'s deadline passes first. */
  private async untilCloseDeadline<T>(work: Promise<T>): Promise<T | undefined> {
    if (this.closeDeadline === undefined) return work;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const deadline = new Promise<undefined>((resolve) => {
      timer = setTimeout(() => resolve(undefined), Math.max(0, (this.closeDeadline ?? 0) - Date.now()));
    });
    try {
      return await Promise.race([work, deadline]);
    } finally {
      clearTimeout(timer);
    }
  }

  /** Puts a batch the collector asked to wait for back at the head, within the bound. */
  private requeue(batch: OtlpEventRecord[]): void {
    this.buf = [...batch, ...this.buf];
    if (this.buf.length > this.maxQueue) {
      const over = this.buf.length - this.maxQueue;
      this.dropped += over;
      this.buf = this.buf.slice(over);
      this.options.onDrop?.(over);
    }
  }

  /** Sends one batch; `delayed` when the collector's Retry-After held it back or a 429 started one. */
  private async send(batch: OtlpEventRecord[]): Promise<'sent' | 'dropped' | 'delayed' | 'deadline'> {
    const credential = await this.untilCloseDeadline(this.access.credential());
    if (credential === undefined) return 'deadline';
    if (!credential.ok) return 'dropped';
    const body = marshalCanonical(
      logsRequest([
        resourceLogs(
          putnamiResource({
            serviceName: this.identity.serviceName,
            resourceAttributes: this.identity.resourceAttributes,
          }),
          [scopeLogs(scope(this.options.scopeName, this.options.scopeVersion), batch.map(renderRecord))],
        ),
      ]),
    );
    const result = await postOtlp(this.options.endpoint, PATH_LOGS, body, {
      bearer: credential.bearer,
      headers: credential.headers,
      followRedirects: !credential.headers,
    });
    this.access.observe(result);
    if (result.delayed || (result.status === 429 && getSignalDelays().delayed(this.options.endpoint, PATH_LOGS))) {
      return 'delayed';
    }
    return result.ok ? 'sent' : 'dropped';
  }
}

/** Renders one record as an OTLP log record with no body. */
export function renderRecord(record: OtlpEventRecord): OtlpNode {
  const attributes = Object.entries(record.attributes).map(([key, value]) =>
    attr(key, typeof value === 'string' || !Number.isFinite(value) ? stringVal(String(value)) : numberVal(value)),
  );
  return logRecord({
    timeUnixNano: record.timeUnixNano,
    severityNumber: SEVERITY_INFO.num,
    severityText: SEVERITY_INFO.text,
    attributes: attributes.length ? sortAttrs(attributes) : undefined,
    traceId: record.traceId,
    spanId: record.spanId,
    eventName: record.eventName,
  });
}

/** An integer an OTLP intValue holds exactly as an intValue, any other finite number as a doubleValue. */
function numberVal(value: number): ReturnType<typeof intVal> {
  return Number.isSafeInteger(value) ? intVal(value) : doubleVal(value);
}
