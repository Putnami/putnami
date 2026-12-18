import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { Optional } from '@putnami/runtime';
import { createDatasourceClient } from '../src/postgres/datasource-client';
import { createDriverPool } from '../src/postgres/driver-pool';
import type { SqlClient } from '../src/sql-client';
import { Column, DateIso, Int, Key, Table } from '../src/index';
import { ensurePostgresContainer, isDockerAvailable, POSTGRES_SETUP_TIMEOUT_MS } from './utils/postgres-helper';

/**
 * Typed selections read from `Bun.SQL` against a real PostgreSQL: one query
 * joins two tables, selects the columns of one and a nested object of the
 * other, and reads typed rows with ISO dates and `null` for `NULL`. It
 * carries no specTest: it skips without a database, and a skipped attestation
 * would block the enforce gate.
 */
const dockerAvailable = await isDockerAvailable();
const CONNECTION = { hostname: '127.0.0.1', port: 6432, database: 'test', username: 'test', password: 'test' };
const schema = `selections_${Date.now()}_${process.pid}`;

const Users = Table('sel_users', {
  id: Key(String),
  username: Column(String),
  bio: Column(Optional(String)),
  image: Column(Optional(String)),
  createdAt: Column(DateIso, { columnName: 'created_at' }),
});

const Articles = Table('sel_articles', {
  id: Key(String),
  title: Column(String),
  authorId: Column(String, { columnName: 'author_id' }),
  createdAt: Column(DateIso, { columnName: 'created_at' }),
});

let sql: SqlClient;

describe.skipIf(!dockerAvailable)('typed selections against PostgreSQL (live)', () => {
  beforeAll(async () => {
    await ensurePostgresContainer('sql-test');
    sql = createDatasourceClient(createDriverPool({ ...CONNECTION, max: 1 }), {
      datasource: 'selections',
      searchPath: schema,
      onEnd: async () => {},
    });
    await sql.unsafe(`CREATE SCHEMA IF NOT EXISTS "${schema}"`);
    await sql.unsafe(
      `CREATE TABLE "${schema}".sel_users (id TEXT PRIMARY KEY, username TEXT NOT NULL, bio TEXT, image TEXT, created_at TIMESTAMPTZ NOT NULL)`,
    );
    await sql.unsafe(
      `CREATE TABLE "${schema}".sel_articles (id TEXT PRIMARY KEY, title TEXT NOT NULL, author_id TEXT NOT NULL REFERENCES "${schema}".sel_users(id), created_at TIMESTAMPTZ NOT NULL)`,
    );
    await sql.unsafe(
      `INSERT INTO "${schema}".sel_users VALUES ('u1', 'ada', NULL, 'ada.png', timestamptz '2026-01-01T00:00:00Z')`,
    );
    await sql.unsafe(
      `INSERT INTO "${schema}".sel_articles VALUES ('a1', 'First', 'u1', timestamptz '2026-02-01T10:00:00Z'), ('a2', 'Second', 'u1', timestamptz '2026-03-01T10:00:00Z')`,
    );
  }, POSTGRES_SETUP_TIMEOUT_MS);

  afterAll(async () => {
    await sql?.unsafe(`DROP SCHEMA IF EXISTS "${schema}" CASCADE`);
    await sql?.end();
  });

  it('joins two tables into typed rows with a nested object, ISO dates and null, in one query', async () => {
    const rows = await sql`
      SELECT ${sql.columns(Articles, 'a', ['id', 'title', 'createdAt'])},
             ${sql.nested('author', Users, 'u', ['username', 'bio', 'image', 'createdAt'])},
             (SELECT count(*)::int FROM sel_articles o WHERE o.author_id = u.id) AS ${sql.alias('authorArticles', Int)}
      FROM sel_articles a
      JOIN sel_users u ON u.id = a.author_id
      ORDER BY a.created_at
    `;
    expect<unknown[]>([...rows]).toEqual([
      {
        id: 'a1',
        title: 'First',
        createdAt: '2026-02-01T10:00:00.000Z',
        author: { username: 'ada', bio: null, image: 'ada.png', createdAt: '2026-01-01T00:00:00.000Z' },
        authorArticles: 2,
      },
      {
        id: 'a2',
        title: 'Second',
        createdAt: '2026-03-01T10:00:00.000Z',
        author: { username: 'ada', bio: null, image: 'ada.png', createdAt: '2026-01-01T00:00:00.000Z' },
        authorArticles: 2,
      },
    ]);
    const createdAt: string | undefined = rows[0]?.author.createdAt;
    const count: number | undefined = rows[0]?.authorArticles;
    expect([createdAt, count]).toEqual(['2026-01-01T00:00:00.000Z', 2]);
  });

  it('reads an optional nested row of a LEFT JOIN as null when it has no match', async () => {
    const rows = await sql`
      SELECT ${sql.columns(Users, 'u', ['username'])},
             ${sql.nested('latest', Articles, 'a', ['title', 'createdAt'], { optional: true })}
      FROM (SELECT 'ghost' AS username, NULL::text AS id) u
      LEFT JOIN sel_articles a ON a.author_id = u.id
    `;
    expect<unknown[]>([...rows]).toEqual([{ username: 'ghost', latest: null }]);
  });
});
