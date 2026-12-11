import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';
import { generateApiLoader } from '../../../src/api/api-codegen';

// Write generated artifacts under the package's (gitignored) .gen, and import the
// fixture from the package tree so its `@putnami/runtime` / src imports resolve.
const packageRoot = join(import.meta.dir, '..', '..', '..');
const fixtures = join(import.meta.dir, 'fixtures');
const original = process.env['PUTNAMI_PROJECT_ROOT'];

describe('generateApiLoader — build-time AOT emission', () => {
  beforeAll(() => {
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
  });
  afterAll(() => {
    if (original === undefined) {
      delete process.env.PUTNAMI_PROJECT_ROOT;
    } else {
      process.env['PUTNAMI_PROJECT_ROOT'] = original;
    }
    rmSync(join(packageRoot, '.gen', 'test', 'api', 'aot'), { recursive: true, force: true });
  });

  it('writes the check of each input of an endpoint when aot is on', async () => {
    const { apiLoaderPath } = await generateApiLoader(fixtures, undefined, false, true);
    const source = readFileSync(apiLoaderPath, 'utf8');
    expect(source).toContain("checks: { query: { digest: '");
    expect(source).toContain('function acceptedInput(value: any)'); // the check, written as code
    expect(source).toContain('input["limit"]');
  });

  it('emits no checks when aot is switched off', async () => {
    const { apiLoaderPath } = await generateApiLoader(fixtures, undefined, false, false);
    const source = readFileSync(apiLoaderPath, 'utf8');
    expect(source).not.toContain('checks:');
    expect(source).not.toContain('acceptedInput');
  });

  it('introspects the method export, not default, to match runtime register()', async () => {
    // fixtures-both exports default (a Uuid query) AND GET (an Int query).
    // Runtime register() uses the GET export, so the codegen must compile GET's schema.
    const both = join(import.meta.dir, 'fixtures-both');
    const { apiLoaderPath } = await generateApiLoader(both, undefined, false, true);
    const source = readFileSync(apiLoaderPath, 'utf8');
    expect(source).toContain('input["page"]'); // GET's query → resolved GET, not default
    expect(source).not.toContain('input["a"]');
  });
});
