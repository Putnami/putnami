import { afterAll, afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { SQL } from 'bun';
import { Column, Key, Repository, Table } from '../src/index';
import { type CapturedQuery, createSqlClient } from '../src/postgres/sql-query';
import type { SqlClient } from '../src/sql-client';
import { __setTransactionConnectionFactory } from '../src/transaction';

/**
 * `exists()` reads only the key properties of its argument: every other
 * property is ignored, so it answers whether a row with that key exists, not
 * whether a row with those values exists. A key property left out is not
 * matched, one set to null is compared with `=`, which no row meets; with no
 * key property set, no query is sent and it answers false.
 */

const Members = Table('exists_members', {
  orgId: Key(String, { columnName: 'org_id' }),
  userId: Key(String, { columnName: 'user_id' }),
  role: Column(String),
});

/** Builders come from a real driver that never connects; each query is recorded and answers `rows`. */
const builders = new SQL({ hostname: '127.0.0.1', port: 1, database: 'x', username: 'x', max: 1 });
let sent: CapturedQuery[] = [];
let rows: unknown[] = [];

function recordingClient(): SqlClient {
  return createSqlClient({
    pool: builders,
    dispatch: (query) => {
      query.build(builders);
      sent.push(query);
      return Promise.resolve(Object.assign([...rows], { count: rows.length, command: 'SELECT' }));
    },
    reserve: () => Promise.reject(new Error('not reserved here')),
    begin: () => Promise.reject(new Error('no transaction here')),
    end: async () => {},
  });
}

/** The statement text and the values a query sent, with its fragments inlined. */
function statementOf(query: CapturedQuery | undefined): { text: string; values: unknown[] } {
  const values: unknown[] = [];
  const walk = (captured: CapturedQuery | undefined): string => {
    const template = captured?.template;
    if (template?.kind !== 'template') throw new Error(`not a template: ${template?.kind}`);
    let text = template.strings[0] ?? '';
    template.values.forEach((value, index) => {
      if (value && typeof value === 'object' && 'template' in value) {
        text += walk(value as CapturedQuery);
      } else {
        values.push(value);
        text += '?';
      }
      text += template.strings[index + 1] ?? '';
    });
    return text;
  };
  const text = walk(query).replace(/\s+/g, ' ').trim();
  return { text, values };
}

beforeEach(() => {
  sent = [];
  rows = [];
  const client = Promise.resolve(recordingClient());
  __setTransactionConnectionFactory(() => client);
});

afterEach(() => {
  __setTransactionConnectionFactory(undefined);
});

afterAll(async () => {
  await builders.end({ timeout: 0 });
});

describe('exists()', () => {
  it('matches the key columns only and ignores every other property', async () => {
    rows = [{ '?column?': 1 }];
    const repository = new Repository(Members);
    expect(await repository.exists({ orgId: 'o1', userId: 'u1', role: 'not-the-stored-role' })).toBe(true);
    expect(sent).toHaveLength(1);
    const { text, values } = statementOf(sent[0]);
    // One condition per key column, and no value of another property.
    expect(text).toBe('SELECT 1 FROM ? WHERE ? = ? AND ? = ? LIMIT 1');
    expect(values.filter((value) => typeof value === 'string')).toEqual(['o1', 'u1']);
  });

  it('answers false when no row has the key', async () => {
    rows = [];
    expect(await new Repository(Members).exists({ orgId: 'o1', userId: 'u2' })).toBe(false);
    expect(sent).toHaveLength(1);
  });

  it('matches only the key properties set, when a composite key is partly given', async () => {
    rows = [{ '?column?': 1 }];
    expect(await new Repository(Members).exists({ orgId: 'o1' })).toBe(true);
    const { text, values } = statementOf(sent[0]);
    expect(text).toBe('SELECT 1 FROM ? WHERE ? = ? LIMIT 1');
    expect(values.filter((value) => typeof value === 'string')).toEqual(['o1']);
  });

  it('sends a key property set to null as a condition no row meets', async () => {
    const { text, values } = await (async () => {
      await new Repository(Members).exists({ orgId: 'o1', userId: null as never });
      return statementOf(sent[0]);
    })();
    // A null tests `user_id IS NULL`, which a key column never is: the answer is false for any stored row.
    expect(text).toBe('SELECT 1 FROM ? WHERE ? = ? AND ? IS NULL LIMIT 1');
    expect(values.filter((value) => typeof value !== 'object' || value === null)).toEqual(['o1']);
  });

  it('sends no query and answers false without a key property', async () => {
    rows = [{ '?column?': 1 }];
    expect(await new Repository(Members).exists({ role: 'admin' })).toBe(false);
    expect(sent).toHaveLength(0);
  });
});
