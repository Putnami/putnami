import { afterAll, beforeAll, describe, expect, it, spyOn } from 'bun:test';
import { resetConfigLoader, runInContext } from '@putnami/runtime';
import { QueryAbortError } from '../src/abort';
import { closeDatabase, database } from '../src/factory';
import { Column, DateIso, EntityHelper, entityHelper, Int, Key, Optional, Repository, Table } from '../src/index';
import { setDatabaseBindingOverride } from '../src/postgres/binding';
import { createDatasourceClient } from '../src/postgres/datasource-client';
import { createDriverPool } from '../src/postgres/driver-pool';
import type { SqlClient } from '../src/sql-client';
import { withTransaction } from '../src/transaction';
import { ensurePostgresContainer, isDockerAvailable, POSTGRES_SETUP_TIMEOUT_MS } from './utils/postgres-helper';

/**
 * The Repository reads the driver's rows of its own statements into entities
 * once. Against a real PostgreSQL through `Bun.SQL`, its entities are the ones
 * the client path makes: the client's camelCase rows of the same statement
 * read by `toEntity`. The differential covers a compiled find on the pool
 * client and in transactional mode, a composed find, a save, a saveMany and a
 * delete, over snake_case columns, a custom column name, reserved words, a
 * composite key, a schema column the table lacks, a table column the schema
 * lacks, typed arrays, NUMERIC, JSON, bytes, a column transform, a missing row
 * and the server's error. A find in flight is cancelled at the protocol level
 * at the abort. It carries no specTest: it skips without a database, and a
 * skipped attestation would block the enforce gate.
 */
const dockerAvailable = await isDockerAvailable();
const CONNECTION = { hostname: '127.0.0.1', port: 6432, database: 'test', username: 'test', password: 'test' };
/** A datasource of its own, whose members keep their session for the whole test. */
const DATASOURCE = 'read-now-live';
const suffix = `${Date.now()}_${process.pid}`;
const table = `read_now_things_${suffix}`;

const Things = Table(
  table,
  {
    id: Key(String),
    ownerId: Column(String),
    createdAt: Column(DateIso, { columnName: 'created_at' }),
    amount: Column(Number, { columnType: 'NUMERIC' }),
    scores: Column(Optional(String), { columnType: 'INT4[]' }),
    ratios: Column(Optional(String), { columnType: 'FLOAT8[]' }),
    payload: Column(Optional(String), { columnType: 'JSONB' }),
    bytes: Column(Optional(String), { columnType: 'BYTEA' }),
    label: Column(Optional(String), { fromDatabase: (value) => (value === null ? null : `<${String(value)}>`) }),
  },
  { db: DATASOURCE },
);
const Ghost = Table(`read_now_ghost_${suffix}`, { id: Key(String) }, { db: DATASOURCE });
const ordersTable = `read_now_orders_${suffix}`;
/** A composite key, reserved words, a custom column name, a column the table lacks; the table has one the schema lacks. */
const Orders = Table(
  ordersTable,
  {
    tenantId: Key(String),
    id: Key(Int),
    order: Column(Int),
    user: Column(Optional(String)),
    label: Column(Optional(String), { columnName: 'display_name' }),
    absent: Column(Optional(String)),
  },
  { db: DATASOURCE },
);
/** The things' table, with a column it lacks. */
const Lacking = Table(
  table,
  { id: Key(String), ownerId: Column(String), absent: Column(Optional(String)) },
  { db: DATASOURCE },
);
/** The same table, with the columns it has: a reserved word, a custom column name; the table has one the schema lacks. */
const OrdersKnown = Table(
  ordersTable,
  {
    tenantId: Key(String),
    id: Key(Int),
    order: Column(Int),
    user: Column(Optional(String)),
    label: Column(Optional(String), { columnName: 'display_name' }),
  },
  { db: DATASOURCE },
);

let admin: SqlClient;
let previousOverride: string | undefined;
let previousConfig: string | undefined;

/** What a find settles to: its value, or the SQLSTATE of its error. */
async function outcome(find: () => Promise<unknown>, transactional: boolean): Promise<unknown> {
  try {
    return {
      value: await runInContext({}, () => {
        if (transactional) withTransaction();
        return find();
      }),
    };
  } catch (error) {
    return { code: (error as { code?: unknown }).code };
  }
}

async function waitFor(check: () => Promise<boolean>): Promise<void> {
  for (let attempt = 0; attempt < 100; attempt++) {
    if (await check()) return;
    await Bun.sleep(50);
  }
  throw new Error('timed out');
}

/** Backends running a find on the table, waiting on a lock. */
async function waitingFinds(): Promise<number> {
  const [row] = await admin`
    SELECT count(*)::int AS n FROM pg_stat_activity
    WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE ${`SELECT % FROM "${table}" %`}
  `;
  return row?.['n'] as number;
}

describe.skipIf(!dockerAvailable)('a compiled find on the pool client against PostgreSQL (live)', () => {
  beforeAll(async () => {
    await ensurePostgresContainer('sql-test');
    previousOverride = setDatabaseBindingOverride(undefined);
    previousConfig = process.env.CONFIG_DATA;
    process.env.CONFIG_DATA = JSON.stringify({
      database: {
        // Its own physical pool: the application_name sets it apart from the other datasources of the database.
        [DATASOURCE]: { url: 'postgres://test:test@127.0.0.1:6432/test?application_name=read_now_live', poolSize: 2 },
      },
    });
    resetConfigLoader();
    admin = createDatasourceClient(createDriverPool({ ...CONNECTION, max: 2 }), {
      datasource: 'read-now-admin',
      searchPath: undefined,
      onEnd: async () => {},
    });
    await admin.unsafe(
      `CREATE TABLE "${table}" (id TEXT PRIMARY KEY, owner_id TEXT, created_at TIMESTAMPTZ, amount NUMERIC, scores INT4[], ratios FLOAT8[], payload JSONB, bytes BYTEA, label TEXT)`,
    );
    await admin.unsafe(
      `INSERT INTO "${table}" VALUES
        ('t1', 'o1', timestamptz '2026-01-01T01:00:00Z', 12.50, ARRAY[1, 2], ARRAY[0.5], '{"a": [1]}', '\\x07', 'one'),
        ('t2', 'o1', timestamptz '2026-01-01T02:00:00Z', 3, '{}', NULL, 'null', NULL, NULL),
        ('t3', 'o2', NULL, NULL, NULL, ARRAY[1.5, 2.5], '[1, "b"]', '\\x', 'three')`,
    );
    await admin.unsafe(
      `CREATE TABLE "${ordersTable}" (tenant_id TEXT, id INT, "order" INT, "user" TEXT, display_name TEXT, extra_column TEXT, PRIMARY KEY (tenant_id, id))`,
    );
    await admin.unsafe(
      `INSERT INTO "${ordersTable}" VALUES ('a', 1, 3, 'u1', 'first', 'x'), ('a', 2, 1, NULL, NULL, 'y'), ('b', 1, 2, 'u2', 'other', NULL)`,
    );
    // The datasource is open, and its members hold its path: a find then runs on the pool client.
    await database(DATASOURCE);
    await new Repository(Things).get({ id: 't1' });
  }, POSTGRES_SETUP_TIMEOUT_MS);

  afterAll(async () => {
    await admin?.unsafe(`DROP TABLE IF EXISTS "${table}"`);
    await admin?.unsafe(`DROP TABLE IF EXISTS "${ordersTable}"`);
    await admin?.end();
    await closeDatabase(DATASOURCE);
    setDatabaseBindingOverride(previousOverride);
    if (previousConfig === undefined) delete process.env.CONFIG_DATA;
    else process.env.CONFIG_DATA = previousConfig;
    resetConfigLoader();
  });

  /** What the client path makes of `query`: the client's camelCase rows, each read by toEntity. */
  async function viaClient(
    definition: typeof Things | typeof Orders,
    query: string,
    params: unknown[],
  ): Promise<unknown> {
    const rows = await admin.unsafe(query, params);
    return { value: rows.map((row) => entityHelper(definition as typeof Things).toEntity(row as never)) };
  }

  /** The entities of a find, or its SQLSTATE, as {@link viaClient} answers them. */
  async function listed(find: () => Promise<unknown>, transactional: boolean): Promise<unknown> {
    const answered = (await outcome(find, transactional)) as { value?: unknown; code?: unknown };
    if (!('value' in answered)) return answered;
    const value = answered.value;
    return { value: value === undefined ? [] : Array.isArray(value) ? value : [value] };
  }

  it('finds the entities the client path reads, on the pool client and in transactional mode', async () => {
    const things = new Repository(Things);
    const orders = new Repository(Orders);
    const T = `"${table}"`;
    const O = `"${ordersTable}"`;
    const cases: [() => Promise<unknown>, typeof Things | typeof Orders, string, unknown[], unknown?][] = [
      [() => things.get({ id: 't1' }), Things, `SELECT * FROM ${T} WHERE id = $1`, ['t1']],
      [() => things.get({ id: 'missing' }), Things, `SELECT * FROM ${T} WHERE id = $1`, ['missing']],
      [
        () => things.find({ ownerId: 'o1' }, { orderBy: 'id' }),
        Things,
        `SELECT * FROM ${T} WHERE owner_id = $1 ORDER BY id`,
        ['o1'],
      ],
      [
        () => things.find({}, { orderBy: 'createdAt desc, id', limit: 2, offset: 1 }),
        Things,
        `SELECT * FROM ${T} ORDER BY created_at DESC, id LIMIT 2 OFFSET 1`,
        [],
      ],
      [
        () => orders.get({ tenantId: 'a', id: 1 }),
        Orders,
        `SELECT * FROM ${O} WHERE tenant_id = $1 AND id = $2`,
        ['a', 1],
      ],
      [
        () => orders.find({ tenantId: 'a' }, { orderBy: 'order desc' }),
        Orders,
        `SELECT * FROM ${O} WHERE tenant_id = $1 ORDER BY "order" DESC`,
        ['a'],
      ],
      [() => orders.find({ user: 'u2' }), Orders, `SELECT * FROM ${O} WHERE "user" = $1`, ['u2']],
      // A composed find: an operator.
      [
        () => orders.find({ order: { gte: 2 } } as never, { orderBy: 'tenantId, id' }),
        Orders,
        `SELECT * FROM ${O} WHERE "order" >= $1 ORDER BY tenant_id, id`,
        [2],
      ],
    ];
    const connection = spyOn(Repository.prototype as never, 'findOnConnection' as never);
    try {
      for (const [find, definition, query, params, failure] of cases) {
        const expected = failure ?? (await viaClient(definition, query, params));
        expect(await listed(find, false)).toEqual(expected);
        expect(await listed(find, true)).toEqual(expected);
      }
      // Each find in transactional mode, and the composed one, took the connection path; the others did not.
      expect(connection).toHaveBeenCalledTimes(cases.length + 1);
    } finally {
      connection.mockRestore();
    }

    expect(await things.get({ id: 't1' })).toEqual({
      id: 't1',
      ownerId: 'o1',
      createdAt: '2026-01-01T01:00:00.000Z',
      amount: 12.5,
      scores: [1, 2],
      ratios: [0.5],
      payload: { a: [1] },
      bytes: new Uint8Array([7]),
      label: '<one>',
    } as never);
    // Orders stores `label` in a column the client does not read under it: its finds select every column, as before.
    expect(await orders.get({ tenantId: 'a', id: 2 })).toMatchObject({
      tenantId: 'a',
      id: 2,
      order: 1,
      user: null,
    } as never);
    // A schema whose columns all read back under their properties is selected by name: a column its table lacks fails the find.
    const lacking = new Repository(Lacking);
    expect(await outcome(() => lacking.get({ id: 't1' }), false)).toEqual({ code: '42703' });
    expect(await outcome(() => lacking.get({ id: 't1' }), true)).toEqual({ code: '42703' });
    // A find with an operator selects every column, and leaves the missing field out, as before.
    expect(await lacking.find({ id: { in: ['t1'] } } as never)).toEqual([{ id: 't1', ownerId: 'o1' }] as never);
    // The columns the table has, read as the client path reads them; the one the schema lacks is not read.
    const known = new Repository(OrdersKnown);
    const O2 = `SELECT * FROM ${O} WHERE tenant_id = $1 ORDER BY id`;
    expect<unknown>({ value: await known.find({ tenantId: 'a' }, { orderBy: 'id' }) }).toEqual(
      await viaClient(OrdersKnown as never, O2, ['a']),
    );
    // A Bun row whose columns are the properties is the entity itself.
    const read = spyOn(EntityHelper.prototype as never, 'readDriverRow' as never);
    try {
      const thing = await things.get({ id: 't1' });
      expect(read).toHaveBeenCalledTimes(1);
      expect(read.mock.results[0]?.value).toBe(read.mock.calls[0]?.[0]);
      expect(Object.getPrototypeOf(thing)).toBe(Object.prototype);
    } finally {
      read.mockRestore();
    }
    const ghosts = new Repository(Ghost);
    expect(await outcome(() => ghosts.get({ id: 'g1' }), false)).toEqual({ code: '42P01' });
    expect(await outcome(() => ghosts.get({ id: 'g1' }), true)).toEqual({ code: '42P01' });
  });

  it('saves and deletes the entities the client path reads', async () => {
    const orders = new Repository(Orders);
    const O = `"${ordersTable}"`;
    const one = `SELECT * FROM ${O} WHERE tenant_id = $1 AND id = $2`;

    const saved = await orders.save({ tenantId: 'c', id: 1, order: 7, user: 'u3', label: 'saved' });
    expect<unknown>({ value: [saved] }).toEqual(await viaClient(Orders, one, ['c', 1]));
    const updated = await orders.save({ tenantId: 'c', id: 1, label: 'again' });
    expect<unknown>({ value: [updated] }).toEqual(await viaClient(Orders, one, ['c', 1]));

    const many = await orders.saveMany([
      { tenantId: 'c', id: 2, order: 8 },
      { tenantId: 'c', id: 3, order: 9, user: 'u4' },
    ]);
    const stored = (await viaClient(Orders, `SELECT * FROM ${O} WHERE tenant_id = $1 AND id >= 2 ORDER BY id`, [
      'c',
    ])) as {
      value: unknown[];
    };
    expect([...many].sort((a, b) => (a as { id: number }).id - (b as { id: number }).id)).toEqual(
      stored.value as never,
    );

    const before = (await viaClient(Orders, one, ['c', 1])) as { value: unknown[] };
    expect(await orders.delete({ tenantId: 'c', id: 1 })).toEqual({ success: true, item: before.value[0] } as never);
    expect(await orders.delete({ tenantId: 'c', id: 1 })).toEqual({ success: false });
    await orders.deleteMany({ tenantId: 'c' });
  });

  it('counts on the pool client what the connection path counts, and refuses what it refuses', async () => {
    const things = new Repository(Things);
    const orders = new Repository(Orders);
    const cases: [() => Promise<unknown>, number][] = [
      [() => things.count(), 3],
      [() => things.count({ ownerId: 'o1' }), 2],
      [() => orders.count({ tenantId: 'a', id: 1 }), 1],
      [() => orders.count({ user: 'nobody' }), 0],
      // A composed count: an operator.
      [() => orders.count({ order: { gte: 2 } } as never), 2],
    ];
    const connection = spyOn(Repository.prototype as never, 'countOnConnection' as never);
    try {
      for (const [count, total] of cases) {
        expect(await outcome(count, false)).toEqual({ value: total });
        expect(await outcome(count, true)).toEqual({ value: total });
      }
      // Each count in transactional mode, and the composed one, took the connection path; the others did not.
      expect(connection).toHaveBeenCalledTimes(cases.length + 1);
    } finally {
      connection.mockRestore();
    }
    const ghosts = new Repository(Ghost);
    expect(await outcome(() => ghosts.count(), false)).toEqual({ code: '42P01' });
    expect(await outcome(() => ghosts.count(), true)).toEqual({ code: '42P01' });
  });

  it('cancels a find in flight at the abort, at the protocol level', async () => {
    const locker = await admin.reserve();
    try {
      await locker`BEGIN`;
      await locker.unsafe(`LOCK TABLE "${table}" IN ACCESS EXCLUSIVE MODE`);
      const controller = new AbortController();
      const found = runInContext({ signal: controller.signal }, () =>
        new Repository(Things).get({ id: 't1' }),
      ) as Promise<unknown>;
      await waitFor(async () => (await waitingFinds()) === 1);

      controller.abort();
      expect(await found.catch((reason: unknown) => reason)).toBeInstanceOf(QueryAbortError);
      await waitFor(async () => (await waitingFinds()) === 0);
    } finally {
      await locker`ROLLBACK`;
      locker.release();
    }
    // The member the find held is back: the next find runs.
    expect(await new Repository(Things).get({ id: 't2' })).toMatchObject({ id: 't2', ownerId: 'o1' } as never);
  });
});
