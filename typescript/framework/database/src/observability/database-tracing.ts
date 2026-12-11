import { activeTelemetryContext, getCollector, startTelemetrySpan } from '@putnami/application';
import {
  ATTR_DB_QUERY_TEXT,
  ATTR_DB_TRANSACTION_OUTCOME,
  type DatabaseTransaction,
  DB_FAILURE_MESSAGE,
  DB_TRANSACTION_COMMIT,
  databaseOutcomeAttributes,
  databaseSpan,
  databaseTransactionSpan,
  ERROR_TYPE_OTHER,
  isSqlState,
} from './span-conventions';

/**
 * The spans the SQL client records: one per query, the child of the span
 * active where the query runs, and one per transaction, from BEGIN to its
 * COMMIT or ROLLBACK, the parent of the spans of its queries. They follow the
 * database span conventions of protocols/telemetry (see span-conventions.ts),
 * as the Go framework's do.
 *
 * A span is recorded only inside a sampled trace with a telemetry collector:
 * a query outside a request's span, or in a trace the sampler dropped, starts
 * no span and costs one context read. The SQL metrics and logs are recorded
 * apart from these spans, whatever the trace.
 */

/** What a client knows of the database it reaches, for the attributes of its spans. */
export interface DatabaseSpanTarget {
  /** The database name, `db.namespace`. */
  readonly namespace?: string;
  /** The host, `server.address`; a Unix socket directory is not recorded. */
  readonly serverAddress?: string;
  readonly serverPort?: number;
}

/** The span of one query, started by {@link startQuerySpan}. */
export interface QuerySpan {
  /** End the span with the driver's result: its rows are the returned rows. */
  end(result: unknown): void;
  /** End the span with the error the query settled with. */
  fail(error: unknown): void;
}

/** The span of one transaction, started by {@link startTransactionSpan}. */
export interface TransactionSpan {
  /** Run `action` with this span as the parent of the spans it starts. */
  run<T>(action: () => T): T;
  /** End the span with its outcome; `errorType` names why the work or its commit failed. */
  end(outcome: DatabaseTransaction['outcome'], errorType?: string): void;
}

/** An errno code, such as EPIPE, which also has the shape of a SQLSTATE. */
const ERRNO = /^E[A-Z]+$/;

/**
 * The statements that make no span of their own, the transaction span
 * covering them: exactly BEGIN, COMMIT or ROLLBACK, as the framework sends
 * them. ROLLBACK TO SAVEPOINT, COMMIT PREPARED or a script that holds one
 * among other statements is a query like any other.
 */
const TRANSACTION_STATEMENTS = new Set(['BEGIN', 'COMMIT', 'ROLLBACK']);

/** Whether a span started now would be recorded: a collector runs and the active span is sampled. */
export function queryTraced(): boolean {
  if (getCollector() === undefined) return false;
  const context = activeTelemetryContext();
  return context !== undefined && (Number.parseInt(context.traceFlags, 16) & 1) === 1;
}

/**
 * Start the span of a query about to run, or return undefined when it is not
 * traced. `statement` returns the statement with its placeholders; it is read
 * only for a traced query, and its literals never reach the span.
 */
export function startQuerySpan(target: DatabaseSpanTarget | undefined, statement: () => string): QuerySpan | undefined {
  if (!queryTraced()) return undefined;
  const shape = databaseSpan({ ...target, statements: [statement()] });
  const text = shape.attributes[ATTR_DB_QUERY_TEXT];
  if (typeof text === 'string' && TRANSACTION_STATEMENTS.has(text.toUpperCase())) return undefined;
  const span = startTelemetrySpan({
    name: shape.name,
    kind: 'client',
    attributes: shape.attributes,
    successStatus: 'unset',
  });
  return {
    end: (result) =>
      safely(() =>
        span.finish({
          attributes: databaseOutcomeAttributes(undefined, Array.isArray(result) ? result.length : undefined),
        }),
      ),
    fail: (error) =>
      safely(() =>
        span.finish({ attributes: databaseOutcomeAttributes(databaseErrorType(error)), code: DB_FAILURE_MESSAGE }),
      ),
  };
}

/** Start the span of a transaction about to begin, or return undefined when it is not traced. */
export function startTransactionSpan(target: DatabaseSpanTarget | undefined): TransactionSpan | undefined {
  if (!queryTraced()) return undefined;
  // The outcome is known once the transaction ends.
  const shape = databaseTransactionSpan({ ...target, outcome: DB_TRANSACTION_COMMIT });
  const { [ATTR_DB_TRANSACTION_OUTCOME]: _outcome, ...attributes } = shape.attributes;
  const span = startTelemetrySpan({ name: shape.name, kind: 'internal', attributes, successStatus: 'unset' });
  return {
    run: <T>(action: () => T): T => span.run(action) as T,
    end: (outcome, errorType) =>
      safely(() =>
        span.finish({
          attributes: { [ATTR_DB_TRANSACTION_OUTCOME]: outcome, ...databaseOutcomeAttributes(errorType) },
          ...(errorType ? { code: DB_FAILURE_MESSAGE } : {}),
        }),
      ),
  };
}

/** Records a span: a collector that throws loses the span, never the query or its connection. */
function safely(record: () => void): void {
  try {
    record();
  } catch {
    // The span is lost; the query settles as it would without tracing.
  }
}

/**
 * The `error.type` of a failed query or transaction: the SQLSTATE the server
 * returned, else `canceled`, `timeout` or `connection` for a failure the
 * client met, else `_OTHER`. Never the error's message.
 */
export function databaseErrorType(error: unknown, depth = 0): string {
  if (typeof error !== 'object' || error === null) return ERROR_TYPE_OTHER;
  const record = error as Record<string, unknown>;
  for (const key of ['pgCode', 'code']) {
    const code = record[key];
    // No SQLSTATE class starts with E: EPIPE or EBUSY is an errno.
    if (typeof code === 'string' && isSqlState(code) && !ERRNO.test(code)) return code;
  }
  const name = typeof record['name'] === 'string' ? record['name'] : '';
  if (name === 'AbortError') return 'canceled';
  if (name === 'TimeoutError') return 'timeout';
  const code = typeof record['code'] === 'string' ? record['code'] : '';
  if (code.includes('CANCEL')) return 'canceled';
  if (code === 'ETIMEDOUT' || code.includes('TIMEOUT')) return 'timeout';
  if (/^E(CONNREFUSED|CONNRESET|PIPE|HOSTUNREACH|NETUNREACH|NOTFOUND)$/.test(code) || code.includes('CONNECTION')) {
    return 'connection';
  }
  // A wrapper, such as a RepositoryError, keeps the driver's error as its cause.
  if (depth < 4 && record['cause'] !== undefined && record['cause'] !== error) {
    const inner = databaseErrorType(record['cause'], depth + 1);
    if (inner !== ERROR_TYPE_OTHER) return inner;
  }
  return ERROR_TYPE_OTHER;
}
