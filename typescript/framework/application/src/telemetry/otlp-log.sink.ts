/**
 * OTLP Log Sink — pushes log records to a collector as OTLP/JSON.
 *
 * `application()` attaches one to the root logger when the environment names a
 * collector (`OTEL_EXPORTER_OTLP_ENDPOINT`). Attach one yourself, like the
 * console and JSON sinks, to push to another collector. Entries are batched and
 * flushed on a background ticker (the protocol's 10s default) and on close, so
 * the logging path never blocks on the network. A bounded queue drops the
 * oldest records if the collector wedges.
 *
 * The resource carries the service identity of the environment, as metrics
 * and traces do, and each push asks the registered telemetry token source for
 * its bearer unless a static `bearer` is set.
 *
 *   const sink = new OtlpLogSink({ endpoint: 'https://collector:4318', serviceName: 'checkout' });
 *   const logger = new Logger([new JsonSink(), sink], 'checkout');
 *   // on shutdown: await sink.close();
 */

import { runUntraced } from './client-telemetry';
import type { LogEntry, LogSink } from '@putnami/runtime';
import { getSignalDelays } from './export-directive';
import { logsRequestFromEntries, marshalCanonical, PATH_LOGS } from './otlp';
import { CollectorAccess, telemetryDiagnostics } from './telemetry.credential';
import { type ServiceIdentity, serviceIdentity } from './telemetry.environment';
import { postOtlp } from './telemetry.sender';

const DEFAULT_FLUSH_INTERVAL_MS = 10_000;
const DEFAULT_MAX_QUEUE = 10_000;

export interface OtlpLogSinkOptions {
  /** Collector base URL (e.g. "https://collector:4318"). */
  endpoint: string;
  /**
   * The OTLP resource's service.name when the environment names none:
   * `OTEL_SERVICE_NAME` and the `service.name` pair of
   * `OTEL_RESOURCE_ATTRIBUTES` win over it. Defaults to `unknown`.
   */
  serviceName?: string;
  /** Optional service.version resource attribute. */
  serviceVersion?: string;
  /** A static bearer for the collector; it wins over the registered telemetry token source. */
  bearer?: string;
  /** Extra headers (e.g. tenant routing). */
  headers?: Record<string, string>;
  /** Periodic flush cadence in ms. Defaults to 10s. */
  flushIntervalMs?: number;
  /** Maximum buffered records. Defaults to 10000; oldest are dropped beyond it. */
  maxQueue?: number;
}

/** The number of waiting records that makes the sink push ahead of its timer. */
export const LOG_BATCH_SIZE = 512;

export class OtlpLogSink implements LogSink {
  private buf: LogEntry[] = [];
  private dropped = 0;
  private flushScheduled = false;
  /** The flushes in flight, one after the other; close() waits for them. */
  private pushes: Promise<void> = Promise.resolve();
  private timer: ReturnType<typeof setInterval> | undefined;
  private readonly maxQueue: number;
  private readonly identity: ServiceIdentity;
  private readonly access: CollectorAccess;

  constructor(private readonly options: OtlpLogSinkOptions) {
    this.maxQueue = options.maxQueue ?? DEFAULT_MAX_QUEUE;
    this.identity = serviceIdentity(options.serviceName);
    this.access = new CollectorAccess(options.endpoint, options.bearer);
    const interval = options.flushIntervalMs ?? DEFAULT_FLUSH_INTERVAL_MS;
    this.timer = setInterval(() => {
      // Fire-and-forget; flush already swallows collector errors.
      this.flush().catch(() => undefined);
    }, interval);
    // Do not keep the process alive for telemetry.
    if (this.timer && typeof this.timer === 'object' && 'unref' in this.timer) {
      this.timer.unref();
    }
  }

  /**
   * Buffer one log entry. Never touches the network itself: once a batch of
   * {@link LOG_BATCH_SIZE} records waits, it schedules a flush ahead of the
   * timer, and the records the bounded queue drops are reported on stderr at
   * the next flush.
   */
  write(entry: LogEntry): void {
    this.buf.push(entry);
    if (this.buf.length > this.maxQueue) {
      this.dropped += this.buf.length - this.maxQueue;
      this.buf = this.buf.slice(this.buf.length - this.maxQueue);
    }
    if (this.buf.length >= LOG_BATCH_SIZE && !this.flushScheduled) {
      // One early flush waits at a time: it stays scheduled until its push
      // starts, so a slow collector queues no more than one behind the batch
      // in flight.
      this.flushScheduled = true;
      void this.serially(() => {
        this.flushScheduled = false;
        return this.push();
      });
    }
  }

  /** Report on stderr the records the bounded queue dropped since the last report. */
  private reportDropped(): void {
    if (this.dropped === 0) return;
    const records = this.dropped;
    this.dropped = 0;
    telemetryDiagnostics().warn('dropped log records: the queue was full', {
      endpoint: this.options.endpoint,
      records,
    });
  }

  /**
   * Drain the buffer and POST it as OTLP/JSON, after the flushes already in
   * flight, so one batch is sent at a time. Best-effort: a batch without a
   * credential is dropped, and no collector answer rejects. While the
   * collector's Retry-After for logs holds, the records stay in the bounded
   * queue for a later flush.
   */
  flush(): Promise<void> {
    return this.serially(() => this.push());
  }

  /**
   * Run `step` after every flush already in flight; never rejects. The step
   * runs outside any span, credential included, so a push a request's log
   * write starts records nothing in that request's trace.
   */
  private serially(step: () => Promise<void>): Promise<void> {
    this.pushes = this.pushes.then(() => runUntraced(step)).catch(() => undefined);
    return this.pushes;
  }

  private async push(): Promise<void> {
    this.reportDropped();
    if (this.buf.length === 0) return;
    if (getSignalDelays().delayed(this.options.endpoint, PATH_LOGS)) return;
    const entries = this.buf;
    this.buf = [];
    const credential = await this.access.credential();
    if (!credential.ok) return;
    const body = marshalCanonical(
      logsRequestFromEntries(entries, {
        serviceName: this.identity.serviceName,
        serviceVersion: this.options.serviceVersion,
        resourceAttributes: this.identity.resourceAttributes,
      }),
    );
    const result = await postOtlp(this.options.endpoint, PATH_LOGS, body, {
      bearer: credential.bearer,
      headers: { ...this.options.headers, ...credential.headers },
      followRedirects: !credential.headers,
    });
    this.access.observe(result);
  }

  /**
   * Stop the background flusher, wait for the flushes in flight, and perform
   * a final flush. While the collector's Retry-After for logs holds, the
   * final flush sends nothing: the records left behind are counted in a
   * warning.
   */
  async close(): Promise<void> {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = undefined;
    }
    await this.serially(() => this.finalPush());
  }

  private async finalPush(): Promise<void> {
    this.reportDropped();
    if (this.buf.length > 0 && getSignalDelays().delayed(this.options.endpoint, PATH_LOGS)) {
      const records = this.buf.length;
      this.buf = [];
      telemetryDiagnostics().warn('dropped log records at shutdown: the collector asked to wait', {
        endpoint: this.options.endpoint,
        records,
      });
      return;
    }
    await this.push();
  }
}
