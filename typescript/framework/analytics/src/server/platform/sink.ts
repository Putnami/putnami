import { environmentEndpoint, incCounter, type OtlpEventRecord } from '@putnami/application';
import type { EventRow } from '../sink/fold';
import type { Sink, SinkCounts } from '../sink/sink';
import { toAnalyticsRecord } from './record';

/** Set by Runtime on a workload whose workspace store and collector accept the records. */
export const ANALYTICS_FORWARD_ENV = 'PUTNAMI_ANALYTICS_FORWARD';

/** Set by Putnami Cloud on every workload it runs: the platform collector. */
export const PLATFORM_COLLECTOR_ENV = 'PUTNAMI_TELEMETRY_COLLECTOR_URL';

/** Counts the records a full exporter queue dropped. */
export const PLATFORM_DROPPED_METRIC = 'analytics.platform.dropped';

/** Counts the records handed to the exporter. */
export const PLATFORM_FORWARDED_METRIC = 'analytics.platform.forwarded';

/** Where records go: `OtlpRecordExporter` of `@putnami/application`, or a test double. */
export interface RecordEmitter {
  emit(record: OtlpEventRecord): void;
}

/**
 * The collector a workload forwards to, or undefined when it does not.
 *
 * All four must hold: `analytics.platform` is not false; Runtime stamped
 * `PUTNAMI_ANALYTICS_FORWARD=1`, which it does only once the workspace's
 * store exists and its collector routes the scope; the workload runs on
 * Putnami Cloud (`PUTNAMI_TELEMETRY_COLLECTOR_URL`); and the environment
 * names the collector the exporter pushes to (`OTEL_EXPORTER_OTLP_ENDPOINT`).
 *
 * @param platform - The `analytics.platform` option.
 * @param env - The process environment.
 * @returns The collector's base URL, or undefined.
 */
export function platformForwarding(
  platform: boolean,
  env: Readonly<Record<string, string | undefined>> = process.env,
): string | undefined {
  if (!platform || env[ANALYTICS_FORWARD_ENV]?.trim() !== '1' || !env[PLATFORM_COLLECTOR_ENV]?.trim()) {
    return undefined;
  }
  return environmentEndpoint(env as NodeJS.ProcessEnv);
}

/**
 * Builds the sink that forwards each accepted row to the platform as the
 * forwarded record of `go.putnami.dev/protocol/analytics`.
 *
 * It stores nothing: each row becomes one record handed to the exporter's
 * bounded queue, which pushes it later, so a write never waits on the
 * network. A row without its day's visitor hash, which only a forwarding
 * runtime derives, is not forwarded: the row's own visitor id, a cookie id in
 * identified mode, never stands in for it.
 *
 * @param emitter - The record exporter.
 * @returns A sink that forwards and stores nothing.
 */
export function createPlatformSink(emitter: RecordEmitter): Sink {
  return {
    write(rows: EventRow[]): Promise<SinkCounts> {
      let forwarded = 0;
      for (const row of rows) {
        if (!row.dayVisitor) {
          continue;
        }
        const record = toAnalyticsRecord(row, { visitor: row.dayVisitor, trace: row.trace });
        emitter.emit(record);
        forwarded += 1;
      }
      if (forwarded > 0) {
        incCounter(PLATFORM_FORWARDED_METRIC, forwarded);
      }
      return Promise.resolve({ inserted: forwarded, enriched: rows.length - forwarded });
    },
  };
}

/**
 * Writes each batch to the metrics sink, then forwards it. The metrics keep
 * their counts, which the views past 90 days read, and the answer is theirs.
 *
 * @param metrics - The metrics sink.
 * @param platform - The platform sink.
 * @returns A sink that does both.
 */
export function bothSinks(metrics: Sink, platform: Sink): Sink {
  return {
    async write(rows: EventRow[]): Promise<SinkCounts> {
      const counts = await metrics.write(rows);
      await platform.write(rows);
      return counts;
    },
  };
}
