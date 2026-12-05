/**
 * Telemetry Sender — OTLP/JSON metrics transport.
 *
 * Renders aggregated metric buckets into the canonical OTLP/JSON envelope (see
 * ./otlp and the telemetry protocol) and POSTs them to a standard OTLP/HTTP
 * collector's /v1/metrics. Fire-and-forget: failures are swallowed and never
 * affect application behaviour.
 */

import { runUntraced } from './client-telemetry';
import { getDirectiveReceiver, getSignalDelays } from './export-directive';
import {
  marshalCanonical,
  metricsRequestFromBuckets,
  OTLP_CONTENT_TYPE,
  PATH_METRICS,
  PATH_TRACES,
  tracesRequestFromSpans,
} from './otlp';
import type { MetricDescription, MetricsBucket, TelemetrySpanRecord } from './telemetry.collector';

const SEND_TIMEOUT_MS = 5000;

/** Result of an OTLP send. */
export interface OtlpSendResult {
  ok: boolean;
  /** HTTP status of the collector's answer; absent when no answer arrived. */
  status?: number;
  /** True when nothing was sent because the collector's Retry-After for this signal still holds. */
  delayed?: boolean;
}

export interface MetricsSendOptions {
  /** Service name reported as the OTLP resource's service.name. */
  app: string;
  /** Optional service.version resource attribute. */
  serviceVersion?: string;
  /** Extra resource attributes, such as OTEL_RESOURCE_ATTRIBUTES. */
  resourceAttributes?: Readonly<Record<string, string>>;
  /** Bearer token for the collector. */
  bearer?: string;
  /** Extra headers (e.g. tenant routing). */
  headers?: Record<string, string>;
  /** `false` answers a redirect as it is instead of following it. Default `true`. */
  followRedirects?: boolean;
  /** Unit and description of each described metric, by name. */
  descriptions?: Readonly<Record<string, MetricDescription>>;
}

type TracesSendOptions = MetricsSendOptions;

/** Build the OTLP/JSON metrics request body from per-second buckets. */
export function buildMetricsBody(buckets: MetricsBucket[], opts: MetricsSendOptions): string {
  const req = metricsRequestFromBuckets(buckets, {
    serviceName: opts.app,
    serviceVersion: opts.serviceVersion,
    resourceAttributes: opts.resourceAttributes,
    descriptions: opts.descriptions,
  });
  return marshalCanonical(req);
}

/** Build the OTLP/JSON traces request body from completed framework spans. */
export function buildTracesBody(spans: readonly TelemetrySpanRecord[], opts: TracesSendOptions): string {
  return marshalCanonical(
    tracesRequestFromSpans(spans, {
      serviceName: opts.app,
      serviceVersion: opts.serviceVersion,
      resourceAttributes: opts.resourceAttributes,
    }),
  );
}

/** Join a collector base URL with a signal path (e.g. /v1/metrics). */
export function joinUrl(base: string, path: string): string {
  return base.replace(/\/+$/, '') + path;
}

/**
 * POST an OTLP/JSON body to a collector signal endpoint with a 5-second
 * timeout. Best-effort: transport errors and non-2xx responses resolve to
 * `{ ok: false }` and are otherwise ignored. Every answer, whatever its
 * status, may carry an export directive, which the process receiver applies.
 * A 429 with a Retry-After delays the next push of this signal to this
 * endpoint: until it passes, nothing is sent and the result is
 * `{ ok: false, delayed: true }`.
 */
export async function postOtlp(
  endpoint: string,
  path: string,
  body: string,
  opts: { bearer?: string; headers?: Record<string, string>; followRedirects?: boolean } = {},
): Promise<OtlpSendResult> {
  const delays = getSignalDelays();
  if (delays.delayed(endpoint, path)) return { ok: false, delayed: true };
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), SEND_TIMEOUT_MS);
  try {
    const headers: Record<string, string> = { 'Content-Type': OTLP_CONTENT_TYPE, ...opts.headers };
    if (opts.bearer) {
      headers['Authorization'] = `Bearer ${opts.bearer}`;
    }
    // The exporter's own requests are never traced: a push runs outside any
    // span, so no fetch it makes records a span that a later push would send.
    const res = await runUntraced(() =>
      fetch(joinUrl(endpoint, path), {
        method: 'POST',
        headers,
        redirect: opts.followRedirects === false ? 'manual' : 'follow',
        body,
        signal: controller.signal,
      }),
    );
    getDirectiveReceiver().observe(res.headers);
    delays.observe(endpoint, path, res.status, res.headers.get('Retry-After'));
    return { ok: res.ok, status: res.status };
  } catch {
    return { ok: false };
  } finally {
    clearTimeout(timeout);
  }
}

/** Render and POST per-second metric buckets to the collector's /v1/metrics. */
export async function sendMetrics(
  endpoint: string,
  buckets: MetricsBucket[],
  opts: MetricsSendOptions,
): Promise<OtlpSendResult> {
  const body = buildMetricsBody(buckets, opts);
  return postOtlp(endpoint, PATH_METRICS, body, {
    bearer: opts.bearer,
    headers: opts.headers,
    followRedirects: opts.followRedirects,
  });
}

/** Render and POST completed spans to the collector's /v1/traces endpoint. */
export async function sendTraces(
  endpoint: string,
  spans: readonly TelemetrySpanRecord[],
  opts: TracesSendOptions,
): Promise<OtlpSendResult> {
  const body = buildTracesBody(spans, opts);
  return postOtlp(endpoint, PATH_TRACES, body, {
    bearer: opts.bearer,
    headers: opts.headers,
    followRedirects: opts.followRedirects,
  });
}
