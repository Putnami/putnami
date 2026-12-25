import { describe, expect, test } from 'bun:test';
import { mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { classNames, moduleKeys } from './css-modules.setup';

const SOURCES = join(import.meta.dir, '../src');

/** Every CSS Module of the site, by absolute path. */
function sourceModules(): string[] {
  return readdirSync(SOURCES, { recursive: true, encoding: 'utf8' })
    .filter((file) => file.endsWith('.module.css'))
    .map((file) => join(SOURCES, file))
    .sort((a, b) => a.localeCompare(b));
}

/** The keys Bun's bundler exports for each CSS Module, read back from a build of a module that re-exports them. */
async function bundlerKeys(paths: string[]): Promise<string[][]> {
  const dir = mkdtempSync(join(tmpdir(), 'putnami-dev-css-modules-'));
  try {
    const entry = join(dir, 'entry.ts');
    writeFileSync(
      entry,
      paths.map((path, i) => `export { default as m${i} } from ${JSON.stringify(path)};`).join('\n'),
    );
    const result = await Bun.build({ entrypoints: [entry], target: 'browser' });
    expect(result.success, result.logs.join('\n')).toBe(true);
    const output = result.outputs.find((out) => out.kind === 'entry-point');
    const file = join(dir, 'names.js');
    writeFileSync(file, (await output?.text()) ?? '');
    const names = (await import(file)) as Record<string, Record<string, string>>;
    return paths.map((_, i) => Object.keys(names[`m${i}`] ?? {}).sort((a, b) => a.localeCompare(b)));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

describe('CSS Modules in tests', () => {
  test("exports the keys Bun's bundler exports for every module of the site", async () => {
    const paths = sourceModules();
    expect(paths.length).toBeGreaterThan(5);
    const keys = await bundlerKeys(paths);
    paths.forEach((path, i) => {
      const own = moduleKeys(readFileSync(path, 'utf8')).sort((a, b) => a.localeCompare(b));
      expect({ path, keys: own }).toEqual({ path, keys: keys[i] ?? [] });
    });
  });

  test('reads classes from selectors only, never from a :global one, comments, values or at-rule preludes', () => {
    expect(
      classNames(
        '/* .z */ .a :global(.b:not(.e)) .c { margin: 0.5rem } @media (min-width: 1.5em) { :global(.d) { x: 1 } .f:global(.g) { y: 2 } }',
      ),
    ).toEqual(['a', 'c', 'f']);
  });

  test('exports the keyframes a module declares beside its classes, vendor-prefixed or not, nested in an at-rule or not', () => {
    expect(
      moduleKeys(
        '.a { animation: spin 1s } @keyframes spin { to { x: 1 } } @media (min-width: 1px) { @keyframes fade { to { x: 1 } } } @-webkit-keyframes pulse { to { x: 1 } }',
      ),
    ).toEqual(['a', 'spin', 'fade', 'pulse']);
  });
});
