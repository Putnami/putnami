import { afterEach, beforeEach, describe, expect } from 'bun:test';
import { setCollector, startTelemetrySpan, TelemetryCollector, type TelemetrySpanRecord } from '@putnami/application';
import { tryContext } from '@putnami/runtime';
import { specTest } from '@putnami/spectest';
import { databaseErrorType } from '../src/observability/database-tracing';
import type { SpanShape } from '../src/observability/span-conventions';
import { type DriverSql, type PinnedOptions, reservedClient } from '../src/postgres/sql-query';
import { setPrimaryDatasource } from '../src/primary-datasource';
import type { ReservedSqlClient } from '../src/sql-client';
import { __setTransactionConnectionFactory, runInTransaction, useTxConnection } from '../src/transaction';
import { checkSubResourceSpan } from './utils/span-check';

const TARGET = { namespace: 'app', serverAddress: 'db.internal', serverPort: 5432 };

/**
 * A driver connection that answers every statement at once: one row per
 * statement, or, for a statement holding `fail_`, the error the server sends
 * with SQLSTATE 23505. It records the statements it received.
 */
function fakeDriver(statements: string[]): DriverSql & { release(): void } {
  const answer = (text: string): unknown => {
    statements.push(text);
    const settled = text.includes('fail_')
      ? Promise.reject(Object.assign(new Error('duplicate key value violates unique constraint'), { errno: '23505' }))
      : text === 'COMMIT' && commitRollsBack
        ? Promise.resolve(Object.assign([], { count: 0, command: 'ROLLBACK' }))
        : Promise.resolve(Object.assign([{ id: 1 }], { count: 1, command: 'SELECT' }));
    // A rejection the query does not await yet is not an unhandled one.
    settled.catch(() => {});
    const query = Object.assign(settled, {
      execute: () => query,
      values: () => query,
      raw: () => query,
      simple: () => query,
      cancel: () => {},
    });
    return query;
  };
  const conn = (strings: TemplateStringsArray, ...values: unknown[]) =>
    answer(strings.reduce((text, part, i) => text + (i > 0 ? `$${i}` : '') + part, ''));
  return Object.assign(conn, {
    unsafe: (text: string) => answer(text),
    begin: async (fn: (tx: unknown) => unknown) => {
      statements.push('BEGIN');
      try {
        const result = await fn(conn);
        statements.push('COMMIT');
        return result;
      } catch (error) {
        statements.push('ROLLBACK');
        throw error;
      }
    },
    release: () => {},
  }) as unknown as DriverSql & { release(): void };
}

let statements: string[];
let collector: TelemetryCollector;
/** Whether the fake server answers COMMIT with ROLLBACK, as it does for a failed transaction. */
let commitRollsBack = false;

/** A client of the fake driver whose spans record {@link TARGET}. */
function client(): ReservedSqlClient {
  const pinned: PinnedOptions = {
    pool: fakeDriver(statements),
    debug: false,
    target: TARGET,
    reserve: async () => reservedClient(fakeDriver(statements), pinned),
  };
  return reservedClient(fakeDriver(statements), pinned);
}

/** Run `action` under a sampled, or unsampled, request span; returns that span's id. */
async function inRequest(action: () => Promise<unknown>, sampled = true): Promise<string> {
  const request = startTelemetrySpan({
    name: 'GET /tasks',
    kind: 'server',
    remoteContext: {
      traceId: '0af7651916cd43dd8448eb211c80319c',
      spanId: 'b7ad6b7169203331',
      traceFlags: sampled ? '01' : '00',
    },
  });
  await request.run(action);
  request.finish();
  return request.context.spanId;
}

/** The shape the conventions check of a recorded span. */
function shapeOf(record: TelemetrySpanRecord): SpanShape {
  return {
    name: record.name,
    kind: record.kind,
    attributes: { ...record.attributes } as SpanShape['attributes'],
    ...(record.statusCode === 0 ? {} : { status: { code: record.statusCode, message: record.statusMessage } }),
  };
}

/** The recorded sub-resource spans, each checked against its convention. */
function databaseSpans(): TelemetrySpanRecord[] {
  const spans = collector.drainSpans().filter((span) => span.name !== 'GET /tasks');
  for (const span of spans) {
    expect({ span: span.name, violations: checkSubResourceSpan(shapeOf(span)) }).toEqual({
      span: span.name,
      violations: [],
    });
  }
  return spans;
}

beforeEach(() => {
  statements = [];
  commitRollsBack = false;
  collector = new TelemetryCollector();
  setCollector(collector);
  setPrimaryDatasource(undefined);
});

afterEach(() => {
  setCollector(undefined);
  __setTransactionConnectionFactory(undefined);
  setPrimaryDatasource(undefined);
});

describe('database spans', () => {
  specTest(
    'a query records a client span, the child of the request span, without its values',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-spans-are-shared',
      check: 'the-typescript-database-spans-match-the-fixture',
    },
    async () => {
      const sql = client();
      const parent = await inRequest(async () => {
        await sql`SELECT id, title FROM tasks WHERE workspace_id = ${'ws-secret'}`;
        await sql.unsafe("UPDATE tasks SET title = 'secret' WHERE id = 7");
      });
      const [select, update] = databaseSpans();
      expect(select).toMatchObject({
        parentSpanId: parent,
        name: 'SELECT tasks',
        kind: 3,
        statusCode: 0,
        attributes: {
          'db.system.name': 'postgresql',
          'db.namespace': 'app',
          'db.query.summary': 'SELECT tasks',
          'db.query.text': 'SELECT id, title FROM tasks WHERE workspace_id = $1',
          'db.response.returned_rows': 1,
          'server.address': 'db.internal',
          'server.port': 5432,
        },
      });
      expect(update?.attributes['db.query.text']).toBe('UPDATE tasks SET title = ? WHERE id = ?');
      expect(JSON.stringify([select, update])).not.toContain('secret');
    },
  );

  specTest(
    'a failed query ends with its SQLSTATE, never the driver message',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-spans-are-shared',
      check: 'the-typescript-database-spans-match-the-fixture',
    },
    async () => {
      const sql = client();
      await inRequest(async () => {
        await expect(Promise.resolve(sql`INSERT INTO fail_users (email) VALUES (${'a@b.c'})`)).rejects.toMatchObject({
          code: '23505',
        });
      });
      const [insert] = databaseSpans();
      expect(insert).toMatchObject({
        name: 'INSERT fail_users',
        statusCode: 2,
        statusMessage: 'db.operation_failed',
        attributes: { 'error.type': '23505', 'db.response.status_code': '23505' },
      });
      expect(insert?.attributes['db.response.returned_rows']).toBeUndefined();
    },
  );

  specTest(
    'no span outside a sampled trace',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-spans-are-shared',
      check: 'the-typescript-database-spans-match-the-fixture',
    },
    async () => {
      const sql = client();
      await inRequest(async () => {
        await sql`SELECT 1`;
        await sql.begin(async (tx) => tx`INSERT INTO tasks (id) VALUES (${1})`);
      }, false);
      await sql`SELECT 1`;
      expect(collector.drainSpans()).toEqual([]);
      expect(statements).toContain('SELECT 1');
    },
  );

  specTest(
    'a driver transaction parents its queries and records its outcome',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-transactions-parent-their-queries',
      check: 'the-typescript-transaction-span-parents-its-queries',
    },
    async () => {
      const sql = client();
      const parent = await inRequest(async () => {
        await sql.begin(async (tx) => {
          await tx`INSERT INTO tasks (id) VALUES (${1})`;
        });
        await expect(
          sql.begin(async (tx) => {
            await tx`INSERT INTO fail_tasks (id) VALUES (${2})`;
          }),
        ).rejects.toMatchObject({ code: '23505' });
      });
      const spans = databaseSpans();
      const [committed, rolledBack] = spans.filter((span) => span.name === 'transaction');
      expect(committed).toMatchObject({
        parentSpanId: parent,
        kind: 1,
        statusCode: 0,
        attributes: {
          'db.system.name': 'postgresql',
          'db.namespace': 'app',
          'putnami.db.transaction.outcome': 'commit',
        },
      });
      expect(rolledBack).toMatchObject({
        parentSpanId: parent,
        statusCode: 2,
        statusMessage: 'db.operation_failed',
        attributes: { 'putnami.db.transaction.outcome': 'rollback', 'error.type': '23505' },
      });
      expect(spans.find((span) => span.name === 'INSERT tasks')?.parentSpanId).toBe(committed?.spanId);
      expect(spans.find((span) => span.name === 'INSERT fail_tasks')?.parentSpanId).toBe(rolledBack?.spanId);
    },
  );

  specTest(
    'a lazy transaction parents its queries, and BEGIN and COMMIT make no span',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-transactions-parent-their-queries',
      check: 'the-typescript-transaction-span-parents-its-queries',
    },
    async () => {
      const pool = client();
      __setTransactionConnectionFactory(async () => pool);
      const parent = await inRequest(async () => {
        await runInTransaction(async () => {
          const sql = await useTxConnection(undefined, 'write');
          await sql`UPDATE runs SET done = true WHERE id = ${1}`;
        });
        await expect(
          runInTransaction(async () => {
            const sql = await useTxConnection(undefined, 'write');
            await sql`UPDATE runs SET done = true WHERE id = ${2}`;
            throw Object.assign(new Error('could not serialize access'), { code: '40001' });
          }),
        ).rejects.toThrow('could not serialize access');
      });
      expect(statements).toEqual([
        'BEGIN',
        'UPDATE runs SET done = true WHERE id = $1',
        'COMMIT',
        'BEGIN',
        'UPDATE runs SET done = true WHERE id = $1',
        'ROLLBACK',
      ]);
      const spans = databaseSpans();
      expect(spans.map((span) => span.name)).toEqual(['UPDATE runs', 'transaction', 'UPDATE runs', 'transaction']);
      const [first, committed, second, rolledBack] = spans;
      expect(committed).toMatchObject({
        parentSpanId: parent,
        attributes: { 'putnami.db.transaction.outcome': 'commit', 'server.address': 'db.internal' },
      });
      expect(first?.parentSpanId).toBe(committed?.spanId);
      expect(rolledBack).toMatchObject({
        parentSpanId: parent,
        statusCode: 2,
        attributes: { 'putnami.db.transaction.outcome': 'rollback', 'error.type': '40001' },
      });
      expect(second?.parentSpanId).toBe(rolledBack?.spanId);
    },
  );
});

describe('a collector that throws', () => {
  specTest(
    'loses the span, never the query or the transaction',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-spans-are-shared',
      check: 'the-typescript-database-spans-match-the-fixture',
    },
    async () => {
      collector.addSpan = () => {
        throw new Error('exporter down');
      };
      const sql = client();
      let rows = 0;
      // The request span's own record throws too; only the queries are under test.
      await inRequest(async () => {
        rows = (await sql`SELECT id FROM tasks`).length;
        await expect(Promise.resolve(sql`INSERT INTO fail_tasks (id) VALUES (${1})`)).rejects.toMatchObject({
          code: '23505',
        });
        await sql.begin(async (tx) => tx`INSERT INTO tasks (id) VALUES (${1})`);
      }).catch(() => {});
      expect(rows).toBe(1);
      expect(statements).toEqual([
        'SELECT id FROM tasks',
        'INSERT INTO fail_tasks (id) VALUES ($1)',
        'BEGIN',
        'INSERT INTO tasks (id) VALUES ($1)',
        'COMMIT',
      ]);
    },
  );
});

describe('a driver transaction callback', () => {
  specTest(
    "runs in the caller's context: what it writes there survives the transaction",
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-transactions-parent-their-queries',
      check: 'the-typescript-transaction-span-parents-its-queries',
    },
    async () => {
      const sql = client();
      let written: unknown;
      await inRequest(async () => {
        await sql.begin(async (tx) => {
          (tryContext() as Record<string, unknown>)['written'] = 'yes';
          await tx`INSERT INTO tasks (id) VALUES (${1})`;
        });
        written = (tryContext() as Record<string, unknown>)['written'];
      });
      expect(written).toBe('yes');
      const spans = databaseSpans();
      const transaction = spans.find((span) => span.name === 'transaction');
      expect(spans.find((span) => span.name === 'INSERT tasks')?.parentSpanId).toBe(transaction?.spanId);
    },
  );
});

describe('transaction statements', () => {
  specTest(
    'only BEGIN, COMMIT and ROLLBACK alone make no span',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-spans-are-shared',
      check: 'the-typescript-database-spans-match-the-fixture',
    },
    async () => {
      const sql = client();
      await inRequest(async () => {
        await sql.unsafe('BEGIN');
        await sql.unsafe('ROLLBACK TO SAVEPOINT sp');
        await sql.unsafe("COMMIT PREPARED 'x'");
        await sql.unsafe('BEGIN; INSERT INTO tasks (id) VALUES (1); COMMIT');
        await sql.unsafe('COMMIT');
      });
      expect(databaseSpans().map((span) => span.attributes['db.query.text'])).toEqual([
        'ROLLBACK TO SAVEPOINT sp',
        'COMMIT PREPARED ?',
        'BEGIN; INSERT INTO tasks (id) VALUES (?); COMMIT',
      ]);
    },
  );
});

describe('a commit the server rolls back', () => {
  specTest(
    'records a failed rollback, not a commit',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-transactions-parent-their-queries',
      check: 'the-typescript-transaction-span-parents-its-queries',
    },
    async () => {
      const pool = client();
      __setTransactionConnectionFactory(async () => pool);
      commitRollsBack = true;
      await inRequest(async () => {
        await runInTransaction(async () => {
          const sql = await useTxConnection(undefined, 'write');
          await sql`UPDATE runs SET done = true WHERE id = ${1}`;
        });
      });
      const transaction = databaseSpans().find((span) => span.name === 'transaction');
      expect(transaction).toMatchObject({
        statusCode: 2,
        statusMessage: 'db.operation_failed',
        attributes: { 'putnami.db.transaction.outcome': 'rollback', 'error.type': '_OTHER' },
      });
    },
  );
});

describe('databaseErrorType', () => {
  specTest(
    'names a failure by its SQLSTATE or its transport kind, never by its message',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-spans-are-shared',
      check: 'the-typescript-database-spans-match-the-fixture',
    },
    () => {
      expect(databaseErrorType(Object.assign(new Error('x'), { code: '23505' }))).toBe('23505');
      expect(databaseErrorType({ code: 'UNIQUE_VIOLATION', pgCode: '23505' })).toBe('23505');
      expect(databaseErrorType(new Error('wrapper', { cause: { code: '40P01' } }))).toBe('40P01');
      expect(databaseErrorType(new DOMException('aborted', 'AbortError'))).toBe('canceled');
      expect(databaseErrorType(new DOMException('late', 'TimeoutError'))).toBe('timeout');
      expect(databaseErrorType({ code: 'ECONNREFUSED' })).toBe('connection');
      expect(databaseErrorType({ code: 'EPIPE' })).toBe('connection');
      expect(databaseErrorType({ code: 'EBUSY' })).toBe('_OTHER');
      expect(databaseErrorType({ code: 'ERR_POSTGRES_QUERY_CANCELLED' })).toBe('canceled');
      expect(databaseErrorType({ code: 'ERR_POSTGRES_CONNECTION_CLOSED' })).toBe('connection');
      expect(databaseErrorType(new Error('boom'))).toBe('_OTHER');
      expect(databaseErrorType('boom')).toBe('_OTHER');
    },
  );
});
