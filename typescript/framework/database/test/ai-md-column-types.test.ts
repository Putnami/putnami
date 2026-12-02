// The column-type table of AI.md names where each type comes from: a
// JavaScript global, imported from nowhere, or an export of this package.
// It is read back here, so the table cannot drift from what the package exports.
import { describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import * as database from '../src';

interface ColumnTypeRow {
  name: string;
  from: string;
}

function columnTypeRows(): ColumnTypeRow[] {
  const text = readFileSync(join(import.meta.dir, '..', 'AI.md'), 'utf8');
  const lines = text.split('\n');
  const header = lines.findIndex((line) => line.startsWith('| Column type | Import |'));
  if (header < 0) {
    throw new Error('AI.md holds no "| Column type | Import |" table');
  }
  const rows: ColumnTypeRow[] = [];
  for (const line of lines.slice(header + 2)) {
    if (!line.startsWith('|')) break;
    const [type = '', from = ''] = line
      .split('|')
      .slice(1)
      .map((cell) => cell.trim());
    const name = /^`([A-Za-z]+)/.exec(type)?.[1];
    if (!name) throw new Error(`AI.md column-type row without a type name: ${line}`);
    rows.push({ name, from: from.replaceAll('`', '') });
  }
  return rows;
}

describe('the AI.md column-type table', () => {
  const rows = columnTypeRows();

  test('names the globals and the package exports a column takes', () => {
    expect(rows.map((row) => row.name)).toEqual(expect.arrayContaining(['String', 'Number', 'Boolean', 'Int', 'Uuid']));
    expect(rows.every((row) => row.from === 'global' || row.from === '@putnami/database')).toBe(true);
  });

  test('a global is a JavaScript global, and the package exports none of that name', () => {
    for (const row of rows.filter((candidate) => candidate.from === 'global')) {
      expect({ name: row.name, global: typeof (globalThis as Record<string, unknown>)[row.name] }).toEqual({
        name: row.name,
        global: 'function',
      });
      expect({ name: row.name, exported: row.name in database }).toEqual({ name: row.name, exported: false });
    }
  });

  test('a package type is an export of @putnami/database', () => {
    for (const row of rows.filter((candidate) => candidate.from === '@putnami/database')) {
      expect({ name: row.name, exported: row.name in database }).toEqual({ name: row.name, exported: true });
    }
  });
});
