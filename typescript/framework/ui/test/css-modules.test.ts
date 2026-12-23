import { describe, expect, test } from 'bun:test';
import { mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import { cssModuleClassNames, cssModuleExports, cssModuleKeyframeNames, cssModuleLocalClassNames } from './css-modules';
import sample from './fixtures/sample.module.css';

const FIXTURE = join(import.meta.dir, 'fixtures/sample.module.css');
const SOURCES = join(import.meta.dir, '../src');

/** Every CSS Module of the package, by absolute path. */
function sourceModules(): string[] {
  return readdirSync(SOURCES, { recursive: true, encoding: 'utf8' })
    .filter((file) => file.endsWith('.module.css'))
    .map((file) => join(SOURCES, file))
    .sort((a, b) => a.localeCompare(b));
}

/** The keys Bun's bundler exports for each CSS Module, read back from a build of a module that re-exports them. */
async function bundlerKeys(paths: string[]): Promise<string[][]> {
  const dir = mkdtempSync(join(tmpdir(), 'putnami-ui-css-modules-'));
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
  test('an imported CSS Module maps each class and keyframes name to itself', () => {
    expect(sample).toEqual({
      root: 'root',
      'icon-wrapper': 'icon-wrapper',
      label: 'label',
      wide: 'wide',
      spin: 'spin',
    });
  });

  test('reads classes from selectors only, never from comments, values or at-rule preludes', () => {
    expect(
      cssModuleClassNames('/* .a */ .b { margin: 0.5rem } @media (min-width: 1.5em) { .c:hover { x: 1 } }'),
    ).toEqual(['b', 'c']);
  });

  test('leaves out the classes a :global selector names from the ones a module owns', () => {
    const css = '.a :global(.b:not(.c)) .d, :global(.e) { x: 1 } .f:global(.g) { y: 2 }';
    expect(cssModuleClassNames(css)).toEqual(['a', 'b', 'c', 'd', 'e', 'f', 'g']);
    expect(cssModuleLocalClassNames(css)).toEqual(['a', 'd', 'f']);
  });

  test('reads keyframes names, vendor-prefixed or not, nested in an at-rule or not', () => {
    expect(
      cssModuleKeyframeNames(
        '/* @keyframes a */ @keyframes spin { to { x: 1 } } @media (min-width: 1px) { @-webkit-keyframes pulse { to { x: 1 } } }',
      ),
    ).toEqual(['spin', 'pulse']);
  });

  test('refuses a module that composes classes, which the test runtime does not resolve', () => {
    expect(() => cssModuleExports('/x/a.module.css', '.a { composes: b; }')).toThrow('composes');
  });

  test("exports the keys Bun's bundler exports, for the fixture and every module of the package", async () => {
    const paths = [FIXTURE, ...sourceModules()];
    const keys = await bundlerKeys(paths);
    paths.forEach((path, i) => {
      const own = Object.keys(cssModuleExports(path, readFileSync(path, 'utf8'))).sort((a, b) => a.localeCompare(b));
      expect({ path, keys: own }).toEqual({ path, keys: keys[i] ?? [] });
    });
  });

  test('names every class and keyframes of a module of the package pui-<component>', () => {
    const modules = sourceModules();
    expect(modules.length).toBeGreaterThan(10);
    for (const path of modules) {
      const component = basename(path, '.module.css');
      const css = readFileSync(path, 'utf8');
      const names = [...cssModuleLocalClassNames(css), ...cssModuleKeyframeNames(css)];
      expect(names.length).toBeGreaterThan(0);
      for (const name of names) {
        const prefixed = name === `pui-${component}` || name.startsWith(`pui-${component}-`);
        expect({ path, name, prefixed }).toEqual({ path, name, prefixed: true });
      }
    }
  });
});
