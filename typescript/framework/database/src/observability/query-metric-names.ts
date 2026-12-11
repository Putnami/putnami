import type { SqlOperation } from './sql-metrics';

/** The metric names of one query kind: built once per operation and table, not per query. */
interface QueryMetricNames {
  readonly count: string;
  readonly duration: string;
}

/** A bound on the memo: operations and tables are finite, a runaway set of tables is not kept. */
const MAX_MEMOIZED_NAMES = 1024;

const queryMetricNamesMemo = new Map<string, Map<string, QueryMetricNames>>();
let queryMetricNamesCount = 0;

export function queryMetricNames(operation: SqlOperation, table: string): QueryMetricNames {
  let byTable = queryMetricNamesMemo.get(operation);
  if (byTable === undefined) {
    byTable = new Map();
    queryMetricNamesMemo.set(operation, byTable);
  }
  let names = byTable.get(table);
  if (names === undefined) {
    const count = `sql.${operation}.${table}`;
    names = { count, duration: `${count}.duration` };
    if (queryMetricNamesCount >= MAX_MEMOIZED_NAMES) {
      queryMetricNamesMemo.clear();
      queryMetricNamesCount = 0;
      byTable = new Map();
      queryMetricNamesMemo.set(operation, byTable);
    }
    byTable.set(table, names);
    queryMetricNamesCount++;
  }
  return names;
}
