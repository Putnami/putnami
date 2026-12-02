// The docs a TypeScript agent reads name the variable that points `putnami
// test` at a PostgreSQL server the developer already runs. It is read back
// here against the test-env task of the TypeScript extension, which takes it
// from the environment, so the documented name cannot drift from the one the
// run reads.
import { describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

const VARIABLE = 'PUTNAMI_TEST_PG_URL';
const root = join(import.meta.dir, '..');

function read(path: string): string {
  return readFileSync(join(root, path), 'utf8');
}

/** The names every task of the extension manifest takes from the environment. */
function envInputs(): Set<string> {
  const names = new Set<string>();
  const visit = (node: unknown): void => {
    if (Array.isArray(node)) {
      node.forEach(visit);
      return;
    }
    if (node === null || typeof node !== 'object') return;
    for (const [key, value] of Object.entries(node)) {
      if (value !== null && typeof value === 'object' && (value as { from?: unknown }).from === 'env') {
        names.add(key);
      }
      visit(value);
    }
  };
  visit(JSON.parse(read('../../extension/putnami.extension.json')));
  return names;
}

describe('the test server variable the docs name', () => {
  test('is one the TypeScript extension reads from the environment', () => {
    expect(envInputs().has(VARIABLE)).toBe(true);
  });

  test('AI.md and doc/test-database.md name it, with sslmode', () => {
    expect(read('AI.md')).toContain(`\`${VARIABLE}\``);
    const guide = read('doc/test-database.md');
    expect(guide).toContain(`\`${VARIABLE}\``);
    expect(guide).toContain('sslmode=disable');
    expect(guide).toContain(`${VARIABLE}="$DATABASE_URL" putnami test`);
  });
});
