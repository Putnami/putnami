import { describe, expect, test } from 'bun:test';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import type { OpenApiDocument } from '@putnami/application';
import type { SpecIR } from '../../src/generator/ir.type';
import { readOpenApiSpec } from '../../src/generator/openapi-reader';

/**
 * Golden parity harness.
 *
 * The reader's mapping cases
 * (`protocols/clientcontract/fixtures/reader/openapi/*.openapi.json`) are
 * asserted against their expected intermediate representation
 * (`protocols/clientcontract/fixtures/reader/ir/*.ir.json`). The Go reader
 * reads the same inputs and matches that IR structurally
 * (`go/framework/api/clientir_test.go`). The cross-language golden of the
 * first-party contract is `protocols/clientcontract/fixtures/ir/full.ir.json`.
 *
 * `specHash` is excluded from the comparison: it is a derived drift token over
 * the raw document bytes, not part of the structural IR contract.
 */
const READER_FIXTURES = join(
  import.meta.dir,
  '..',
  '..',
  '..',
  '..',
  '..',
  'protocols',
  'clientcontract',
  'fixtures',
  'reader',
);
const OPENAPI_DIR = join(READER_FIXTURES, 'openapi');
const IR_DIR = join(READER_FIXTURES, 'ir');

function fixtureNames(): string[] {
  return readdirSync(OPENAPI_DIR)
    .filter((f) => f.endsWith('.openapi.json'))
    .map((f) => f.replace('.openapi.json', ''))
    .sort();
}

function readJson<T>(path: string): T {
  return JSON.parse(readFileSync(path, 'utf8')) as T;
}

describe('openapi reader golden fixtures', () => {
  const names = fixtureNames();

  test('fixture set is non-empty', () => {
    expect(names.length).toBeGreaterThan(0);
  });

  for (const name of names) {
    test(`reads ${name} to the expected IR`, () => {
      const doc = readJson<OpenApiDocument>(join(OPENAPI_DIR, `${name}.openapi.json`));
      const expected = readJson<SpecIR>(join(IR_DIR, `${name}.ir.json`));

      const { specHash, ...actual } = readOpenApiSpec(doc);
      expect(specHash).toBeTypeOf('string');
      expect(actual).toEqual(expected);
    });
  }
});
