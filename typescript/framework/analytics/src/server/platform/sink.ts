import { incCounter, type OtlpEventRecord } from '@putnami/application';
import type { EventRow } from '../sink/fold';
import type { Sink, SinkCounts } from '../sink/sink';
import { toAnalyticsRecord } from './record';

/** Set by Runtime on a workload whose workspace store and collector accept the records. */
export const ANALYTICS_FORWARD_ENV = 'PUTNAMI_ANALYTICS_FORWARD';

/** Set by Putnami Cloud on every workload it runs: the platform collector. */
export const PLATFORM_COLLECTOR_ENV = 'PUTNAMI_TELEMETRY_COLLECTOR_URL';

/**
 * Counts the records that never reached the collector: past the exporter's
 * queue bound, in a refused, unanswered or uncredentialed batch, and at stop.
 */
export const PLATFORM_DROPPED_METRIC = 'analytics.platform.dropped';

/** Counts the records handed to the exporter. */
export const PLATFORM_FORWARDED_METRIC = 'analytics.platform.forwarded';

/** Where records go: `OtlpRecordExporter` of `@putnami/application`, or a test double. */
export interface RecordEmitter {
  emit(record: OtlpEventRecord): void;
}

/** The exporter endpoint the OTLP environment names. */
const OTLP_ENDPOINT_ENV = 'OTEL_EXPORTER_OTLP_ENDPOINT';

/** Why a workload Runtime marked does not forward: it exports to another collector. */
export const FORWARD_ELSEWHERE_WARNING =
  'analytics: not forwarding to Putnami Cloud: OTEL_EXPORTER_OTLP_ENDPOINT is unset or names another collector than the platform one';

/** What {@link platformForwarding} decided. */
export type ForwardingDecision = 'forward' | 'off' | 'elsewhere';

/**
 * Whether a workload forwards its events to the platform.
 *
 * It forwards when all of these hold: `analytics.platform` is not false;
 * Runtime stamped `PUTNAMI_ANALYTICS_FORWARD=1`, which it does only once the
 * workspace's store exists and its collector routes the scope; and the
 * collector the environment exports to (`OTEL_EXPORTER_OTLP_ENDPOINT`) is the
 * platform's (`PUTNAMI_TELEMETRY_COLLECTOR_URL`), compared by origin. A
 * workload that points its telemetry at a collector of its own forwards
 * nothing: its audience events never go to a third party, and `elsewhere`
 * says so.
 *
 * @param platform - The `analytics.platform` option.
 * @param env - The process environment.
 * @returns `forward`, `off`, or `elsewhere` when telemetry goes to another collector.
 */
export function platformForwarding(
  platform: boolean,
  env: Readonly<Record<string, string | undefined>> = process.env,
): ForwardingDecision {
  if (!platform || env[ANALYTICS_FORWARD_ENV]?.trim() !== '1') {
    return 'off';
  }
  const platformCollector = originOf(env[PLATFORM_COLLECTOR_ENV]);
  if (!platformCollector) {
    return 'off';
  }
  return originOf(env[OTLP_ENDPOINT_ENV]) === platformCollector ? 'forward' : 'elsewhere';
}

/** The origin of a URL, scheme and lowercase host with its default port dropped; undefined when it is none. */
function originOf(value: string | undefined): string | undefined {
  const trimmed = value?.trim();
  if (!trimmed) {
    return undefined;
  }
  try {
    const origin = new URL(trimmed).origin;
    return origin === 'null' ? undefined : origin;
  } catch {
    return undefined;
  }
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
