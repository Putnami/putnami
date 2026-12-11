import { describe, expect, it } from 'bun:test';
import type { SQL } from 'bun';
import { specTest } from '@putnami/spectest';
import { CapturedQuery, driverQuery, normalizeError, poolClient, type Releasable } from '../src/postgres/sql-query';

type DriverResult = unknown[] & { count: number; command: string };

function result(rows: unknown[], command = 'SELECT'): DriverResult {
  return Object.assign(rows, { count: rows.length, command });
}

/**
 * A driver stand-in whose every statement answers `answer`, so the shape the
 * client hands out can be asserted without a database. A mode method records
 * itself and keeps the same answer.
 */
function fakeDriver(answer: unknown) {
  const modes: string[] = [];
  const driver = (_strings: TemplateStringsArray) => {
    const query = Promise.resolve(answer) as Promise<unknown> & Record<string, unknown>;
    for (const mode of ['execute', 'values', 'raw', 'simple']) {
      query[mode] = () => {
        if (mode !== 'execute') modes.push(mode);
        return query;
      };
    }
    return query;
  };
  Object.assign(driver, { reserve: async () => driver, release: () => {}, end: async () => {} });
  return { sql: poolClient(driver as unknown as SQL), modes };
}

describe('client results', () => {
  specTest(
    'gives row keys in camelCase and turns typed arrays into plain arrays, keeping count and command',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'the-sql-client-is-putnami-owned',
      check: 'a-row-query-returns-camel-case-keys-and-plain-arrays',
    },
    async () => {
      const { sql } = fakeDriver(
        result([
          { user_id: 1, scores: new Int32Array([1, 2]), ratios: new Float32Array([0.5]), blob: new Uint8Array([7]) },
        ]),
      );
      const rows = await sql`SELECT 1`;
      expect(rows.count).toBe(1);
      expect(rows.command).toBe('SELECT');
      const [row] = rows;
      expect(row?.['userId']).toBe(1);
      expect(row?.['scores']).toEqual([1, 2]);
      expect(Array.isArray(row?.['scores'])).toBe(true);
      expect(row?.['ratios']).toEqual([0.5]);
      // A byte buffer stays one.
      expect(row?.['blob']).toBeInstanceOf(Uint8Array);
    },
  );

  it('converts every row of a result with the column names of the first, and a row that lacks one on its own', async () => {
    const { sql } = fakeDriver(
      result([
        { task_id: 1, created_at: 'a', tags: new Int32Array([1]) },
        { task_id: 2, created_at: 'b', tags: null },
        // A row that lacks a column of the first is converted on its own columns.
        { other_col: 3 },
        // An inherited name is not a column the row holds.
        Object.assign(Object.create({ task_id: 'inherited' }), { created_at: 'c' }),
      ]),
    );
    const rows = await sql`SELECT 1`;
    expect<unknown[]>([...rows]).toEqual([
      { taskId: 1, createdAt: 'a', tags: [1] },
      { taskId: 2, createdAt: 'b', tags: null },
      { otherCol: 3 },
      { createdAt: 'c' },
    ]);
  });

  it('keeps the count and command of each nested result of a multi-statement values() query', async () => {
    const nested = result([result([[1, new Int32Array([3])]], 'SELECT'), result([], 'UPDATE')]);
    const { sql, modes } = fakeDriver(nested);
    const outcome = (await sql`SELECT 1; UPDATE t SET x = 1`.simple().values()) as unknown as DriverResult[];
    expect(modes).toEqual(['values', 'simple']);
    expect(outcome).toHaveLength(2);
    expect(outcome[0]?.command).toBe('SELECT');
    expect(outcome[0]?.count).toBe(1);
    expect(outcome[0]?.[0]).toEqual([1, [3]]);
    expect(outcome[1]?.command).toBe('UPDATE');
  });

  it('keeps the rows of a single values() query as arrays of plain values', async () => {
    const { sql } = fakeDriver(result([[1, new Int32Array([4, 5])]]));
    const rows = await sql`SELECT 1`.values();
    expect(rows).toEqual([[1, [4, 5]]] as never);
    expect(rows.count).toBe(1);
  });

  it('hands out the driver rows as they are when every column is already camelCase and no value converts', async () => {
    const createdAt = new Date('2026-01-01T00:00:00Z');
    const answer = result([
      { id: 1, createdAt, tags: ['a'], blob: new Uint8Array([7]), note: null },
      { id: 2, createdAt, tags: [], blob: new Uint8Array([8]), note: 'b' },
    ]);
    const { sql } = fakeDriver(answer);
    const rows = await sql`SELECT 1`;
    expect(rows as unknown).not.toBe(answer);
    expect(rows).toHaveLength(2);
    expect(rows[0] as unknown).toBe(answer[0]);
    expect(rows[1] as unknown).toBe(answer[1]);
    expect(rows.count).toBe(2);
    expect(rows.command).toBe('SELECT');
    expect(rows[1]?.['blob']).toBeInstanceOf(Uint8Array);
  });

  it('gives a result handed out as it is a zero count and an empty command when the driver set none', async () => {
    const answer = [{ id: 1 }];
    const { sql } = fakeDriver(answer);
    const rows = await sql`SELECT 1`;
    expect(rows[0] as unknown).toBe(answer[0]);
    expect(rows.count).toBe(0);
    expect(rows.command).toBe('');
    // The driver's own result is left as it was.
    expect(Object.keys(answer)).toEqual(['0']);
  });

  it('gives a result handed out as it is the shape of a copied one, not the driver result type', async () => {
    // A driver result type with members of its own, as Bun's `SQLResultArray`.
    class DriverResultArray extends Array {
      lastInsertRowid = null;
      affectedRows = null;
      count = 1;
      command = 'SELECT';
    }
    const driverResult = (rows: unknown[]) => DriverResultArray.from(rows) as unknown as unknown[];
    const shape = (value: unknown[]) => ({
      keys: Reflect.ownKeys(value),
      prototype: Object.getPrototypeOf(value),
      constructor: value.constructor,
      enumerable: Object.keys(value),
    });
    const { sql: handedOut } = fakeDriver(driverResult([{ id: 1, createdAt: 'a' }]));
    const { sql: copied } = fakeDriver(driverResult([{ id: 1, created_at: 'a' }]));
    const left = await handedOut`SELECT 1`;
    const right = await copied`SELECT 1`;
    expect(left[0]).toEqual({ id: 1, createdAt: 'a' });
    expect(right[0]).toEqual({ id: 1, createdAt: 'a' });
    expect(shape(left)).toEqual(shape(right));
    expect(Object.getPrototypeOf(left)).toBe(Array.prototype);
    expect(left.constructor).toBe(Array);
    expect(Reflect.ownKeys(left)).toEqual(['0', 'length', 'count', 'command']);
    expect(Object.keys(left)).toEqual(['0', 'count', 'command']);
  });

  it('copies a result with a column to camelCase, a value to convert or a row without a column of the first', async () => {
    const cases: [unknown[], unknown[]][] = [
      [result([{ id: 1, created_at: 'a' }]), [{ id: 1, createdAt: 'a' }]],
      [result([{ id: 1, scores: new Int32Array([1, 2]) }]), [{ id: 1, scores: [1, 2] }]],
      [result([{ id: 1, scores: [new Int32Array([3])] }]), [{ id: 1, scores: [[3]] }]],
      [result([{ id: 1, name: 'a' }, { id: 2 }]), [{ id: 1, name: 'a' }, { id: 2 }]],
      [
        result([{ id: 1 }, Object.assign(Object.create({ id: 'inherited' }), { name: 'b' })]),
        [{ id: 1 }, { name: 'b' }],
      ],
    ];
    for (const [answer, expected] of cases) {
      const { sql } = fakeDriver(answer);
      const rows = await sql`SELECT 1`;
      expect(rows as unknown).not.toBe(answer);
      expect<unknown[]>([...rows]).toEqual(expected);
      expect(Array.isArray(rows[0]?.['scores'] ?? [])).toBe(true);
    }
  });

  it('gives each result of one statement the keys of its own columns when they change from one call to the next', async () => {
    const answers = [
      result([{ task_id: 1 }]),
      result([{ task_id: 2 }, { task_id: 3 }]),
      result([{ user_id: 4, done: true }]),
      result([{ id: 5, createdAt: 'a' }]),
      result([{ task_id: 6 }]),
    ];
    // One call site, so one statement: a value of it could change its columns.
    const outcomes = await Promise.all(
      answers.map(async (answer) => {
        const { sql } = fakeDriver(answer);
        return [...(await sql`SELECT ${'columns'}`)];
      }),
    );
    expect<unknown[]>(outcomes).toEqual([
      [{ taskId: 1 }],
      [{ taskId: 2 }, { taskId: 3 }],
      [{ userId: 4, done: true }],
      [{ id: 5, createdAt: 'a' }],
      [{ taskId: 6 }],
    ]);
    expect(outcomes[3]?.[0] as unknown).toBe(answers[3]?.[0]);
  });
});

const SELECT_ONE = Object.freeze(Object.assign(['SELECT 1'], { raw: ['SELECT 1'] })) as unknown as TemplateStringsArray;

/**
 * A query whose dispatch runs it at once on a driver stand-in, as a
 * datasource client does with a free member: `answer` makes each driver
 * query's outcome, and `member` goes back once it settles.
 */
function queryRunAtOnce(answer: () => Promise<unknown>, member?: Releasable) {
  let sent = 0;
  const conn = () => {
    sent++;
    const query = answer() as Promise<unknown> & Record<string, unknown>;
    for (const mode of ['execute', 'values', 'raw', 'simple']) query[mode] = () => query;
    query['cancel'] = () => {};
    return query;
  };
  const query = new CapturedQuery((captured) => captured.runOn(conn as unknown as SQL, false, member), {
    kind: 'template',
    strings: SELECT_ONE,
    values: [],
  });
  return { query, sent: () => sent };
}

/** `query` as what awaiting it gives: rows. */
function rows(query: CapturedQuery): Promise<unknown[]> {
  return query as unknown as Promise<unknown[]>;
}

/** What `query` rejects with, through its catch. */
function reasonOf(query: CapturedQuery): Promise<unknown> {
  return query.catch((error: unknown) => error) as Promise<unknown>;
}

describe('awaiting a query run at once', () => {
  it('settles the first await with the rows and a later await with the same rows, sending the query once', async () => {
    const { query, sent } = queryRunAtOnce(async () => result([{ task_id: 1 }]));
    const first = await rows(query);
    expect(first[0]).toEqual({ taskId: 1 });
    expect(await rows(query)).toBe(first);
    expect(sent()).toBe(1);
  });

  it('settles a then that comes while the query runs with the same rows', async () => {
    const { query, sent } = queryRunAtOnce(async () => result([{ task_id: 1 }]));
    const first = query.then((rows) => rows);
    const second = query.then((rows) => rows);
    const [a, b] = await Promise.all([first, second]);
    expect(b).toBe(a);
    expect(sent()).toBe(1);
  });

  it('rejects the first await and every later one with the same normalized error', async () => {
    const failure = Object.assign(new Error('duplicate key'), { code: 'ERR_POSTGRES_SERVER_ERROR', errno: '23505' });
    const { query } = queryRunAtOnce(() => Promise.reject(failure));
    const first = query.then(
      () => undefined,
      (error: unknown) => error,
    );
    // A catch that comes while the query runs.
    const waiting = reasonOf(query);
    expect(await first).toBe(failure);
    expect((failure as { code: string }).code).toBe('23505');
    expect(await waiting).toBe(failure);
    expect(await reasonOf(query)).toBe(failure);
  });

  it('gives the member back before the first await resumes, and rejects with what a release throws', async () => {
    const released: string[] = [];
    const { query } = queryRunAtOnce(async () => result([{ id: 1 }]), { release: () => released.push('released') });
    await rows(query);
    expect(released).toEqual(['released']);

    const boom = new Error('release failed');
    const failing = queryRunAtOnce(async () => result([{ id: 1 }]), {
      release: () => {
        throw boom;
      },
    }).query;
    expect(
      await failing.then(
        () => undefined,
        (error: unknown) => error,
      ),
    ).toBe(boom);
    expect(await reasonOf(failing)).toBe(boom);
  });

  it('rejects only the promise of a then whose callback throws', async () => {
    const { query } = queryRunAtOnce(async () => result([{ id: 1 }]));
    const thrown = new Error('callback failed');
    const first = query.then(() => {
      throw thrown;
    });
    expect(await first.catch((error: unknown) => error)).toBe(thrown);
    expect((await rows(query))[0]).toEqual({ id: 1 });
  });
});

describe('server errors', () => {
  specTest(
    'carry the SQLSTATE in code and keep the driver code',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'the-sql-client-is-putnami-owned',
      check: 'a-server-error-carries-its-sqlstate-in-code',
    },
    () => {
      const error = Object.assign(new Error('duplicate key'), { code: 'ERR_POSTGRES_SERVER_ERROR', errno: '23505' });
      expect(normalizeError(error)).toBe(error);
      expect(error.code).toBe('23505');
      expect((error as unknown as { driverCode: string }).driverCode).toBe('ERR_POSTGRES_SERVER_ERROR');
      // Normalizing twice changes nothing.
      normalizeError(error);
      expect((error as unknown as { driverCode: string }).driverCode).toBe('ERR_POSTGRES_SERVER_ERROR');
    },
  );

  it('leave a client-side error code alone', () => {
    const error = Object.assign(new Error('refused'), { code: 'ERR_POSTGRES_CONNECTION_REFUSED' });
    normalizeError(error);
    expect(error.code).toBe('ERR_POSTGRES_CONNECTION_REFUSED');
  });
});

describe('row builders', () => {
  function recordingDriver() {
    const calls: unknown[][] = [];
    const driver = (...args: unknown[]) => {
      calls.push(args);
      return { fragment: args };
    };
    Object.assign(driver, { reserve: async () => driver, release: () => {}, end: async () => {} });
    return { sql: poolClient(driver as unknown as SQL), calls };
  }

  it('writes the keys of a class instance in snake_case and its undefined fields as NULL, like a plain object', () => {
    class Task {
      createdAt = new Date(0);
      doneAt: Date | undefined = undefined;
      title = 'a';
    }
    const { sql, calls } = recordingDriver();
    sql(new Task() as never, 'createdAt', 'doneAt');
    sql([new Task(), { title: 'b', doneAt: undefined }] as never);
    expect(calls[0]).toEqual([{ created_at: new Date(0), done_at: null, title: 'a' }, 'created_at', 'done_at']);
    expect(calls[1]).toEqual([
      [
        { created_at: new Date(0), done_at: null, title: 'a' },
        { title: 'b', done_at: null },
      ],
    ]);
  });

  it('leaves a list of dates or byte buffers untouched', () => {
    const { sql, calls } = recordingDriver();
    const dates = [new Date(0), new Date(1)];
    const bytes = new Uint8Array([1]);
    sql(dates as never);
    sql(bytes as never);
    expect(calls[0]?.[0]).toBe(dates);
    expect(calls[1]?.[0]).toBe(bytes);
  });
});

describe('the driver query of a template', () => {
  /** A driver stand-in that records how each statement reached it: as a template call, or as its text. */
  function recordingDriver() {
    const calls: { via: 'template' | 'text'; first: unknown; values: readonly unknown[] }[] = [];
    const driver = (first: unknown, ...values: unknown[]) => {
      calls.push({ via: 'template', first, values });
      return {};
    };
    Object.assign(driver, {
      unsafe: (text: string, parameters: readonly unknown[]) => {
        calls.push({ via: 'text', first: text, values: parameters });
        return {};
      },
    });
    return { driver, calls };
  }

  const template = (strings: TemplateStringsArray, ..._values: unknown[]) => strings;

  it('sends a template whose values are each one parameter as the text the driver builds, built once', () => {
    const { driver, calls } = recordingDriver();
    const strings = template`SELECT * FROM "t" WHERE "id" = ${0} AND "at" < ${0} LIMIT ${0}`;
    const at = new Date(0);
    // Each read of one of its strings is counted: the second statement reads none.
    let reads = 0;
    const counted = new Proxy(strings, {
      get(target, key, receiver) {
        if (typeof key === 'string' && /^\d+$/.test(key)) reads++;
        return Reflect.get(target, key, receiver);
      },
    });
    driverQuery(driver, counted, ['a', at, 1]);
    const readsOfTheFirst = reads;
    driverQuery(driver, counted, [null, new Uint8Array([1]), 2n]);
    expect(readsOfTheFirst).toBe(strings.length);
    expect(reads).toBe(readsOfTheFirst);
    expect(calls.map((call) => call.via)).toEqual(['text', 'text']);
    expect(calls[0]?.first).toBe('SELECT * FROM "t" WHERE "id" = $1  AND "at" < $2  LIMIT $3 ');
    expect(calls[1]?.first).toBe(calls[0]?.first);
    expect(calls[0]?.values).toEqual(['a', at, 1]);
  });

  it('keeps the template call for a statement with no value, an undefined value, any other object, or a value count its strings do not match', () => {
    const { driver, calls } = recordingDriver();
    driverQuery(driver, template`SELECT 1`, []);
    const strings = template`SELECT * FROM "t" WHERE "id" = ${0}`;
    for (const value of [undefined, { a: 1 }, [1, 2], { strings: [] }]) driverQuery(driver, strings, [value]);
    driverQuery(driver, strings, ['a', 'b']);
    expect(calls.map((call) => call.via)).toEqual([
      'template',
      'template',
      'template',
      'template',
      'template',
      'template',
    ]);
    expect(calls[2]?.values).toEqual([{ a: 1 }]);
  });
});
