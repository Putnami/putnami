import { afterEach, beforeEach, describe, expect, it, spyOn } from 'bun:test';
import { setCollector, startTelemetrySpan, TelemetryCollector } from '@putnami/application';
import { drainMetrics } from '@putnami/application/testing';
import {
  DateIso,
  Int,
  Optional,
  resetConfigLoader,
  resetDefaultLogger,
  runInContext,
  setRootLogger,
  tryContext,
} from '@putnami/runtime';
import { MemoryLogger } from '@putnami/runtime/testing';
import { specTest } from '@putnami/spectest';
import type { SQL } from 'bun';
import { QueryAbortError } from '../src/abort';
import { closeAllDatabases, database } from '../src/factory';
import { Column, entityHelper, Key, Repository, RepositoryError, RepositoryErrorCode, Table } from '../src/index';
import { setDatabaseBindingOverride } from '../src/postgres/binding';
import {
  createDriverPool,
  type LeasedMember,
  leaseMember,
  leaseMemberNow,
  memberSharerNow,
} from '../src/postgres/driver-pool';
import { __setPhysicalPoolFactoryForTests, driverOptions } from '../src/postgres/physical-pool';
import { createDatasourceClient } from '../src/postgres/datasource-client';
import { asDriverRows, clientRows, isDriverResult, runNowOf } from '../src/postgres/sql-query';
import { driverEntity } from '../src/repository/driver-entity';
import { compiledCount, compiledFind } from '../src/repository/find-statement';
import type { SqlClient } from '../src/sql-client';
import { __setTransactionConnectionFactory, poolClientNow, withTransaction } from '../src/transaction';

/**
 * A find on the pool's client sends its compiled template in the turn it is
 * called, straight to a member whose session holds the datasource's path, and
 * reads each driver row into its entity once: the entities the client's rows
 * make, the cancellation of abortableQuery, the metrics of every find. Any
 * other find takes the client's own path, as before.
 */

const HOOKS = Symbol.for('putnami.request.abortHooks.v2');
const CREATED = new Date('2026-01-02T03:04:05.000Z');

/** A driver query as `Bun.SQL` makes one: a Promise subclass that runs on its first then() or execute(). */
class FakeQuery extends Promise<unknown> {
  static override get [Symbol.species]() {
    return Promise;
  }
  executed = false;
  answered = false;
  cancels = 0;
  readonly settle: (value: unknown) => void;
  readonly fail: (reason: unknown) => void;

  constructor(
    readonly strings: TemplateStringsArray | undefined,
    readonly text: string,
    readonly params: readonly unknown[],
  ) {
    let settle!: (value: unknown) => void;
    let fail!: (reason: unknown) => void;
    super((resolve, reject) => {
      settle = resolve;
      fail = reject;
    });
    this.settle = settle;
    this.fail = fail;
  }

  // biome-ignore lint/suspicious/noThenProperty: a driver query is a promise
  override then<A = unknown, B = never>(
    onfulfilled?: ((value: unknown) => A | PromiseLike<A>) | null,
    onrejected?: ((reason: unknown) => B | PromiseLike<B>) | null,
  ): Promise<A | B> {
    this.execute();
    return super.then(onfulfilled, onrejected);
  }

  execute(): this {
    if (executeFails !== undefined) throw executeFails;
    this.executed = true;
    return this;
  }
  values(): this {
    return this;
  }
  raw(): this {
    return this;
  }
  simple(): this {
    return this;
  }
  cancel(): void {
    this.cancels++;
  }
}

/** The text `Bun.SQL`'s query builder writes for a template whose values are each one parameter. */
function driverText(strings: TemplateStringsArray): string {
  let text = strings[0] ?? '';
  for (let i = 1; i < strings.length; i++) text += `$${i} ${strings[i]}`;
  return text;
}

/** A driver result: rows, with the count and command the driver sets. */
function result(rows: unknown[]): unknown[] {
  return Object.assign(rows, { count: rows.length, command: 'SELECT' });
}

/** Statements the members settle themselves: the pool's ping and the path sets. */
const SETTLED_AT_ONCE = new Set(['SELECT 1', 'RESET search_path']);

let sent: FakeQuery[] = [];
/** What the next statement a member is given throws when it is built, or when it is executed. */
let buildFails: Error | undefined;
let executeFails: Error | undefined;
let pool: SQL | undefined;
let previousOverride: string | undefined;

function fakeMember(): SQL {
  const record = (query: FakeQuery): FakeQuery => {
    if (buildFails !== undefined && !SETTLED_AT_ONCE.has(query.text)) throw buildFails;
    sent.push(query);
    if (SETTLED_AT_ONCE.has(query.text)) query.settle(result([]));
    return query;
  };
  const member = (first: unknown, ...values: unknown[]) => {
    if (Array.isArray(first) && Array.isArray((first as { raw?: unknown }).raw)) {
      const strings = first as unknown as TemplateStringsArray;
      return record(new FakeQuery(strings, strings.join('?'), values));
    }
    return { fragment: [first, ...values] };
  };
  return Object.assign(member, {
    unsafe: (text: string, parameters?: unknown[]) => record(new FakeQuery(undefined, text, parameters ?? [])),
    close: async () => {},
    end: async () => {},
  }) as unknown as SQL;
}

const Items = Table(
  'now_items',
  {
    id: Key(String),
    ownerId: Column(String),
    isDone: Column(Boolean),
    label: Column(Optional(String)),
    createdAt: Column(DateIso, { columnName: 'created_at' }),
  },
  { db: 'read-now' },
);

/** A driver row of Items, its columns as PostgreSQL names them. */
function itemRow(id: string): Record<string, unknown> {
  return { id, owner_id: 'o1', is_done: false, label: null, created_at: CREATED };
}

const ITEM = { ownerId: 'o1', isDone: false, label: null, createdAt: CREATED.toISOString() };

/** The statements a test sent, past the ping and the path sets. */
function statements(): FakeQuery[] {
  return sent.filter((query) => !SETTLED_AT_ONCE.has(query.text));
}

/** Opens the datasource and gives its member the datasource's path: a find then runs on it at once. */
async function primed(): Promise<void> {
  const client = await database('read-now');
  await client`SELECT 1`;
}

function memberIsFree(): boolean {
  const lease = leaseMember(pool as SQL);
  if (lease === undefined || lease instanceof Promise) {
    lease?.then((member) => member.release());
    return false;
  }
  lease.release();
  return true;
}

function memberIsFreeOf(own: SQL): boolean {
  const lease = leaseMemberNow(own);
  lease?.release();
  return lease !== undefined;
}

beforeEach(() => {
  sent = [];
  buildFails = undefined;
  executeFails = undefined;
  pool = undefined;
  previousOverride = setDatabaseBindingOverride(undefined);
  process.env.CONFIG_DATA = JSON.stringify({
    database: {
      'read-now': { host: '127.0.0.1', port: 5432, database: 'app', user: 'app', password: 'app', poolSize: 1 },
    },
  });
  resetConfigLoader();
  __setPhysicalPoolFactoryForTests((options) => {
    pool = createDriverPool(driverOptions(options), fakeMember);
    return pool;
  });
});

afterEach(async () => {
  setCollector(undefined);
  __setTransactionConnectionFactory(undefined);
  await closeAllDatabases();
  __setPhysicalPoolFactoryForTests(undefined);
  setDatabaseBindingOverride(previousOverride);
  delete process.env.CONFIG_DATA;
  resetConfigLoader();
});

describe('a compiled find on the pool client', () => {
  specTest(
    'selects the schema columns under their properties and reads each driver row in place',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'compiled-find-reads-rows-in-place',
      check: 'a-compiled-find-selects-the-schema-columns-and-reads-its-rows-in-place',
    },
    async () => {
      await primed();
      const found = new Repository(Items).get({ id: 'i1' });
      const [query] = statements();
      expect(query?.text).toBe(
        'SELECT "id", "owner_id" AS "ownerId", "is_done" AS "isDone", "label", "created_at" AS "createdAt" FROM "now_items" WHERE "id" = $1  LIMIT $2 ',
      );
      // The driver's row holds the properties: it is the entity, its values read as the client reads them.
      const row = { id: 'i1', ownerId: 'o1', isDone: false, label: null, createdAt: CREATED };
      query?.settle(result([row]));
      const entity = await found;
      expect(entity as unknown).toBe(row);
      expect(entity as unknown).toEqual({ id: 'i1', ...ITEM });

      // A find with an operator is composed, and selects every column as before.
      const composed = runInContext({}, () => {
        withTransaction();
        return new Repository(Items).find({ id: { in: ['i1'] } } as never);
      }) as Promise<unknown>;
      await Bun.sleep(0);
      const last = statements().at(-1);
      expect(driverText(last?.strings as TemplateStringsArray).trim()).toStartWith('SELECT * FROM ');
      last?.settle(result([itemRow('i1')]));
      expect<unknown>(await composed).toEqual([{ id: 'i1', ...ITEM }]);
    },
  );

  it('sends its compiled template in the turn it is called, straight to the member, and reads the driver row once', async () => {
    await primed();
    const found = new Repository(Items).get({ id: 'i1' });

    const [query] = statements();
    // The compiled template goes as the text the driver would build from it, and its parameters.
    expect(query?.strings).toBeUndefined();
    expect(query?.text).toBe(driverText(compiledFind(entityHelper(Items), { id: 'x' }, undefined, false, []) as never));
    expect(query?.params).toEqual(['i1', 1]);
    expect(query?.executed).toBe(true);

    query?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
    expect(memberIsFree()).toBe(true);
  });

  it('reads what the client path reads, an ORDER BY and an OFFSET too', async () => {
    await primed();
    const rows = [itemRow('i1'), { ...itemRow('i2'), is_done: true, label: 'two' }];
    const direct = new Repository(Items).find({ ownerId: 'o1' }, { orderBy: 'createdAt desc', limit: 5, offset: 2 });
    const [query] = statements();
    expect(query?.params).toEqual(['o1', 5, 2]);
    query?.settle(result(rows.map((row) => ({ ...row }))));

    // In transactional mode, a read takes the client's own path: it waits a turn for its connection.
    const before = sent.length;
    const viaClient = runInContext({}, () => {
      withTransaction();
      return new Repository(Items).find({ ownerId: 'o1' }, { orderBy: 'createdAt desc', limit: 5, offset: 2 });
    }) as Promise<unknown>;
    expect(sent.length).toBe(before);
    await Bun.sleep(0);
    const [, other] = statements();
    expect(driverText(other?.strings as TemplateStringsArray)).toBe(query?.text as never);
    other?.settle(result(rows.map((row) => ({ ...row }))));

    expect<unknown>(await direct).toEqual(await viaClient);
    expect<unknown>(await direct).toEqual([
      { id: 'i1', ...ITEM },
      { id: 'i2', ...ITEM, isDone: true, label: 'two' },
    ]);
  });

  specTest(
    'fails when more rows match than maxRowLimit, on the pool and in a transaction, and returns every row up to it',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'a-find-is-never-cut',
      check: 'a-find-past-the-row-ceiling-fails-instead-of-returning-a-part',
    },
    async () => {
      await primed();
      const repository = new Repository(Items);
      (repository as unknown as { _maxRowLimit: number })._maxRowLimit = 3;
      const rows = (count: number) => result(Array.from({ length: count }, (_, i) => itemRow(`i${i}`)));
      const inTransaction = (find: () => Promise<unknown[]>) =>
        runInContext({}, () => {
          withTransaction();
          return find();
        }) as Promise<unknown[]>;

      for (const path of [(find: () => Promise<unknown[]>) => find(), inTransaction]) {
        for (const options of [undefined, { limit: 100 }, { limit: 4 }]) {
          // The row after the ceiling is asked for, and fails the find.
          const cut = path(() => repository.find({ ownerId: 'o1' }, options));
          await Bun.sleep(0);
          expect(statements().at(-1)?.params).toEqual(['o1', 4]);
          statements().at(-1)?.settle(rows(4));
          const error = await cut.catch((reason: unknown) => reason);
          expect(error).toBeInstanceOf(RepositoryError);
          expect((error as RepositoryError).code).toBe(RepositoryErrorCode.TooManyRows);
          expect((error as RepositoryError).message).toContain('find() on "now_items" matches more than 3 rows');

          const whole = path(() => repository.find({ ownerId: 'o1' }, options));
          await Bun.sleep(0);
          statements().at(-1)?.settle(rows(3));
          expect(await whole).toHaveLength(3);
        }
        // A limit the ceiling allows is a page the caller asked for.
        const page = path(() => repository.find({ ownerId: 'o1' }, { limit: 3 }));
        await Bun.sleep(0);
        expect(statements().at(-1)?.params).toEqual(['o1', 3]);
        statements().at(-1)?.settle(rows(3));
        expect(await page).toHaveLength(3);
      }
      expect(memberIsFree()).toBe(true);
    },
  );

  it('gives the member back and rejects with the driver error normalized when the statement fails', async () => {
    await primed();
    const found = new Repository(Items).get({ id: 'i1' });
    statements()[0]?.fail(Object.assign(new Error('duplicate key'), { errno: '23505' }));

    const error = await found.then(
      () => undefined,
      (reason: unknown) => reason,
    );
    expect((error as { code?: unknown }).code).toBe('23505');
    expect(memberIsFree()).toBe(true);
  });

  it('settles a get in the continuation that reads its row, as a find settles: no promise of its own', async () => {
    await primed();
    const settled: string[] = [];
    const viaGet = new Repository(Items).get({ id: 'i1' }).then((entity) => {
      settled.push('get');
      return entity;
    });
    const viaFind = new Repository(Items).find({ id: 'i2' }, { limit: 1 }).then((entities) => {
      settled.push('find');
      return entities;
    });
    const [first, second] = statements();
    expect(first?.params).toEqual(['i1', 1]);
    expect(second?.params).toEqual(['i2', 1]);
    // Answered in this order, the get settles first: it adds no turn to the find's.
    first?.settle(result([itemRow('i1')]));
    second?.settle(result([itemRow('i2')]));

    expect<unknown>(await viaGet).toEqual({ id: 'i1', ...ITEM });
    expect<unknown>(await viaFind).toEqual([{ id: 'i2', ...ITEM }]);
    expect(settled).toEqual(['get', 'find']);
  });

  it('settles a get that finds no row with undefined, and records its find', async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);

    const found = new Repository(Items).get({ id: 'missing' });
    statements()[0]?.settle(result([]));

    expect(await found).toBeUndefined();
    expect(drainMetrics(collector).counters['sql.find.now_items']).toBe(1);
    expect(memberIsFree()).toBe(true);
  });

  it('records the one row a get read, or none, in its query record', async () => {
    await primed();
    const logger = new MemoryLogger();
    setRootLogger(logger);
    const found = new Repository(Items).get({ id: 'i1' });
    statements()[0]?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
    const missing = new Repository(Items).get({ id: 'missing' });
    statements()[1]?.settle(result([]));
    expect(await missing).toBeUndefined();
    const inTransaction = runInContext({}, () => {
      withTransaction();
      return new Repository(Items).get({ id: 'i3' });
    }) as Promise<unknown>;
    await Bun.sleep(0);
    statements()[2]?.settle(result([itemRow('i3')]));
    expect<unknown>(await inTransaction).toEqual({ id: 'i3', ...ITEM });

    const rowCounts = logger.entries
      .filter((entry) => entry.message === 'query executed')
      .map(
        (entry) => (entry.data?.[0] as Record<string, Record<string, unknown>> | undefined)?.['database']?.['rowCount'],
      );
    expect(rowCounts).toEqual([1, 0, 1]);
  });

  it('reads the first entity of a get that takes the client path, in a transaction', async () => {
    await primed();
    const found = runInContext({}, () => {
      withTransaction();
      return new Repository(Items).get({ id: 'i1' });
    }) as Promise<unknown>;
    await Bun.sleep(0);
    const [query] = statements();
    expect(query?.params).toEqual(['i1', 1]);
    query?.settle(result([itemRow('i1')]));

    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
  });

  it('settles a get on the connection of a transaction in the continuation that reads its row, as a find settles', async () => {
    await primed();
    const settled: string[] = [];
    const [viaGet, viaFind] = runInContext({}, () => {
      withTransaction();
      const get = new Repository(Items).get({ id: 'i1' }).then((entity) => {
        settled.push('get');
        return entity;
      });
      const find = new Repository(Items).find({ id: 'i2' }, { limit: 1 }).then((entities) => {
        settled.push('find');
        return entities;
      });
      return [get, find] as const;
    }) as unknown as readonly [Promise<unknown>, Promise<unknown>];
    await Bun.sleep(0);
    const [first, second] = statements();
    expect(first?.params).toEqual(['i1', 1]);
    expect(second?.params).toEqual(['i2', 1]);
    first?.settle(result([itemRow('i1')]));
    second?.settle(result([itemRow('i2')]));

    expect<unknown>(await viaGet).toEqual({ id: 'i1', ...ITEM });
    expect<unknown>(await viaFind).toEqual([{ id: 'i2', ...ITEM }]);
    expect(settled).toEqual(['get', 'find']);
  });

  it('records the metrics of a find, and of a failed one', async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);

    const found = new Repository(Items).get({ id: 'i1' });
    statements()[0]?.settle(result([itemRow('i1')]));
    await found;
    const failed = new Repository(Items).get({ id: 'i2' });
    statements()[1]?.fail(new Error('connection lost'));
    await failed.catch(() => undefined);

    const bucket = drainMetrics(collector);
    expect(bucket.counters['sql.find.now_items']).toBe(1);
    expect(bucket.histograms['sql.find.now_items.duration']?.count).toBe(1);
    expect(bucket.counters['sql.find.now_items.error']).toBe(1);
    expect(bucket.counters['sql.query.error']).toBe(1);
    expect(bucket.histograms['sql.query.duration']?.count).toBe(2);
  });

  it('records a slow query for a find that crosses the threshold, and none under it or with no threshold', async () => {
    await primed();
    const logger = new MemoryLogger();
    setRootLogger(logger);
    try {
      const collector = new TelemetryCollector();
      setCollector(collector);
      const slow = new Repository(Items);
      (slow as unknown as { _slowQueryThresholdMs: number })._slowQueryThresholdMs = 1;
      const found = slow.get({ id: 'i1' });
      await Bun.sleep(10);
      statements()[0]?.settle(result([itemRow('i1')]));
      await found;

      const entry = logger.entries.find((e) => e.message === 'slow query');
      expect(entry?.level).toBe('warn');
      const group = (entry?.data?.[0] as { database?: Record<string, unknown> } | undefined)?.database;
      expect(group).toMatchObject({ operation: 'find', table: 'now_items', outcome: 'success', thresholdMs: 1 });
      expect(group?.['durationMs'] as number).toBeGreaterThanOrEqual(1);
      expect(drainMetrics(collector).counters['sql.query.slow']).toBe(1);

      // A threshold it stays under, and no threshold at all, record none.
      logger.entries.length = 0;
      for (const threshold of [60_000, 0]) {
        const repository = new Repository(Items);
        (repository as unknown as { _slowQueryThresholdMs: number })._slowQueryThresholdMs = threshold;
        const quick = repository.get({ id: 'i2' });
        statements()
          .at(-1)
          ?.settle(result([itemRow('i2')]));
        await quick;
      }
      expect(logger.entries.find((e) => e.message === 'slow query')).toBeUndefined();
      expect(drainMetrics(collector).counters['sql.query.slow']).toBeUndefined();
    } finally {
      resetDefaultLogger();
    }
  });

  it('refuses an unknown property before anything is sent, with the error of the client path', async () => {
    await primed();
    const error = await new Repository(Items).find({ bogus: 1 } as never).catch((reason: unknown) => reason);
    expect((error as Error).message).toContain('Unknown property "bogus"');
    expect(statements()).toEqual([]);
  });
});

describe('the span of a compiled find on the pool client', () => {
  /** Runs `action` under a sampled, or unsampled, request span; returns that span's id. */
  async function inRequest(action: () => Promise<unknown>, sampled = true): Promise<string> {
    const request = startTelemetrySpan({
      name: 'GET /items',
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

  /** The spans the finds recorded, past the request's. */
  function findSpans(collector: TelemetryCollector) {
    return collector.drainSpans().filter((span) => span.name !== 'GET /items');
  }

  it('ends a span, the child of the request span, once the driver answered, and gives the member back', async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);
    const parent = await inRequest(async () => {
      const found = new Repository(Items).get({ id: 'i1' });
      statements()[0]?.settle(result([itemRow('i1')]));
      await found;
    });

    const [span, ...others] = findSpans(collector);
    expect(others).toEqual([]);
    expect(span).toMatchObject({ parentSpanId: parent, name: 'SELECT now_items', kind: 3, statusCode: 0 });
    expect(memberIsFree()).toBe(true);
  });

  it("fails its span with the server's SQLSTATE when the driver fails, and gives the member back", async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);
    await inRequest(async () => {
      const found = new Repository(Items).get({ id: 'i1' });
      statements()[0]?.fail(Object.assign(new Error('duplicate key'), { errno: '23505' }));
      await found.catch(() => undefined);
    });

    const [span] = findSpans(collector);
    expect(span?.statusCode).toBe(2);
    expect(span?.attributes['error.type']).toBe('23505');
    expect(memberIsFree()).toBe(true);
  });

  it('records no span under an unsampled request', async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);
    await inRequest(async () => {
      const found = new Repository(Items).get({ id: 'i1' });
      statements()[0]?.settle(result([itemRow('i1')]));
      await found;
    }, false);

    expect(findSpans(collector)).toEqual([]);
    expect(memberIsFree()).toBe(true);
  });
});

describe('a compiled count on the pool client', () => {
  it('sends a count in the turn it is called, reads its total and records it as its row count', async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);
    const counted = new Repository(Items).count({ ownerId: 'o1' });

    const [query] = statements();
    expect(query?.strings).toBeUndefined();
    expect(query?.text).toBe(driverText(compiledCount(entityHelper(Items), { ownerId: 'x' }, []) as never));
    expect(query?.params).toEqual(['o1']);
    query?.settle(result([{ total: 7 }]));
    expect(await counted).toBe(7);
    expect(memberIsFree()).toBe(true);

    const failed = new Repository(Items).count();
    statements()[1]?.fail(new Error('connection lost'));
    await failed.catch(() => undefined);
    const bucket = drainMetrics(collector);
    expect(bucket.counters['sql.count.now_items']).toBe(1);
    expect(bucket.counters['sql.count.now_items.error']).toBe(1);
  });

  it('counts in transactional mode on the client path, with the same template', async () => {
    await primed();
    const direct = new Repository(Items).count({ ownerId: 'o1' });
    const [query] = statements();
    query?.settle(result([{ total: 2 }]));
    const viaClient = runInContext({}, () => {
      withTransaction();
      return new Repository(Items).count({ ownerId: 'o1' });
    }) as Promise<unknown>;
    await Bun.sleep(0);
    const [, other] = statements();
    expect(driverText(other?.strings as TemplateStringsArray)).toBe(query?.text as never);
    other?.settle(result([{ total: 2 }]));
    expect(await viaClient).toBe(await direct);
  });
});

describe('a compiled find that fails before the driver answers', () => {
  it('rejects with what building the statement throws, and gives the member back', async () => {
    await primed();
    buildFails = new Error('cannot build the statement');
    const error = await new Repository(Items).get({ id: 'i1' }).catch((reason: unknown) => reason);
    expect(error).toBe(buildFails);
    expect(statements()).toEqual([]);
    expect(memberIsFree()).toBe(true);
  });

  it('rejects with what executing the statement throws, and gives the member back', async () => {
    await primed();
    executeFails = new Error('cannot execute the statement');
    const error = await new Repository(Items).get({ id: 'i1' }).catch((reason: unknown) => reason);
    expect(error).toBe(executeFails);
    expect(memberIsFree()).toBe(true);
  });
});

describe('a compiled find whose member cannot be given back', () => {
  /**
   * A pool of one member on a clock the test moves, whose member factory fails
   * on demand: giving back a member past its lifetime opens its replacement
   * for the operation that waits, and that throws.
   */
  async function expired(): Promise<{ later: () => void; failOpen: () => void; unhandled: unknown[] }> {
    let clock = 0;
    let opening = true;
    __setPhysicalPoolFactoryForTests((options) => {
      pool = createDriverPool(
        driverOptions(options),
        () => {
          if (!opening) throw new Error('cannot open a member');
          return fakeMember();
        },
        () => clock,
      );
      return pool;
    });
    await primed();
    const unhandled: unknown[] = [];
    process.on('unhandledRejection', (reason) => unhandled.push(reason));
    return {
      later: () => {
        clock += 100 * 60 * 1000;
      },
      failOpen: () => {
        opening = false;
      },
      unhandled,
    };
  }

  afterEach(() => {
    process.removeAllListeners('unhandledRejection');
  });

  it('settles its caller with what the release threw, and leaves no rejection unhandled', async () => {
    const { later, failOpen, unhandled } = await expired();
    const found = new Repository(Items).get({ id: 'i1' });
    const [query] = statements();
    // An operation waits for the one member, which retires once the find gives it back.
    const waiting = leaseMember(pool as SQL, undefined) as Promise<LeasedMember>;
    waiting.catch(() => undefined);
    later();
    failOpen();

    query?.settle(result([itemRow('i1')]));
    const error = await Promise.race([
      found.then(
        () => 'resolved',
        (reason: unknown) => reason,
      ),
      Bun.sleep(100).then(() => 'unsettled'),
    ]);
    expect(error).toBeInstanceOf(Error);
    expect((error as Error).message).toBe('cannot open a member');
    await Bun.sleep(10);
    expect(unhandled).toEqual([]);
  });

  it('settles its caller with what the release threw when the statement failed too', async () => {
    const { later, failOpen, unhandled } = await expired();
    const found = new Repository(Items).get({ id: 'i1' });
    const [query] = statements();
    const waiting = leaseMember(pool as SQL, undefined) as Promise<LeasedMember>;
    waiting.catch(() => undefined);
    later();
    failOpen();

    query?.fail(new Error('connection lost'));
    const error = await Promise.race([
      found.then(
        () => 'resolved',
        (reason: unknown) => reason,
      ),
      Bun.sleep(100).then(() => 'unsettled'),
    ]);
    expect((error as Error).message).toBe('cannot open a member');
    await Bun.sleep(10);
    expect(unhandled).toEqual([]);
  });
});

describe('the cancellation of a compiled find on the pool client', () => {
  /** Request abort hooks as the HTTP request context holds them. */
  function hooks() {
    const listeners = new Set<() => void>();
    let aborted = false;
    return {
      listeners,
      abort: () => {
        aborted = true;
        for (const listener of [...listeners]) listener();
      },
      context: {
        [HOOKS]: {
          [Symbol.for('putnami.request.aborted')]: () => aborted,
          [Symbol.for('putnami.request.onAbort')]: (listener: () => void) => listeners.add(listener),
          [Symbol.for('putnami.request.offAbort')]: (listener: () => void) => listeners.delete(listener),
        },
      },
    };
  }

  it('sends nothing once the request was aborted', async () => {
    await primed();
    const request = hooks();
    request.abort();
    const found = runInContext(request.context, () => new Repository(Items).get({ id: 'i1' })) as Promise<unknown>;
    expect(await found.catch((reason: unknown) => reason)).toBeInstanceOf(QueryAbortError);
    expect(statements()).toEqual([]);
  });

  it('unwinds at the abort even when the driver never answers, and cancels the statement', async () => {
    await primed();
    const request = hooks();
    const found = runInContext(request.context, () => new Repository(Items).get({ id: 'i1' })) as Promise<unknown>;
    const [query] = statements();
    expect(request.listeners.size).toBe(1);

    request.abort();
    expect(await found.catch((reason: unknown) => reason)).toBeInstanceOf(QueryAbortError);
    expect(query?.cancels).toBe(1);

    // A result that comes after the abort is dropped, and the member given back.
    query?.settle(result([itemRow('i1')]));
    await Bun.sleep(0);
    expect(memberIsFree()).toBe(true);
  });

  it('unwinds a count at the abort, and cancels its statement, as a find', async () => {
    await primed();
    const request = hooks();
    const counted = runInContext(request.context, () => new Repository(Items).count()) as Promise<unknown>;
    const [query] = statements();
    expect(request.listeners.size).toBe(1);
    request.abort();
    expect(await counted.catch((reason: unknown) => reason)).toBeInstanceOf(QueryAbortError);
    expect(query?.cancels).toBe(1);
    query?.settle(result([{ total: 1 }]));
    await Bun.sleep(0);
    expect(memberIsFree()).toBe(true);
  });

  it('listens to the request once per statement, until the statement settles', async () => {
    await primed();
    const request = hooks();
    const found = runInContext(request.context, () => new Repository(Items).get({ id: 'i1' })) as Promise<unknown>;
    expect(request.listeners.size).toBe(1);
    statements()[0]?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
    expect(request.listeners.size).toBe(0);
  });

  it('follows a context signal of its own', async () => {
    await primed();
    const controller = new AbortController();
    const found = runInContext({ signal: controller.signal }, () =>
      new Repository(Items).get({ id: 'i1' }),
    ) as Promise<unknown>;
    const [query] = statements();
    controller.abort();
    expect(await found.catch((reason: unknown) => reason)).toBeInstanceOf(QueryAbortError);
    expect(query?.cancels).toBe(1);
  });
});

describe('a find that takes the client path', () => {
  it('waits behind a queued operation instead of joining the member before it', async () => {
    await primed();
    // The one member is shared under the datasource's path, and an operation
    // that needs it alone waits: the find may not join the member before it.
    const sharing = leaseMember(pool as SQL, '') as LeasedMember;
    const alone = leaseMember(pool as SQL) as Promise<LeasedMember>;
    const found = new Repository(Items).get({ id: 'i1' });
    expect(statements()).toEqual([]);

    sharing.release();
    const member = await alone;
    await Bun.sleep(0);
    expect(statements()).toEqual([]);

    member.release();
    await Bun.sleep(0);
    statements()[0]?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
  });

  it('waits for a member when none is free or shareable now', async () => {
    await primed();
    const held = leaseMember(pool as SQL) as LeasedMember;
    const found = new Repository(Items).get({ id: 'i1' });
    expect(statements()).toEqual([]);

    held.release();
    await Bun.sleep(0);
    statements()[0]?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
  });

  it('sets the path first on a member whose session holds another one', async () => {
    await primed();
    const member = leaseMember(pool as SQL) as LeasedMember;
    member.session.searchPath = 'elsewhere';
    member.release();

    const found = new Repository(Items).get({ id: 'i1' });
    await Bun.sleep(0);
    const texts = sent.map((query) => query.text);
    expect(texts.slice(-2)).toEqual([
      'RESET search_path',
      'SELECT "id", "owner_id" AS "ownerId", "is_done" AS "isDone", "label", "created_at" AS "createdAt" FROM "now_items" WHERE "id" = ? LIMIT ?',
    ]);
    statements()[0]?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
  });

  it('replays a query of the client compared as a value as a fragment, on the connection', async () => {
    await primed();
    const client = await database('read-now');
    const owner = client`SELECT 'o1'`;
    const found = new Repository(Items).find({ ownerId: owner as never });
    expect(statements()).toEqual([]);
    await Bun.sleep(0);
    // The fake member builds the nested query as it builds any template; the
    // client hands it to the outer statement, unsent.
    const [nested, query] = statements();
    expect(nested?.text).toBe("SELECT 'o1'");
    expect(nested?.executed).toBe(false);
    expect(query?.text).toBe(
      'SELECT "id", "owner_id" AS "ownerId", "is_done" AS "isDone", "label", "created_at" AS "createdAt" FROM "now_items" WHERE "owner_id" = ? LIMIT ?',
    );
    expect(query?.params[0]).toBe(nested);
    query?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual([{ id: 'i1', ...ITEM }]);
  });

  it('opens a datasource that is not open yet', async () => {
    const found = new Repository(Items).get({ id: 'i1' });
    expect(statements()).toEqual([]);
    for (let turn = 0; turn < 10 && statements().length === 0; turn++) await Bun.sleep(0);
    statements()[0]?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
  });

  it('runs on the connection of a subclass that overrides conn()', async () => {
    await primed();
    const answered: unknown[] = [];
    const own = Object.assign(
      (strings: TemplateStringsArray, ...params: unknown[]) => {
        answered.push([strings.join('?'), params]);
        return Promise.resolve(result([{ id: 'i9', ownerId: 'o9' }]));
      },
      { unsafe: () => Promise.resolve(result([])) },
    ) as unknown as SqlClient;
    class Routed extends Repository<typeof Items> {
      override conn(): Promise<SqlClient> {
        return Promise.resolve(own);
      }
    }
    expect<unknown>(await new Routed(Items).get({ id: 'i9' })).toEqual({ id: 'i9', ownerId: 'o9' });
    expect(answered).toEqual([
      [
        'SELECT "id", "owner_id" AS "ownerId", "is_done" AS "isDone", "label", "created_at" AS "createdAt" FROM "now_items" WHERE "id" = ? LIMIT ?',
        ['i9', 1],
      ],
    ]);
    expect(statements()).toEqual([]);
  });

  it('keeps an overriding find: findOne reads its first entity, and rejects what it throws', async () => {
    class Overriding extends Repository<typeof Items> {
      override find(): never {
        throw new Error('overridden');
      }
    }
    expect(
      await new Overriding(Items).findOne({ id: 'i1' }).catch((reason: unknown) => (reason as Error).message),
    ).toBe('overridden');
    class Listing extends Repository<typeof Items> {
      override find() {
        return Promise.resolve([{ id: 'first' }, { id: 'second' }] as never);
      }
    }
    expect(await new Listing(Items).get({ id: 'i1' })).toEqual({ id: 'first' } as never);
  });
});

describe('findOne and get reach the find they are given', () => {
  it('reaches a find patched on the prototype, and the original again once it is restored', async () => {
    const spy = spyOn(Repository.prototype, 'find').mockResolvedValue([{ id: 'patched' }] as never);
    try {
      expect(await new Repository(Items).findOne({ id: 'i1' })).toEqual({ id: 'patched' } as never);
      expect(await new Repository(Items).get({ id: 'i1' })).toEqual({ id: 'patched' } as never);
      expect(spy).toHaveBeenCalledTimes(2);
      expect(spy.mock.calls[0]?.[0]).toEqual({ id: 'i1' });
      expect(spy.mock.calls[0]?.[1]).toEqual({ limit: 1 });
    } finally {
      spy.mockRestore();
    }
    expect(statements()).toEqual([]);

    await primed();
    const found = new Repository(Items).get({ id: 'i1' });
    statements()[0]?.settle(result([itemRow('i1')]));
    expect<unknown>(await found).toEqual({ id: 'i1', ...ITEM });
  });

  it('reaches a find assigned on the instance', async () => {
    const repository = new Repository(Items);
    const calls: unknown[] = [];
    repository.find = (async (filters: unknown, options: unknown) => {
      calls.push([filters, options]);
      return [{ id: 'own' }, { id: 'other' }];
    }) as never;
    expect(await repository.findOne({ id: 'i1' })).toEqual({ id: 'own' } as never);
    expect(await repository.get({ id: 'i1' })).toEqual({ id: 'own' } as never);
    expect(calls).toEqual([
      [{ id: 'i1' }, { limit: 1 }],
      [{ id: 'i1' }, { limit: 1 }],
    ]);
    expect(statements()).toEqual([]);
  });
});

describe('the rows of the other Repository statements', () => {
  /** Settles the next statement the members receive with `rows`, once it is sent; its text. */
  async function answer(rows: Record<string, unknown>[]): Promise<string> {
    for (let turn = 0; turn < 10; turn++) {
      // A fragment the client builds on the member is never executed: the statement is.
      const pending = statements().find((query) => query.executed && !query.answered);
      if (pending) {
        pending.answered = true;
        pending.settle(result(rows));
        return pending.text;
      }
      await Bun.sleep(0);
    }
    throw new Error('no statement was sent');
  }

  it('reads the driver rows of a save, a delete, a saveMany and a composed find once, into the entities of the client path', async () => {
    await primed();
    const items = new Repository(Items);
    const row = itemRow('i1');
    const expected = entityHelper(Items).toEntity((clientRows(result([{ ...row }])) as never[])[0] as never);
    expect(expected).toEqual({ id: 'i1', ...ITEM } as never);

    const saved = items.save({ id: 'i1', ownerId: 'o1', isDone: false });
    expect(await answer([{ ...row }])).toContain('INSERT INTO "now_items"');
    expect<unknown>(await saved).toEqual(expected);

    const many = items.saveMany([{ id: 'i1', ownerId: 'o1' }]);
    await answer([{ ...row }, { ...itemRow('i2') }]);
    expect<unknown>(await many).toEqual([expected, { id: 'i2', ...ITEM }]);

    const composed = items.find({ ownerId: { in: ['o1'] } } as never);
    await answer([{ ...row }]);
    expect<unknown>(await composed).toEqual([expected]);

    const deleted = items.delete({ id: 'i1' });
    expect(await answer([{ ...row }])).toContain('DELETE FROM');
    expect<unknown>(await deleted).toEqual({ success: true, item: expected });
  });

  it('runs a column transform of a save once, on the first row it returns', async () => {
    await primed();
    const calls: unknown[] = [];
    const Transformed = Table(
      'now_transformed',
      {
        id: Key(String),
        label: Column(String, {
          fromDatabase: (value) => {
            calls.push(value);
            return `<${String(value)}>`;
          },
        }),
      },
      { db: 'read-now' },
    );
    const saved = new Repository(Transformed).save({ id: 't1', label: 'a' });
    await answer([
      { id: 't1', label: 'a' },
      { id: 't2', label: 'b' },
    ]);
    expect<unknown>(await saved).toEqual({ id: 't1', label: '<a>' });
    expect(calls).toEqual(['a']);
  });
});

describe('asDriverRows', () => {
  it('has a query of the clients settle with the driver rows, marked as such, and leaves any other query alone', async () => {
    await primed();
    const client = await database('read-now');
    const query = client`SELECT 1 AS one`;
    asDriverRows(query);
    const settled = Promise.resolve(query);
    const driverResult = result([{ created_at: CREATED, scores: new Int32Array([1]) }]);
    await Bun.sleep(0);
    statements().at(-1)?.settle(driverResult);
    const answered = await settled;
    expect(answered).toBe(driverResult as never);
    expect(isDriverResult(answered)).toBe(true);

    // Any other query settles with the client's rows, as always.
    const plain = client`SELECT 2 AS two`;
    const other = Promise.resolve(plain);
    await Bun.sleep(0);
    statements()
      .at(-1)
      ?.settle(result([{ created_at: CREATED }]));
    const rows = await other;
    expect(isDriverResult(rows)).toBe(false);
    expect([...(rows as unknown[])]).toEqual([{ createdAt: CREATED }]);
    asDriverRows(Promise.resolve([]));
    expect(isDriverResult([])).toBe(false);
    expect(isDriverResult(undefined)).toBe(false);
  });
});

describe('poolClientNow', () => {
  it('answers the open client of a datasource outside a transaction, and nothing otherwise', async () => {
    expect(poolClientNow('read-now', undefined)).toBeUndefined();
    const client = await database('read-now');
    expect(poolClientNow('read-now', undefined)).toBe(client);
    await runInContext({}, () => {
      expect(poolClientNow('read-now', tryContext())).toBe(client);
      withTransaction();
      expect(poolClientNow('read-now', tryContext())).toBeUndefined();
    });
    const source = Promise.resolve(client as SqlClient);
    __setTransactionConnectionFactory(() => source);
    expect(poolClientNow('read-now', undefined)).toBeUndefined();
  });

  it('answers nothing for a datasource whose configuration does not resolve', () => {
    process.env.CONFIG_DATA = JSON.stringify({ database: { broken: { host: '127.0.0.1', port: 'not-a-port' } } });
    resetConfigLoader();
    expect(poolClientNow('broken', undefined)).toBeUndefined();
  });
});

describe('leaseMemberNow', () => {
  it('grants what leaseMember grants at once, and nothing, with nothing queued, where it would wait', async () => {
    const own = createDriverPool({ max: 1 }, fakeMember);
    const first = leaseMemberNow(own, 'app');
    expect(first).toBeDefined();
    expect(leaseMemberNow(own, 'app')).toBeUndefined();
    const waiting = leaseMember(own, 'app');
    expect(waiting).toBeInstanceOf(Promise);

    first?.release();
    const second = await waiting;
    // A member shared under a path is shared at once, unless an operation waits.
    second?.release();
    (second as LeasedMember).session.searchPath = 'app';
    const shared = leaseMemberNow(own, 'app');
    const joined = leaseMemberNow(own, 'app');
    expect(joined?.sql).toBe(shared?.sql as SQL);
    joined?.release();
    shared?.release();

    await own.end();
    expect(leaseMemberNow(own, 'app')).toBeUndefined();
    expect(leaseMemberNow((() => undefined) as unknown as SQL, 'app')).toBeUndefined();
  });
});

describe('memberSharerNow', () => {
  it('shares at once what leaseMemberNow shares, with no lease object, and nothing where it would wait', async () => {
    const own = createDriverPool({ max: 1 }, fakeMember);
    const sharer = memberSharerNow(own);
    expect(sharer).toBeDefined();
    // A new member's path is unknown: it would be granted alone, so it is given back at once.
    expect(sharer?.share('app')).toBeUndefined();
    expect(memberIsFreeOf(own)).toBe(true);

    const alone = leaseMemberNow(own) as LeasedMember;
    alone.session.searchPath = 'app';
    // Held alone: nothing is shared with it, and nothing is queued.
    expect(sharer?.share('app')).toBeUndefined();
    alone.release();

    const shared = sharer?.share('app');
    const joined = sharer?.share('app');
    expect(shared?.sql).toBe(alone.sql);
    expect(joined?.sql).toBe(alone.sql);
    // Shared: a lease alone waits until both are given back.
    expect(leaseMemberNow(own)).toBeUndefined();
    sharer?.release(shared as NonNullable<typeof shared>);
    expect(leaseMemberNow(own)).toBeUndefined();
    sharer?.release(joined as NonNullable<typeof joined>);
    expect(memberIsFreeOf(own)).toBe(true);

    // An operation waiting: a new one waits behind it rather than share.
    const held = leaseMemberNow(own) as LeasedMember;
    const waiting = leaseMember(own, 'app');
    expect(sharer?.share('app')).toBeUndefined();
    held.release();
    ((await waiting) as LeasedMember).release();

    await own.end();
    expect(sharer?.share('app')).toBeUndefined();
    expect(memberSharerNow((() => undefined) as unknown as SQL)).toBeUndefined();
  });

  it('takes the most recently released idle member that holds the path, and keeps the order of the others', async () => {
    const own = createDriverPool({ max: 3 }, fakeMember);
    const sharer = memberSharerNow(own);
    const members = [leaseMemberNow(own), leaseMemberNow(own), leaseMemberNow(own)] as LeasedMember[];
    (members[0] as LeasedMember).session.searchPath = 'app';
    (members[1] as LeasedMember).session.searchPath = 'other';
    (members[2] as LeasedMember).session.searchPath = 'app';
    // Released in order: the idle list is 0, 1, 2, the most recent last.
    for (const member of members) member.release();

    const first = sharer?.share('app');
    expect(first?.sql).toBe((members[2] as LeasedMember).sql);
    // An idle member that holds the path comes before joining a shared one.
    const second = sharer?.share('app');
    expect(second?.sql).toBe((members[0] as LeasedMember).sql);
    // The idle member left holds another path: it would be leased alone, so it is given back.
    expect(sharer?.share('app')).toBeUndefined();
    sharer?.release(first as NonNullable<typeof first>);
    sharer?.release(second as NonNullable<typeof second>);

    // The idle list is now 1, 2, 0; one taken from its start leaves the others in order.
    const taken = leaseMemberNow(own, 'other') as LeasedMember;
    expect(taken.sql).toBe((members[1] as LeasedMember).sql);
    const last = leaseMemberNow(own) as LeasedMember;
    const before = leaseMemberNow(own) as LeasedMember;
    expect(last.sql).toBe((members[0] as LeasedMember).sql);
    expect(before.sql).toBe((members[2] as LeasedMember).sql);
    taken.release();
    last.release();
    before.release();
    await own.end();
  });
});

describe('a statement sent at once that the client does not send itself', () => {
  const unsent = () => {
    throw new Error('settled a statement that was not sent');
  };
  const settle = { hold: unsent, onResult: unsent, onError: unsent };
  const strings = Object.assign(['SELECT 1'], { raw: ['SELECT 1'] }) as unknown as TemplateStringsArray;

  it('returns undefined and sends nothing on a closed client, so the caller takes the client path', async () => {
    const own = createDriverPool({ max: 1 }, fakeMember);
    const client = createDatasourceClient(own, { datasource: 'ds', searchPath: undefined, onEnd: async () => {} });
    const runNow = runNowOf(client);
    expect(runNow).toBeDefined();
    expect(runNow?.(strings, [], settle)).toBeUndefined();
    expect(memberIsFreeOf(own)).toBe(true);

    await client.end();
    sent = [];
    expect(runNow?.(strings, [], settle)).toBeUndefined();
    expect(sent).toEqual([]);
    expect(memberIsFreeOf(own)).toBe(true);
    await own.end();
  });

  it('returns undefined on a client whose physical pool is not a driver pool, which has no member to lease', () => {
    const foreign = Object.assign(fakeMember(), { reserve: async () => fakeMember() });
    const client = createDatasourceClient(foreign, { datasource: 'ds', searchPath: undefined, onEnd: async () => {} });
    const runNow = runNowOf(client);
    expect(runNow).toBeDefined();
    expect(runNow?.(strings, [], settle)).toBeUndefined();
    expect(sent).toEqual([]);
  });
});

describe('the entities of a driver result', () => {
  const Mixed = Table('now_mixed', {
    id: Key(Int),
    ownerId: Column(String),
    createdAt: Column(DateIso, { columnName: 'created_at' }),
    amount: Column(Number, { columnType: 'NUMERIC' }),
    scores: Column(Optional(String), { columnType: 'INT4[]' }),
    raw: Column(Optional(String), { columnType: 'BYTEA' }),
    tags: Column(Optional(String), { columnName: 'tagList', fromDatabase: (value) => `tags:${String(value)}` }),
  });

  /** What the client path makes of a driver result: its rows, then each entity; or what it throws. */
  function viaClient(source: unknown): unknown {
    try {
      const rows = clientRows(source) as Record<string, never>[];
      const entities = new Array(rows.length);
      for (let i = 0; i < rows.length; i++) entities[i] = entityHelper(Mixed).toEntity(rows[i] as never);
      return { entities };
    } catch (error) {
      return { thrown: (error as Error).constructor };
    }
  }

  /** What driverEntities makes of a driver result, or what it throws. */
  function direct(source: unknown): unknown {
    try {
      return { entities: entityHelper(Mixed).driverEntities(source) };
    } catch (error) {
      return { thrown: (error as Error).constructor };
    }
  }

  const cases: [string, () => unknown][] = [
    [
      'snake_case columns, typed arrays, NUMERIC text, bytes, a transform',
      () =>
        result([
          {
            id: 1,
            owner_id: 'o1',
            created_at: CREATED,
            amount: '12.50',
            scores: new Int32Array([1, 2]),
            raw: new Uint8Array([7]),
            tag_list: 'a,b',
          },
          {
            id: 2,
            owner_id: null,
            created_at: null,
            amount: null,
            scores: [new Float64Array([0.5])],
            raw: null,
            tag_list: null,
          },
        ]),
    ],
    ['camelCase columns, kept as the driver named them', () => result([{ id: 3, ownerId: 'o3', createdAt: CREATED }])],
    [
      'two columns of one camelCase name: the last one wins',
      () => result([{ id: 4, owner_id: 'first', ownerId: 'second', created_at: CREATED }]),
    ],
    ['a column read under its property when none has its column name', () => result([{ id: 5, tags: 'x' }])],
    ['a later row that lacks a column', () => result([itemRowOf(6), { id: 7, owner_id: 'o7' }])],
    ['a first row that is not a row', () => result([null, { id: 8 }])],
    ['a later row that is not a row', () => result([itemRowOf(9), [1, 2]])],
    ['no row', () => result([])],
    [
      'the properties as columns, in the schema order: each row read in place',
      () =>
        result([
          {
            id: 10,
            ownerId: 'o10',
            createdAt: CREATED,
            amount: '3.25',
            scores: new Int32Array([4]),
            raw: new Uint8Array([1]),
            tags: 'c',
          },
          { id: 11, ownerId: null, createdAt: null, amount: null, scores: null, raw: null, tags: null },
        ]),
    ],
    [
      'the properties as columns, one without a value',
      () =>
        result([{ id: 12, ownerId: undefined, createdAt: CREATED, amount: '1', scores: null, raw: null, tags: 'd' }]),
    ],
    [
      'the properties as columns, in another order',
      () => result([{ ownerId: 'o13', id: 13, createdAt: CREATED, amount: '1', scores: null, raw: null, tags: null }]),
    ],
  ];

  /** A row whose columns are Mixed's properties, in its order: the rows of a compiled find. */
  function propertyRowOf(id: number): Record<string, unknown> {
    return { id, ownerId: `o${id}`, createdAt: CREATED, amount: '2.5', scores: null, raw: null, tags: 't' };
  }

  it('are the driver rows themselves when the columns are the properties in order, with no copy', () => {
    const helper = entityHelper(Mixed);
    const rows = result([propertyRowOf(20), propertyRowOf(21)]) as Record<string, unknown>[];
    const first = rows[0];
    const entities = helper.driverEntities(rows) as unknown[];
    expect(entities[0]).toBe(first);
    expect(entities[1]).toBe(rows[1]);
    expect(first).toEqual({
      id: 20,
      ownerId: 'o20',
      createdAt: CREATED.toISOString(),
      amount: 2.5,
      scores: null,
      raw: null,
      tags: 'tags:t',
    });
    // A row with another prototype, or snake_case columns, is copied.
    const bare = Object.assign(Object.create(null), propertyRowOf(22));
    const [copied] = helper.driverEntities(result([bare])) as unknown[];
    expect(copied).not.toBe(bare);
    expect(copied).toEqual({ ...propertyRowOf(22), createdAt: CREATED.toISOString(), amount: 2.5, tags: 'tags:t' });
    const snake = itemRowOf(23);
    expect((helper.driverEntities(result([snake])) as unknown[])[0]).not.toBe(snake);
  });

  it('call a column transform once per row they read in place, and leave a row without a value untouched', () => {
    let calls = 0;
    const Counted = Table('now_in_place', {
      id: Key(Int),
      label: Column(Optional(String), { fromDatabase: (value) => (calls++, `<${String(value)}>`) }),
    });
    const helper = entityHelper(Counted);
    const row = { id: 1, label: 'a' };
    expect(helper.driverEntities(result([row]))).toEqual([{ id: 1, label: '<a>' }] as never);
    expect(calls).toBe(1);
    const missing = { id: 2, label: undefined };
    const [read] = helper.driverEntities(result([missing])) as Record<string, unknown>[];
    expect(read).not.toBe(missing);
    expect(read).toStrictEqual({ id: 2 });
    expect(Object.hasOwn(read as object, 'label')).toBe(false);
    expect(Object.keys(missing)).toEqual(['id', 'label']);
    expect(calls).toBe(1);
  });

  function itemRowOf(id: number): Record<string, unknown> {
    return { id, owner_id: `o${id}`, created_at: CREATED, amount: '1', scores: null, raw: null, tag_list: null };
  }

  for (const [name, make] of cases) {
    it(`are what the client path makes: ${name}`, () => {
      expect(direct(make())).toEqual(viaClient(make()));
    });
  }

  it('read a new column list once it changes, under a bound of one list per table', () => {
    const wide = () => result([{ id: 1, owner_id: 'o1', created_at: CREATED, extra: true }]);
    expect(direct(wide())).toEqual(viaClient(wide()));
    const narrow = () => result([{ id: 2, owner_id: 'o2' }]);
    expect(direct(narrow())).toEqual(viaClient(narrow()));
    expect(direct(wide())).toEqual(viaClient(wide()));
  });

  it('read a column list of the same length once its names or their order change', () => {
    const rows = (columns: string[]) =>
      result([Object.fromEntries(columns.map((column, i) => [column, column === 'id' ? i : `v${i}`]))]);
    for (const columns of [
      ['id', 'owner_id'],
      ['id', 'ownerId'],
      ['owner_id', 'id'],
      ['id', 'owner_id'],
      ['ownerId', 'id'],
      ['id', 'created_at'],
    ]) {
      expect(direct(rows(columns))).toEqual(viaClient(rows(columns)));
    }
    // The properties follow the columns of the row read, not those of the one read before it.
    const helper = entityHelper(Mixed);
    expect(helper.driverEntities(result([{ id: 1, owner_id: 'a' }]))).toEqual([{ id: 1, ownerId: 'a' }] as never);
    expect(helper.driverEntities(result([{ id: 2, ownerId: 'b' }]))).toEqual([{ id: 2, ownerId: 'b' }] as never);
    expect(helper.driverEntities(result([{ owner_id: 'c', id: 3 }]))).toEqual([{ id: 3, ownerId: 'c' }] as never);
  });

  it('call a column transform once per row it reads, a row read the client way too', () => {
    const calls: unknown[] = [];
    const Counted = Table('now_counted', {
      label: Column(String, {
        fromDatabase: (value) => {
          calls.push(value);
          return `got ${String(value)}`;
        },
      }),
      id: Key(Int),
    });
    const entities = entityHelper(Counted).driverEntities(
      result([{ label: 'a', id: 1 }, { label: 'b' }, { label: 'c', id: 3 }]),
    );
    expect(entities).toEqual([{ label: 'got a', id: 1 }, { label: 'got b' }, { label: 'got c', id: 3 }] as never);
    expect(calls).toEqual(['a', 'b', 'c']);
  });

  it('refuse what the client path refuses: a result that is not a list', () => {
    expect(direct(null)).toEqual(viaClient(null));
    expect(viaClient(null)).toEqual({ thrown: TypeError });
  });

  /** What driverEntity makes of a driver result, or what it throws. */
  function directOne(source: unknown): unknown {
    try {
      return { entity: driverEntity(entityHelper(Mixed), source) };
    } catch (error) {
      return { thrown: (error as Error).constructor };
    }
  }

  /** The first entity the client path makes of a driver result, or what it throws. */
  function viaClientOne(source: unknown): unknown {
    const read = viaClient(source) as { entities?: unknown[]; thrown?: unknown };
    return read.entities === undefined ? read : { entity: read.entities[0] };
  }

  for (const [name, make] of cases) {
    it(`have a first entity that driverEntity reads alone, as the client path reads it: ${name}`, () => {
      expect(directOne(make())).toEqual(viaClientOne(make()));
    });
  }

  it('have a first entity that driverEntity refuses as the client path refuses a result that is not a list', () => {
    expect(directOne(null)).toEqual(viaClientOne(null));
    expect(directOne(null)).toEqual({ thrown: TypeError });
  });

  it('have a first entity whose column transform runs once, and none for the rows after it', () => {
    const calls: unknown[] = [];
    const Counted = Table('now_counted_one', {
      label: Column(String, {
        fromDatabase: (value) => {
          calls.push(value);
          return `got ${String(value)}`;
        },
      }),
      id: Key(Int),
    });
    const entity = driverEntity(entityHelper(Counted), result([{ label: 'a', id: 1 }, { label: 'b' }]));
    expect(entity).toEqual({ label: 'got a', id: 1 } as never);
    expect(calls).toEqual(['a']);
    // A first row that lacks a column is read the client's way, its transform once.
    calls.length = 0;
    expect(driverEntity(entityHelper(Counted), result([{ label: 'c' }]))).toEqual({ label: 'got c' } as never);
    expect(calls).toEqual(['c']);
  });
});

describe('a compiled save on the pool client', () => {
  /** The template the save of an entity of Items with these properties, in order, sends. */
  /** The properties of a saved item, its label left out: the null the driver returns reads as null. */
  const SAVED = { ownerId: 'o1', isDone: false, label: undefined, createdAt: CREATED.toISOString() };
  const SAVE_TEXT =
    'INSERT INTO "now_items" ("id", "owner_id", "is_done", "label", "created_at") VALUES ($1 , $2 , $3 , $4 , $5 ) ON CONFLICT ("id") DO UPDATE SET "owner_id" = EXCLUDED."owner_id", "is_done" = EXCLUDED."is_done", "label" = EXCLUDED."label", "created_at" = EXCLUDED."created_at" RETURNING *';

  it('sends its compiled template in the turn it is called, straight to the member, and reads the returned row', async () => {
    await primed();
    const saved = new Repository(Items).save({ id: 'i1', ...SAVED });

    const [query] = statements();
    expect(query?.strings).toBeUndefined();
    expect(query?.text).toBe(SAVE_TEXT);
    expect(query?.params).toEqual(['i1', 'o1', false, null, CREATED.toISOString()]);
    expect(query?.executed).toBe(true);

    query?.settle(result([itemRow('i1')]));
    expect<unknown>(await saved).toEqual({ id: 'i1', ...ITEM });
    expect(memberIsFree()).toBe(true);
  });

  it('rejects with the RepositoryError of the client path when the driver fails, records it, and gives the member back', async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);
    const saved = new Repository(Items).save({ id: 'i1', ...SAVED });
    statements()[0]?.fail(Object.assign(new Error('duplicate key'), { errno: '23505' }));

    const error = (await saved.catch((reason: unknown) => reason)) as RepositoryError;
    expect(error).toBeInstanceOf(RepositoryError);
    expect(error.message).toBe('Failed to save entity');
    expect(error.code).toBe(RepositoryErrorCode.UniqueViolation);
    expect(memberIsFree()).toBe(true);
    const bucket = drainMetrics(collector);
    expect(bucket.counters['sql.save.now_items.error']).toBe(1);
  });

  it('rejects a statement that returned no row as the client path does', async () => {
    await primed();
    const saved = new Repository(Items).save({ id: 'i1', ...SAVED });
    statements()[0]?.settle(result([]));

    const error = (await saved.catch((reason: unknown) => reason)) as RepositoryError;
    expect(error).toBeInstanceOf(RepositoryError);
    expect(error.message).toBe('Failed to save entity');
    expect((error.cause as RepositoryError).code).toBe(RepositoryErrorCode.SaveFailed);
    expect(memberIsFree()).toBe(true);
  });

  it('records the metrics of a save', async () => {
    await primed();
    const collector = new TelemetryCollector();
    setCollector(collector);
    const saved = new Repository(Items).save({ id: 'i1', ...SAVED });
    statements()[0]?.settle(result([itemRow('i1')]));
    await saved;
    const bucket = drainMetrics(collector);
    expect(bucket.counters['sql.save.now_items']).toBe(1);
    expect(bucket.histograms['sql.save.now_items.duration']?.count).toBe(1);
  });

  it('refuses an entity that fails validation, or holds no key, before anything is sent', async () => {
    await primed();
    const repository = new Repository(Items);
    const invalid = await repository.save({ id: 'i1', isDone: 'no' } as never).catch((reason: unknown) => reason);
    expect((invalid as RepositoryError).code).toBe(RepositoryErrorCode.ValidationError);
    const keyless = await repository.save({ ownerId: 'o1' }).catch((reason: unknown) => reason);
    expect((keyless as RepositoryError).code).toBe(RepositoryErrorCode.MissingPrimaryKey);
    const empty = await repository.save({}).catch((reason: unknown) => reason);
    expect((empty as RepositoryError).code).toBe(RepositoryErrorCode.EmptyEntity);
    const unknown = await repository.save({ id: 'i1', nope: 1 } as never).catch((reason: unknown) => reason);
    expect(unknown).toBeInstanceOf(Error);
    expect(statements()).toEqual([]);
  });

  it('sends nothing once the request was aborted', async () => {
    await primed();
    const controller = new AbortController();
    controller.abort();
    const saved = runInContext({ signal: controller.signal }, () =>
      new Repository(Items).save({ id: 'i1', ...SAVED }),
    ) as Promise<unknown>;
    expect(await saved.catch((reason: unknown) => reason)).toBeInstanceOf(QueryAbortError);
    expect(statements()).toEqual([]);
  });

  it('unwinds at the abort, as the client path does, and cancels the statement', async () => {
    await primed();
    const controller = new AbortController();
    const saved = runInContext({ signal: controller.signal }, () =>
      new Repository(Items).save({ id: 'i1', ...SAVED }),
    ) as Promise<unknown>;
    const [query] = statements();
    controller.abort();
    const error = (await saved.catch((reason: unknown) => reason)) as RepositoryError;
    expect(error).toBeInstanceOf(RepositoryError);
    expect(error.cause).toBeInstanceOf(QueryAbortError);
    expect(query?.cancels).toBe(1);
  });

  it('runs on the connection of a subclass that overrides conn()', async () => {
    await primed();
    const answered: unknown[] = [];
    const own = Object.assign(
      (strings: TemplateStringsArray, ...params: unknown[]) => {
        answered.push(params);
        return Promise.resolve(result([{ id: 'i9', ownerId: 'o9' }]));
      },
      { unsafe: () => Promise.resolve(result([])) },
    ) as unknown as SqlClient;
    class Routed extends Repository<typeof Items> {
      override conn(): Promise<SqlClient> {
        return Promise.resolve(own);
      }
    }
    expect<unknown>(await new Routed(Items).save({ id: 'i9', ownerId: 'o9' })).toEqual({ id: 'i9', ownerId: 'o9' });
    expect(answered).toEqual([['i9', 'o9']]);
    expect(statements()).toEqual([]);
  });
});
