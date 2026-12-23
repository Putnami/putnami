import { afterEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import type { Module } from '../../src/application/module';
import { createTestApp, type TestApp } from '../../src/testing';

// The fixtures import the framework sources by path, so their modules and the
// test's share one copy of @putnami/application.
const APPLICATION_INDEX = resolve(import.meta.dir, '../../src/index.ts');

const check = (name: string) => ({
  feature: 'typescript/module-composition',
  requirement: 'test-app-adds-required-modules',
  check: name,
});

let testApp: TestApp | undefined;
let workspace: string | undefined;
const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];

afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
  if (originalProjectRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
  else process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
  if (workspace) rmSync(workspace, { recursive: true, force: true });
  workspace = undefined;
});

/**
 * A workspace of domain libraries, linked as a workspace links its members:
 * identity <- profiles <- bookmarks, and an unrelated library bookmarks also
 * depends on. Returns the bookmarks project directory.
 */
function domainWorkspace(): string {
  workspace = mkdtempSync(join(tmpdir(), 'putnami-test-app-required-'));
  const member = (name: string, deps: string[], source: string): string => {
    const dir = join(workspace as string, name);
    mkdirSync(join(dir, 'src'), { recursive: true });
    writeFileSync(
      join(dir, 'package.json'),
      JSON.stringify({
        name,
        main: 'src/index.ts',
        dependencies: Object.fromEntries(deps.map((dep) => [dep, 'workspace:*'])),
      }),
    );
    writeFileSync(
      join(dir, 'src', 'index.ts'),
      `import { module } from ${JSON.stringify(APPLICATION_INDEX)};\n${source}`,
    );
    return dir;
  };
  member(
    'identity',
    [],
    "export class Users { readonly kind = 'users'; }\nexport const identityModule = () => module('identity').provide(Users);",
  );
  member(
    'profiles',
    ['identity'],
    "import { Users } from 'identity';\n" +
      'export class Profiles { constructor(readonly users: Users) {} }\n' +
      "export const profilesModule = () => module('profiles').require(Users).provide(Profiles, { deps: [Users] });",
  );
  member(
    'unrelated',
    [],
    "export class Other {}\nexport const unrelatedModule = () => module('unrelated').provide(Other);",
  );
  const bookmarks = member(
    'bookmarks',
    ['profiles', 'unrelated'],
    "import { Profiles } from 'profiles';\nimport { Users } from 'identity';\n" +
      'export class Bookmarks { constructor(readonly profiles: Profiles, readonly users: Users) {} }\n' +
      "export const bookmarksModule = () => module('bookmarks').require(Profiles).require(Users)" +
      '.provide(Bookmarks, { deps: [Profiles, Users] });',
  );
  mkdirSync(join(workspace, 'node_modules'));
  for (const name of ['identity', 'profiles', 'unrelated']) {
    symlinkSync(join(workspace, name), join(workspace, 'node_modules', name));
  }
  process.env['PUTNAMI_PROJECT_ROOT'] = bookmarks;
  return bookmarks;
}

async function bookmarksModule(project: string): Promise<Module> {
  const loaded = (await import(join(project, 'src', 'index.ts'))) as { bookmarksModule: () => Module };
  return loaded.bookmarksModule();
}

describe('createTestApp({ modules })', () => {
  specTest(
    'starts a module with the dependency modules it requires, transitively',
    check('a-test-module-starts-with-the-dependency-modules-it-requires'),
    async () => {
      const project = domainWorkspace();
      testApp = await createTestApp({ modules: [await bookmarksModule(project)], generate: false });

      const names = testApp.app.collectModules().map((module) => module.name);
      expect(names.sort()).toEqual(['bookmarks', 'identity', 'profiles']);
      const { Bookmarks } = (await import(join(project, 'src', 'index.ts'))) as {
        Bookmarks: new (...args: any[]) => { profiles: { users: unknown }; users: unknown };
      };
      const bookmarks = testApp.app.context.get(Bookmarks);
      expect(bookmarks.profiles.users).toBe(bookmarks.users);
    },
  );

  specTest(
    'adds a module two requirements reach once, and none for what the application provides',
    check('a-module-two-requirements-reach-is-added-once'),
    async () => {
      const project = domainWorkspace();
      const { identityModule } = (await import(join(workspace as string, 'identity', 'src', 'index.ts'))) as {
        identityModule: () => Module;
      };
      // The test composes identity itself: only profiles is added.
      testApp = await createTestApp({
        plugins: [identityModule()],
        modules: [await bookmarksModule(project)],
        generate: false,
      });
      const names = testApp.app.collectModules().map((module) => module.name);
      expect(names.sort()).toEqual(['bookmarks', 'identity', 'profiles']);
    },
  );
});

describe('createTestApp({ modules }) with a dependency that cannot load', () => {
  specTest(
    'names the dependency and the import that fails beside the unmet requirement',
    check('a-dependency-that-cannot-load-is-named'),
    async () => {
      const project = domainWorkspace();
      const { bookmarksModule: build } = (await import(join(project, 'src', 'index.ts'))) as {
        bookmarksModule: () => Module;
      };
      // Its copy under another path loads afresh, and imports a package it does not declare.
      const root = workspace as string;
      const moved = join(root, 'profiles-moved');
      mkdirSync(join(moved, 'src'), { recursive: true });
      writeFileSync(join(moved, 'package.json'), JSON.stringify({ name: 'profiles', main: 'src/index.ts' }));
      writeFileSync(join(moved, 'src', 'index.ts'), "import 'ledger';\n");
      rmSync(join(root, 'node_modules', 'profiles'));
      symlinkSync(moved, join(root, 'node_modules', 'profiles'));

      const failure = await createTestApp({ modules: [build()], generate: false }).then(
        async (started) => {
          testApp = started;
          return undefined;
        },
        (error: Error) => error,
      );
      expect(failure?.message).toContain('Profiles');
      expect(failure?.message).toContain(
        "  - profiles: 'ledger', imported by src/index.ts, is not a dependency of profiles: run `putnami deps add ledger --projects profiles`",
      );
    },
  );
});

describe('requiredWorkspaceModules', () => {
  it('fails on a requirement two dependency modules provide, naming both, and skips what none provides', async () => {
    const { requiredWorkspaceModules } = await import('../../src/application/required-modules');
    const { module } = await import('../../src/application/module');
    const root = mkdtempSync(join(tmpdir(), 'putnami-required-ambiguous-'));
    workspace = root;
    const tokenFile = join(root, 'token.ts');
    writeFileSync(tokenFile, 'export class Users {}\nexport class Clock {}\n');
    const member = (name: string, pkg: Record<string, unknown>, file: string, source: string): void => {
      mkdirSync(join(root, name, 'lib'), { recursive: true });
      writeFileSync(join(root, name, 'package.json'), JSON.stringify({ name, ...pkg }));
      writeFileSync(join(root, name, file), source);
    };
    const provider = (name: string) =>
      `import { module } from ${JSON.stringify(APPLICATION_INDEX)};\nimport { Users } from ${JSON.stringify(tokenFile)};\n` +
      `export const ${name}Module = module('${name}').provide(Users);`;
    // One entry from a conditions exports map, one from a plain exports string.
    member('accounts', { exports: { '.': { bun: './lib/entry.ts' } } }, 'lib/entry.ts', provider('accounts'));
    member('identity', { exports: './lib/entry.ts' }, 'lib/entry.ts', provider('identity'));
    member('broken', { main: 'lib/entry.ts' }, 'lib/entry.ts', "throw new Error('cannot load');");
    member(
      'app',
      {
        dependencies: { accounts: 'workspace:*', identity: 'workspace:*', broken: 'workspace:*', zod: '^3' },
      },
      'lib/entry.ts',
      '',
    );
    mkdirSync(join(root, 'node_modules'));
    for (const name of ['accounts', 'identity', 'broken']) {
      symlinkSync(join(root, name), join(root, 'node_modules', name));
    }
    const { Users, Clock } = (await import(tokenFile)) as { Users: new () => object; Clock: new () => object };

    await expect(requiredWorkspaceModules([module('clock-user').require(Clock)], join(root, 'app'))).resolves.toEqual(
      [],
    );
    await expect(requiredWorkspaceModules([module('profiles').require(Users)], join(root, 'app'))).rejects.toThrow(
      "Users is provided by module 'accounts' of accounts and module 'identity' of identity",
    );
  });
});
