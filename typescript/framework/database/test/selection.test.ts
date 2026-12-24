import { describe, expect, it } from 'bun:test';
import type { SQL } from 'bun';
import { Optional } from '@putnami/runtime';
import { specTest } from '@putnami/spectest';
import { Column, DateIso, Int, Key, Table } from '../src/index';
import { poolClient, statementText } from '../src/postgres/sql-query';

const Users = Table('users', {
  id: Key(String),
  username: Column(String),
  bio: Column(Optional(String)),
  image: Column(Optional(String)),
  createdAt: Column(DateIso, { columnName: 'created_at' }),
});

const Articles = Table('articles', {
  id: Key(String),
  title: Column(String),
  authorId: Column(String, { columnName: 'author_id' }),
  slug: Column(String, { fromDatabase: (value) => `/${String(value)}` }),
  createdAt: Column(DateIso, { columnName: 'created_at' }),
});

type DriverResult = unknown[] & { count: number; command: string };

function result(rows: unknown[]): DriverResult {
  return Object.assign(rows, { count: rows.length, command: 'SELECT' });
}

/**
 * A driver stand-in that answers `answer` and records the statement each
 * template call writes: its strings, with a fragment of `unsafe` text inlined
 * and every other value as `$n`.
 */
function fakeDriver(answer: unknown) {
  const statements: string[] = [];
  const fragment = (text: string) => ({ fragment: text });
  const driver = (strings: TemplateStringsArray, ...values: unknown[]) => {
    let text = strings[0] ?? '';
    let n = 0;
    values.forEach((value, i) => {
      text += typeof value === 'object' && value !== null && 'fragment' in value ? value.fragment : `$${++n}`;
      text += strings[i + 1] ?? '';
    });
    statements.push(text.replace(/\s+/g, ' ').trim());
    const query = Promise.resolve(answer) as Promise<unknown> & Record<string, unknown>;
    for (const mode of ['execute', 'values', 'raw', 'simple']) query[mode] = () => query;
    return query;
  };
  Object.assign(driver, {
    unsafe: fragment,
    reserve: async () => driver,
    release: () => {},
    end: async () => {},
  });
  return { sql: poolClient(driver as unknown as SQL), statements };
}

describe('typed selections', () => {
  specTest(
    'reads a join of two tables as typed rows with a nested object, ISO dates and null, in one query',
    {
      feature: 'typescript/typed-sql-selections',
      requirement: 'typed-selections',
      check: 'a-join-reads-typed-rows-with-a-nested-object-iso-dates-and-null',
    },
    async () => {
      const { sql, statements } = fakeDriver(
        result([
          {
            id: 'a1',
            title: 'Hello',
            slug: 'hello',
            createdAt: new Date('2026-01-02T03:04:05.000Z'),
            'author.username': 'ada',
            'author.bio': null,
            'author.image': 'ada.png',
            favorited: true,
          },
        ]),
      );
      const rows = await sql`
        SELECT ${sql.columns(Articles, 'a', ['id', 'title', 'slug', 'createdAt'])},
               ${sql.nested('author', Users, 'u', ['username', 'bio', 'image'])},
               EXISTS (SELECT 1 FROM favorites f WHERE f.article_id = a.id AND f.user_id = ${'me'}) AS ${sql.alias('favorited', Boolean)}
        FROM articles a JOIN users u ON u.id = a.author_id
      `;

      expect(statements).toEqual([
        'SELECT "a"."id" AS "id", "a"."title" AS "title", "a"."slug" AS "slug", "a"."created_at" AS "createdAt", ' +
          '"u"."username" AS "author.username", "u"."bio" AS "author.bio", "u"."image" AS "author.image", ' +
          'EXISTS (SELECT 1 FROM favorites f WHERE f.article_id = a.id AND f.user_id = $1) AS "favorited" ' +
          'FROM articles a JOIN users u ON u.id = a.author_id',
      ]);
      expect(rows.count).toBe(1);
      expect(rows.command).toBe('SELECT');
      expect<unknown[]>([...rows]).toEqual([
        {
          id: 'a1',
          title: 'Hello',
          slug: '/hello',
          createdAt: '2026-01-02T03:04:05.000Z',
          author: { username: 'ada', bio: null, image: 'ada.png' },
          favorited: true,
        },
      ]);

      // The rows are typed by the selections: these compile.
      const [row] = rows;
      const createdAt: string | undefined = row?.createdAt;
      const username: string | undefined = row?.author.username;
      const favorited: boolean | undefined = row?.favorited;
      expect([createdAt, username, favorited]).toEqual(['2026-01-02T03:04:05.000Z', 'ada', true]);
      // A nullable column types as T | null, as it reads.
      const bio: string | null | undefined = row?.author.bio;
      // @ts-expect-error a NULL column reads null, never undefined
      const bioOrUndefined: string | undefined = row?.author.bio;
      expect([bio, bioOrUndefined]).toEqual([null, null]);
      // @ts-expect-error a column the query did not select is not on the row
      expect(row?.authorId).toBeUndefined();
      // @ts-expect-error nor on the nested object
      expect(row?.author.createdAt).toBeUndefined();
    },
  );

  specTest(
    'types the rows of a raw query with the camelCase keys they come back with',
    {
      feature: 'typescript/typed-sql-selections',
      requirement: 'raw-rows-are-typed-by-their-keys',
      check: 'a-snake-case-key-fails-the-type-check-of-a-raw-row',
    },
    async () => {
      const { sql } = fakeDriver(result([{ article_id: 'a1' }]));
      const [row] = await sql<{ article_id: string }[]>`SELECT article_id FROM articles`;
      const id: string | undefined = row?.articleId;
      expect(id).toBe('a1');
      // @ts-expect-error the row's key is articleId
      expect(row?.article_id).toBeUndefined();

      const [driverRow] = await sql<{ article_id: string }[]>`SELECT article_id FROM articles`.driverRows();
      const column: string | undefined = driverRow?.article_id;
      expect(column).toBe('a1');
    },
  );

  it('selects every column of the table by default, and keeps an untyped column as the client gives it', async () => {
    const { sql, statements } = fakeDriver(
      result([{ id: 'u1', username: 'ada', bio: 'hi', image: null, createdAt: new Date(0), extra_col: 7 }]),
    );
    const rows = await sql`SELECT ${sql.columns(Users, 'u')}, 7 AS extra_col FROM users u`;
    expect(statements[0]).toBe(
      'SELECT "u"."id" AS "id", "u"."username" AS "username", "u"."bio" AS "bio", "u"."image" AS "image", ' +
        '"u"."created_at" AS "createdAt", 7 AS extra_col FROM users u',
    );
    expect<unknown>(rows[0]).toEqual({
      id: 'u1',
      username: 'ada',
      bio: 'hi',
      image: null,
      createdAt: '1970-01-01T00:00:00.000Z',
      extraCol: 7,
    });
  });

  it('reads a computed column as a column of its type: a NUMERIC count as a number', async () => {
    const { sql } = fakeDriver(result([{ username: 'ada', total: '3' }]));
    const rows = await sql`
      SELECT ${sql.columns(Users, 'u', ['username'])}, count(*)::numeric AS ${sql.alias('total', Int)}
      FROM users u GROUP BY u.username
    `;
    const total: number | undefined = rows[0]?.total;
    expect(total).toBe(3);
  });

  it('refuses two selections that give one row field, before the statement is sent', async () => {
    const { sql, statements } = fakeDriver(result([]));
    const query = sql`SELECT ${sql.columns(Articles, 'a')}, ${sql.columns(Users, 'u')} FROM articles a, users u`;
    const error = await query.then(
      () => undefined,
      (reason: unknown) => reason,
    );
    expect(String(error)).toContain('both give the row field "id"');
    expect(statements).toEqual([]);
  });

  it('refuses a property the table does not hold and an alias that is not a plain identifier', () => {
    const { sql } = fakeDriver(result([]));
    // @ts-expect-error not a property of the table
    expect(() => sql.columns(Users, 'u', ['email'])).toThrow('Unknown property "email"');
    expect(() => sql.columns(Users, 'u"; DROP TABLE users; --')).toThrow('Unsafe SQL identifier');
    expect(() => sql.nested('a.b', Users, 'u')).toThrow('Unsafe SQL identifier');
    expect(() => sql.alias('x y', Boolean)).toThrow('Unsafe SQL identifier');
  });

  it('keeps the rows of a values() query and the statement text of the debug log', async () => {
    const { sql } = fakeDriver(result([['a1']]));
    const selection = sql.columns(Users, 'u', ['id']);
    const rows = await sql`SELECT ${selection} FROM users u`.values();
    expect(rows[0]).toEqual(['a1']);
    expect(
      statementText({
        kind: 'template',
        strings: Object.assign(['SELECT ', ' FROM users u WHERE id = ', ''], {
          raw: ['SELECT ', ' FROM users u WHERE id = ', ''],
        }),
        values: [selection, 'a1'],
      }),
    ).toBe('SELECT "u"."id" AS "id" FROM users u WHERE id = $1');
  });

  it('reads an optional nested row as null when its joined row is absent, before any converter', async () => {
    const Profiles = Table('profiles', {
      userId: Key(String, { columnName: 'user_id' }),
      website: Column(String, {
        fromDatabase: (value) => {
          if (value === null) throw new Error('the converter read NULL');
          return String(value);
        },
      }),
    });
    const { sql, statements } = fakeDriver(
      result([
        { username: 'ada', 'profile.website': 'ada.dev', 'profile.$absent': false },
        { username: 'bob', 'profile.website': null, 'profile.$absent': true },
      ]),
    );
    const rows = await sql`
      SELECT ${sql.columns(Users, 'u', ['username'])},
             ${sql.nested('profile', Profiles, 'p', ['website'], { optional: true })}
      FROM users u LEFT JOIN profiles p ON p.user_id = u.id
    `;
    expect(statements[0]).toBe(
      'SELECT "u"."username" AS "username", "p"."website" AS "profile.website", ' +
        '("p"."user_id" IS NULL) AS "profile.$absent" FROM users u LEFT JOIN profiles p ON p.user_id = u.id',
    );
    expect<unknown[]>([...rows]).toEqual([
      { username: 'ada', profile: { website: 'ada.dev' } },
      { username: 'bob', profile: null },
    ]);
    const unchecked = (row: (typeof rows)[number]) =>
      // @ts-expect-error an optional nested row may be null
      row.profile.website;
    expect(() => unchecked(rows[1] as (typeof rows)[number])).toThrow(TypeError);
    const website: string | undefined = rows[0]?.profile?.website;
    expect(website).toBe('ada.dev');
  });

  it('refuses driverRows() on a query with selections, unsent', async () => {
    const { sql, statements } = fakeDriver(result([]));
    const error = await sql`SELECT ${sql.columns(Users, 'u', ['id'])} FROM users u`.driverRows().then(
      () => undefined,
      (reason: unknown) => reason,
    );
    expect(String(error)).toContain('driverRows() does not read selections');
    expect(statements).toEqual([]);
  });

  it('refuses an output name PostgreSQL would truncate', () => {
    const { sql } = fakeDriver(result([]));
    const name = `a${'b'.repeat(60)}`;
    expect(() => sql.nested(name, Users, 'u', ['username'])).toThrow('longer than 63 bytes');
    expect(() => sql.alias(`${name}xyz`, Boolean)).toThrow('longer than 63 bytes');
  });

  it('keeps a selected field over a written column that gives the same row field', async () => {
    const { sql } = fakeDriver(result([{ author: 'raw', 'author.username': 'ada', authorId: 'u1' }]));
    const rows = await sql`
      SELECT 'raw' AS author, ${sql.nested('author', Users, 'u', ['username'])},
             ${sql.columns(Articles, 'a', ['authorId'])}
      FROM articles a JOIN users u ON u.id = a.author_id
    `;
    expect<unknown>(rows[0]).toEqual({ author: { username: 'ada' }, authorId: 'u1' });
  });

  it('types a template with no selection as before', async () => {
    const { sql } = fakeDriver(result([{ n: 1 }]));
    const untyped = await sql`SELECT ${1}::int AS n`;
    const typed = await sql<{ n: number }[]>`SELECT ${1}::int AS n`;
    const n: number | undefined = typed[0]?.n;
    expect([untyped[0]?.['n'], n]).toEqual([1, 1]);
  });
});
