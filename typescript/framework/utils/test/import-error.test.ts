import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { explainImportError } from '../src';

let root: string;

beforeEach(() => {
  root = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-import-error-')));
  write('app/package.json', JSON.stringify({ name: '@acme/app', dependencies: { lib: '1', open: '1', gone: '1' } }));
  write('app/putnami.json', JSON.stringify({ name: 'shop' }));
  write(
    'app/node_modules/lib/package.json',
    JSON.stringify({ name: 'lib', exports: { '.': './a.js', './b': './b.js', './parts/*': './p/*.js' } }),
  );
  write('app/node_modules/lib/a.js', '');
  write('app/node_modules/open/package.json', JSON.stringify({ name: 'open' }));
});

afterEach(() => {
  rmSync(root, { recursive: true, force: true });
});

function write(path: string, content: string): void {
  mkdirSync(join(root, path, '..'), { recursive: true });
  writeFileSync(join(root, path), content);
}

/** What the failed import of `specifier` by a source of the app is explained as. */
async function explain(specifier: string): Promise<string | undefined> {
  const file = `app/src/${Bun.hash(specifier)}.ts`;
  write(file, `import '${specifier}';\n`);
  const error = await import(join(root, file)).then(
    () => undefined,
    (cause: unknown) => cause,
  );
  expect(error).toBeDefined();
  return explainImportError(error)?.replace(/src\/\d+\.ts/, 'src/x.ts');
}

describe('explainImportError', () => {
  it('names the path a package does not export and what it exports', async () => {
    expect(await explain('lib/c')).toBe(
      "'lib/c', imported by src/x.ts, is not exported by 'lib': import what it exports (lib, lib/b, lib/parts/*), " +
        "or add './c' to the exports of its package.json",
    );
  });

  it('names the command that declares a package, with the project name of putnami.json', async () => {
    expect(await explain('@acme/none/x')).toBe(
      "'@acme/none', imported by src/x.ts, is not a dependency of @acme/app: " +
        'run `putnami deps add @acme/none --projects shop`',
    );
  });

  it('tells a declared package that is not installed, and a path that names no file', async () => {
    expect(await explain('gone')).toContain(
      'is a dependency of @acme/app that is not installed: run `putnami install`',
    );
    expect(await explain('lib/b')).toContain("names no file of the package 'lib'");
    expect(await explain('lib/parts/gone')).toContain("names no file of the package 'lib'");
    expect(await explain('open/x')).toContain("names no file of the package 'open'");
  });

  it('names the file an alias of tsconfig.json looks for, and no package to add', async () => {
    write(
      'app/base.json',
      '{ "compilerOptions": { "paths": { "@/*": ["./src/*"], "@/ui/*": ["./ui/*", "./kit/*"] } } }',
    );
    write('app/tsconfig.json', '{\n  // the aliases of the app\n  "extends": "./base.json",\n}');
    expect(await explain('@/lib/csp')).toBe(
      "'@/lib/csp', imported by src/x.ts, names no file: the paths of tsconfig.json look for it at src/lib/csp, " +
        'and no file is there: add it, or fix the import',
    );
    expect(await explain('@/ui/button')).toContain('look for it at ui/button, then kit/button, and');
    expect(await explain('@acme/none')).toContain('run `putnami deps add @acme/none --projects shop`');
  });

  it('explains a message of a failed Bun.build', async () => {
    write('app/src/page.ts', "import 'lib/c';\n");
    const built = await Bun.build({ entrypoints: [join(root, 'app/src/page.ts')], throw: false });
    expect(built.success).toBe(false);
    expect(built.logs.map(explainImportError)).toEqual([
      expect.stringContaining("'lib/c', imported by src/page.ts, is not exported by 'lib'"),
    ]);
  });

  it('explains no import of an installed package, which is no project to edit', async () => {
    write('app/node_modules/lib/a.js', "import 'phantom';\n");
    const error = await import(join(root, 'app/node_modules/lib/a.js')).catch((cause: unknown) => cause);
    expect((error as { specifier?: string }).specifier).toBe('phantom');
    expect(explainImportError(error)).toBeUndefined();
  });

  it('explains no relative import and no other error', async () => {
    expect(await explain('./missing')).toBeUndefined();
    expect(explainImportError(new Error('boom'))).toBeUndefined();
    expect(explainImportError(undefined)).toBeUndefined();
  });
});
