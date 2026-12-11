import { getCollector, incCounter, observeHistogram } from '@putnami/application';
import type { Context } from '@putnami/runtime';
import { databaseLogger, logQueryExecutedBy } from './database-logging';
import { queryMetricNames } from './query-metric-names';
import { type QueryMetrics, recordSlowQuery } from './sql-metrics';

/**
 * Records a query that succeeded as `recordQuery` then
 * {@link recordSlowQuery} do, for a statement that began at `start`, a
 * `performance.now()` reading: the clock is read again, into
 * `metrics.duration`, only when the duration is read, by a collector's
 * metrics, a DEBUG record the query's logger writes, or a slow-query
 * threshold. Without any, the duration stays as it is, and the record is the
 * DEBUG record the logger drops, still counted.
 */
export function recordStatement(
  metrics: QueryMetrics,
  start: number,
  slowQueryThresholdMs: number,
  context: object | undefined,
): void {
  const metered = getCollector() !== undefined;
  const logger = databaseLogger(context as Context | undefined);
  const written = logger.isEnabled('debug');
  if (metered || written || slowQueryThresholdMs > 0) {
    metrics.duration = performance.now() - start;
  }
  if (metered) {
    const names = queryMetricNames(metrics.operation, metrics.table);
    incCounter(names.count);
    observeHistogram(names.duration, metrics.duration);
    observeHistogram('sql.query.duration', metrics.duration);
  }
  logQueryExecutedBy(logger, written, metrics);
  if (slowQueryThresholdMs > 0) {
    recordSlowQuery(metrics, slowQueryThresholdMs, context);
  }
}
