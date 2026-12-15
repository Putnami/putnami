import { afterEach, describe, expect, it, spyOn } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, relative } from 'node:path';
import { GeneratorHelper } from '../src';
import { PackageLookup, packageImport, packageImportSpecifier } from '../src/server/package-specifier';

const roots: string[] = [];

afterEach(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

function write(path: string, content: string): void {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
}

/**
 * A workspace with an application and a library beside it: the application's
 * node_modules links the library under its name, as a workspace install does.
 */
function workspace(libraryManifest: Record<string, unknown> = { name: '@acme/shared' }) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-package-specifier-')));
  roots.push(root);
  const app = join(root, 'apps', 'app');
  const library = join(root, 'libs', 'shared');
  write(join(app, 'package.json'), JSON.stringify({ name: 'app' }));
  write(join(app, 'src', 'api', 'own', 'get.ts'), 'export default 1;\n');
  write(join(library, 'package.json'), JSON.stringify(libraryManifest));
  write(join(library, 'src', 'api', 'items', 'get.ts'), 'export default 1;\n');
  write(join(library, 'src', 'app', 'page.tsx'), 'export default 1;\n');
  mkdirSync(join(app, 'node_modules', '@acme'), { recursive: true });
  symlinkSync(library, join(app, 'node_modules', '@acme', 'shared'), 'junction');
  const loader = join(app, '.gen', '@external', '2', 'libs', 'shared', 'src', 'api', '.api-application.gen.ts');
  return { root, app, library, loader };
}

describe('packageImportSpecifier', () => {
  it('imports a file of a linked library without an exports map by its package path', () => {
    const { library, loader } = workspace();
    expect(packageImportSpecifier(loader, join(library, 'src', 'api', 'items', 'get.ts'))).toBe(
      '@acme/shared/src/api/items/get',
    );
    // A path without its extension finds the file on disk.
    expect(packageImportSpecifier(loader, join(library, 'src', 'app', 'page'))).toBe('@acme/shared/src/app/page');
  });

  it('imports through the subpath of an exports map that exposes the file', () => {
    const { library, loader } = workspace({
      name: '@acme/shared',
      exports: {
        '.': './src/index.ts',
        './routes/*': { types: './src/api/*.ts', default: './src/api/*.ts' },
        './page': './src/app/page.tsx',
      },
    });
    expect(packageImportSpecifier(loader, join(library, 'src', 'api', 'items', 'get.ts'))).toBe(
      '@acme/shared/routes/items/get',
    );
    expect(packageImportSpecifier(loader, join(library, 'src', 'app', 'page.tsx'))).toBe('@acme/shared/page');
  });

  it('reads a root-only exports value as the package root', () => {
    const { library, loader } = workspace({ name: '@acme/shared', exports: './src/api/items/get.ts' });
    expect(packageImportSpecifier(loader, join(library, 'src', 'api', 'items', 'get.ts'))).toBe('@acme/shared');
    expect(packageImportSpecifier(loader, join(library, 'src', 'app', 'page.tsx'))).toBeUndefined();
  });

  it('keeps a relative import when the exports map hides the file or would name its extension', () => {
    const { library, loader } = workspace({
      name: '@acme/shared',
      exports: { '.': './src/index.ts', './raw/*': './src/*', './dist/*': './dist/*.js', './x': null },
    });
    expect(packageImportSpecifier(loader, join(library, 'src', 'api', 'items', 'get.ts'))).toBeUndefined();
  });

  it('keeps a relative import when resolving the subpath back through the map lands elsewhere', () => {
    const get = (exports: unknown) => {
      const { library, loader } = workspace({ name: '@acme/shared', exports });
      return packageImportSpecifier(loader, join(library, 'src', 'api', 'items', 'get.ts'));
    };
    // A more specific pattern excludes the path.
    expect(get({ './*': './src/*.ts', './api/*': null })).toBeUndefined();
    // An exact key wins over the pattern and names another file.
    expect(get({ './api/items/get': './src/other.ts', './*': './src/*.ts' })).toBeUndefined();
    // Only the types condition names the source; Bun and Node load dist.
    expect(get({ './*': { types: './src/*.ts', default: './dist/*.js' } })).toBeUndefined();
    // A more specific pattern that names the same file wins and is kept.
    expect(get({ './*': './lib/*.js', './api/*': './src/api/*.ts' })).toBe('@acme/shared/api/items/get');
    // A matched condition that excludes the path excludes it.
    expect(get({ './*': { node: null, default: './src/*.ts' } })).toBeUndefined();
    // The browser build resolves module before default.
    expect(get({ './*': { module: './dist/*.mjs', default: './src/*.ts' } })).toBeUndefined();
    // An array skips an entry that excludes, and one whose conditions do not match.
    expect(get({ './api/*': [null, { worker: './w/*.js' }, './src/api/*.ts'] })).toBe('@acme/shared/api/items/get');
    expect(get({ './api/*': [null] })).toBeUndefined();
    // An array target resolves to its first entry.
    expect(get({ './api/*': ['./src/api/*.ts', './dist/api/*.js'] })).toBe('@acme/shared/api/items/get');
  });

  it('keeps a relative import for a package installed under node_modules', () => {
    const { root, app, loader } = workspace();
    const installed = join(root, 'node_modules', '@vendor', 'x');
    write(join(installed, 'package.json'), JSON.stringify({ name: '@vendor/x' }));
    write(join(installed, 'dist', 'api', 'get.ts'), 'export default 1;\n');
    mkdirSync(join(app, 'node_modules', '@vendor'), { recursive: true });
    symlinkSync(installed, join(app, 'node_modules', '@vendor', 'x'), 'junction');
    expect(packageImportSpecifier(loader, join(installed, 'dist', 'api', 'get.ts'))).toBeUndefined();
  });

  it('keeps a relative import for a file of the importing package, of no package, or that does not exist', () => {
    const { root, app, library, loader } = workspace();
    expect(packageImportSpecifier(loader, join(app, 'src', 'api', 'own', 'get.ts'))).toBeUndefined();
    write(join(root, 'loose', 'get.ts'), 'export default 1;\n');
    expect(packageImportSpecifier(loader, join(root, 'loose', 'get.ts'))).toBeUndefined();
    expect(packageImportSpecifier(loader, join(library, 'src', 'missing'))).toBeUndefined();
    expect(packageImportSpecifier(loader, join(library, 'src', 'missing.ts'))).toBeUndefined();
  });

  it('keeps a relative import when the package does not resolve to that folder from the importer', () => {
    const { root, app, library, loader } = workspace();
    // Another copy of the package wins the lookup.
    rmSync(join(app, 'node_modules', '@acme', 'shared'));
    const copy = join(root, 'copy');
    write(join(copy, 'package.json'), JSON.stringify({ name: '@acme/shared' }));
    symlinkSync(copy, join(app, 'node_modules', '@acme', 'shared'), 'junction');
    expect(packageImportSpecifier(loader, join(library, 'src', 'api', 'items', 'get.ts'))).toBeUndefined();
  });

  it('keeps a relative import when no node_modules holds the package', () => {
    const { app, library, loader } = workspace();
    rmSync(join(app, 'node_modules'), { recursive: true, force: true });
    expect(packageImportSpecifier(loader, join(library, 'src', 'api', 'items', 'get.ts'))).toBeUndefined();
  });

  it('skips a manifest without a name or that does not parse', () => {
    const { library, loader } = workspace();
    write(join(library, 'src', 'package.json'), JSON.stringify({ type: 'module' }));
    write(join(library, 'src', 'app', 'package.json'), '{ not json');
    const lookup = new PackageLookup();
    expect(packageImportSpecifier(loader, join(library, 'src', 'app', 'page.tsx'), lookup)).toBe(
      '@acme/shared/src/app/page',
    );
    // The lookup reads each manifest once.
    expect(packageImportSpecifier(loader, join(library, 'src', 'app', 'page.tsx'), lookup)).toBe(
      '@acme/shared/src/app/page',
    );
  });
});

describe('GeneratorHelper.importSource', () => {
  it("imports a linked library's file by package name and keeps relative paths otherwise", async () => {
    const { app, library, loader } = workspace();
    const generator = new GeneratorHelper(loader);
    const toLibrary = relative(dirname(loader), join(library, 'src', 'api'));
    expect(generator.importSource(join(toLibrary, 'items', 'get.ts'))).toBe('@acme/shared/src/api/items/get');
    expect(generator.importSource('items/get.ts', toLibrary)).toBe('@acme/shared/src/api/items/get');
    const own = relative(dirname(loader), join(app, 'src', 'api', 'own', 'get.ts'));
    expect(generator.importSource(own)).toBe(`${own.replace(/\.ts$/, '')}`);

    generator.addImportModule(join(toLibrary, 'items', 'get.ts'));
    generator.addImportDefault(join(toLibrary, 'items', 'get.ts'), '_default');
    const lazy = generator.getLazyImport(join(toLibrary, 'items', 'get.ts'));
    expect(lazy).toBe("() => import('@acme/shared/src/api/items/get')");
    const text = await Bun.file(generator.write()).text();
    expect(text.match(/from '@acme\/shared\/src\/api\/items\/get';/g)?.length).toBe(2);
  });
});

describe('a file an exports map hides', () => {
  it('names the package, the files and an exports entry that exposes them, and warns once on stderr', async () => {
    const { library, loader } = workspace({ name: '@acme/shared', exports: { '.': './src/index.ts' } });
    const target = join(library, 'src', 'api', 'items', 'get.ts');
    expect(packageImport(loader, target)).toEqual({ hiddenBy: '@acme/shared', file: './src/api/items/get.ts' });
    write(join(library, 'src', 'api', 'items', 'post.ts'), 'export default 1;\n');

    const generator = new GeneratorHelper(loader);
    const toLibrary = relative(dirname(loader), join(library, 'src', 'api'));
    generator.addImportModule(join(toLibrary, 'items', 'get.ts'));
    generator.addImportModule(join(toLibrary, 'items', 'post.ts'));
    generator.addImportModule(join(toLibrary, 'items', 'get.ts'));
    const [warning, ...others] = generator.unexportedImportWarnings();
    expect(others).toEqual([]);
    expect(warning).toBe(
      'generated loaders import ./src/api/items/get.ts, ./src/api/items/post.ts of @acme/shared by a relative path: ' +
        'its exports map does not expose them, and a tsconfig that sets rootDir refuses such an import (TS6059). ' +
        'Expose them, for example with "./api/items/*": "./src/api/items/*.ts", or remove the exports map of the package.',
    );

    const saved = process.env['PUTNAMI_PREBUILD_CONTEXT'];
    delete process.env['PUTNAMI_PREBUILD_CONTEXT'];
    const stderr = spyOn(process.stderr, 'write').mockImplementation(() => true);
    try {
      generator.write();
      // Another generated module of the same run that imports the same files does not warn again.
      const client = new GeneratorHelper(join(dirname(loader), '.client.gen.ts'));
      client.addImportModule(join(toLibrary, 'items', 'get.ts'));
      client.addImportModule(join(toLibrary, 'items', 'post.ts'));
      client.write();
      expect(stderr.mock.calls.map(([chunk]) => String(chunk))).toEqual([`warning: ${warning}\n`]);
    } finally {
      stderr.mockRestore();
      if (saved !== undefined) process.env['PUTNAMI_PREBUILD_CONTEXT'] = saved;
    }
    expect(await Bun.file(loader).text()).toContain(`from '${toLibrary}/items/get';`);
  });

  it('reports the warning as a warn log event inside a hook, which the hook runners forward', () => {
    const { library, loader } = workspace({ name: '@acme/shared', exports: { '.': './src/index.ts' } });
    const generator = new GeneratorHelper(loader);
    generator.addImportModule(relative(dirname(loader), join(library, 'src', 'app', 'page.tsx')));
    const saved = process.env['PUTNAMI_PREBUILD_CONTEXT'];
    process.env['PUTNAMI_PREBUILD_CONTEXT'] = 'true';
    const stdout = spyOn(process.stdout, 'write').mockImplementation(() => true);
    const stderr = spyOn(process.stderr, 'write').mockImplementation(() => true);
    try {
      generator.write();
      const events = stdout.mock.calls.map(([chunk]) => JSON.parse(String(chunk)));
      expect(events).toEqual([
        expect.objectContaining({
          type: 'log',
          level: 'warn',
          message: expect.stringContaining(
            'import ./src/app/page.tsx of @acme/shared by a relative path: its exports map does not expose them',
          ),
        }),
      ]);
      expect(events[0].message).toContain('"./app/*": "./src/app/*.tsx"');
      expect(stderr).not.toHaveBeenCalled();
    } finally {
      stdout.mockRestore();
      stderr.mockRestore();
      if (saved === undefined) delete process.env['PUTNAMI_PREBUILD_CONTEXT'];
      else process.env['PUTNAMI_PREBUILD_CONTEXT'] = saved;
    }
  });

  it('names each hidden file once across generated modules, with one exports entry per extension', () => {
    const { library, loader } = workspace({ name: '@acme/shared', exports: { '.': './src/index.ts' } });
    write(join(library, 'src', 'app', 'loader.ts'), 'export default 1;\n');
    const toApp = relative(dirname(loader), join(library, 'src', 'app'));
    const saved = process.env['PUTNAMI_PREBUILD_CONTEXT'];
    delete process.env['PUTNAMI_PREBUILD_CONTEXT'];
    const stderr = spyOn(process.stderr, 'write').mockImplementation(() => true);
    try {
      // The server module imports the page and its loader; the client entry, the page alone.
      const server = new GeneratorHelper(loader);
      server.addImportModule(join(toApp, 'page.tsx'));
      server.addImportModule(join(toApp, 'loader.ts'));
      server.write();
      const client = new GeneratorHelper(join(dirname(loader), '.client.gen.tsx'));
      client.addImportModule(join(toApp, 'page.tsx'));
      client.write();
      const warnings = stderr.mock.calls.map(([chunk]) => String(chunk));
      expect(warnings).toHaveLength(1);
      expect(warnings[0]).toContain('import ./src/app/loader.ts, ./src/app/page.tsx of @acme/shared');
      expect(warnings[0]).toContain('"./app/*": "./src/app/*.ts", "./app/tsx/*": "./src/app/*.tsx"');
    } finally {
      stderr.mockRestore();
      if (saved !== undefined) process.env['PUTNAMI_PREBUILD_CONTEXT'] = saved;
    }
  });

  it('warns about nothing for a file it imports by package name or that lies in its own package', () => {
    const { app, library, loader } = workspace();
    const generator = new GeneratorHelper(loader);
    generator.addImportModule(relative(dirname(loader), join(library, 'src', 'api', 'items', 'get.ts')));
    generator.addImportModule(relative(dirname(loader), join(app, 'src', 'api', 'own', 'get.ts')));
    expect(generator.unexportedImportWarnings()).toEqual([]);
  });
});
