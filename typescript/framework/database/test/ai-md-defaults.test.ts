// The connection defaults AI.md states are the ones the configuration applies.
// An agent takes them from AI.md, without reading the source, so a changed
// default fails here until AI.md follows.
import { describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { PostgresConfig } from '../src/postgres/config';

/** AI.md on one line, so a re-wrap of its prose never fails a match. */
const text = readFileSync(join(import.meta.dir, '..', 'AI.md'), 'utf8').replace(/\s+/g, ' ');

function stated(pattern: RegExp): number {
  const value = pattern.exec(text)?.[1];
  if (value === undefined) throw new Error(`AI.md states nothing that matches ${pattern}`);
  return Number(value);
}

function defaultOf(key: keyof typeof PostgresConfig.schema): unknown {
  return (PostgresConfig.schema[key] as { default?: unknown }).default;
}

describe('the connection defaults AI.md states', () => {
  test('the pool size is the default of poolSize', () => {
    expect(stated(/`database\.<name>\.poolSize` sets the pool, (\d+) connections by default/)).toBe(
      defaultOf('poolSize') as number,
    );
  });

  test('the row cap is the default of maxRowLimit', () => {
    expect(stated(/`maxRowLimit` caps a `find\(\)`, (\d+) rows by default/)).toBe(defaultOf('maxRowLimit') as number);
  });
});
