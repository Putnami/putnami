import { afterEach, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { run } from '../src/cli';
import { CreateError, createProject, GITIGNORE, readPinnedVersions, scopedBunfig } from '../src/create';
import { UnpinnedFrameworkPackageError } from '../src/render';
import { STANDALONE_TSCONFIG, TEMPLATES } from '../src/templates';
import { createManifest, pinnedFixture } from './fixtures';

setDefaultTimeout(120_000);

const FEATURE = 'typescript/create-package';

/** The framework packages this package pins, read from its package.json, each at a distinct version. */
const versions = pinnedFixture();

const scratch: string[] = [];
function tempDir(): string {
  const dir = mkdtempSync(join(tmpdir(), 'putnami-create-'));
  scratch.push(dir);
  return dir;
}
afterEach(() => {
  for (const dir of scratch.splice(0)) {
    rmSync(dir, { recursive: true, force: true });
  }
});

interface Manifest {
  name?: string;
  dependencies?: Record<string, string>;
  devDependencies?: Record<string, string>;
}

function readJson(path: string): Manifest {
  return JSON.parse(readFileSync(path, 'utf8')) as Manifest;
}

describe('createProject', () => {
  specTest(
    'catalog specifiers resolve to the pinned versions',
    {
      feature: FEATURE,
      requirement: 'pins-the-framework-it-ships-with',
      check: 'catalog-specifiers-resolve-to-the-pinned-versions',
    },
    () => {
      const cwd = tempDir();
      for (const template of ['server', 'web']) {
        const result = createProject({ directory: template, template, versions, putnamiVersion: '0.6.0', cwd });
        const manifest = readJson(join(result.directory, 'package.json'));
        expect(manifest.name).toBe(template);
        const deps = { ...manifest.dependencies, ...manifest.devDependencies };
        for (const [name, specifier] of Object.entries(deps)) {
          expect(specifier.startsWith('catalog:') || specifier.startsWith('workspace:')).toBe(false);
          if (name.startsWith('@putnami/')) {
            expect(specifier).toBe(versions[name] as string);
          }
        }
        expect(Object.keys(deps).some((name) => name.startsWith('@putnami/'))).toBe(true);
        expect(readFileSync(join(result.directory, '.gitignore'), 'utf8')).toBe(GITIGNORE);
        expect(readFileSync(join(result.directory, 'tsconfig.json'), 'utf8')).toBe(STANDALONE_TSCONFIG);
        expect('extends' in JSON.parse(STANDALONE_TSCONFIG)).toBe(false);
        expect(existsSync(join(result.directory, 'bunfig.toml'))).toBe(false);
        expect(existsSync(join(result.directory, 'putnami.template.json'))).toBe(false);
        expect(result.files.some((file) => file.startsWith('test/') && file.endsWith('.test.ts'))).toBe(true);
      }
    },
  );

  specTest(
    'an unpinned framework package fails the render',
    {
      feature: FEATURE,
      requirement: 'pins-the-framework-it-ships-with',
      check: 'an-unpinned-framework-package-fails-the-render',
    },
    () => {
      const cwd = tempDir();
      const { '@putnami/web': _web, ...withoutWeb } = versions;
      expect(() =>
        createProject({ directory: 'app', template: 'web', versions: withoutWeb, putnamiVersion: '0.6.0', cwd }),
      ).toThrow(UnpinnedFrameworkPackageError);
      const workspacePins = { ...versions, '@putnami/runtime': 'workspace:*' };
      expect(() =>
        createProject({ directory: 'app', template: 'server', versions: workspacePins, putnamiVersion: '0.6.0', cwd }),
      ).toThrow(/@putnami\/runtime/);
      expect(existsSync(join(cwd, 'app'))).toBe(false);
    },
  );

  specTest(
    'a non-empty directory is refused',
    { feature: FEATURE, requirement: 'a-create-never-overwrites', check: 'a-non-empty-directory-is-refused' },
    () => {
      const cwd = tempDir();
      mkdirSync(join(cwd, 'app'));
      writeFileSync(join(cwd, 'app', 'notes.txt'), 'mine');
      expect(() => createProject({ directory: 'app', versions, putnamiVersion: '0.6.0', cwd })).toThrow(CreateError);
      expect(readFileSync(join(cwd, 'app', 'notes.txt'), 'utf8')).toBe('mine');
      expect(existsSync(join(cwd, 'app', 'package.json'))).toBe(false);

      writeFileSync(join(cwd, 'file'), 'x');
      expect(() => createProject({ directory: 'file', versions, putnamiVersion: '0.6.0', cwd })).toThrow(
        /not a directory/,
      );

      mkdirSync(join(cwd, 'empty'));
      expect(createProject({ directory: 'empty', versions, putnamiVersion: '0.6.0', cwd }).files).toContain(
        'package.json',
      );
    },
  );

  specTest(
    'an invalid name is refused',
    { feature: FEATURE, requirement: 'a-create-never-overwrites', check: 'an-invalid-name-is-refused' },
    () => {
      const cwd = tempDir();
      for (const directory of ['My App', 'UPPER', '.hidden']) {
        expect(() => createProject({ directory, versions, putnamiVersion: '0.6.0', cwd })).toThrow(
          /valid npm package name/,
        );
        expect(existsSync(join(cwd, directory))).toBe(false);
      }
      expect(() =>
        createProject({ directory: 'app', template: 'desktop', versions, putnamiVersion: '0.6.0', cwd }),
      ).toThrow(/no template desktop/);
      expect(existsSync(join(cwd, 'app'))).toBe(false);
    },
  );

  specTest(
    'a registry option writes the putnami scope',
    {
      feature: FEATURE,
      requirement: 'a-registry-scopes-the-framework-packages',
      check: 'a-registry-option-writes-the-putnami-scope',
    },
    () => {
      const cwd = tempDir();
      const registry = 'https://npm.putnami.dev';
      const result = createProject({
        directory: 'app',
        template: 'server',
        versions,
        putnamiVersion: '0.6.0',
        registry,
        cwd,
      });
      const bunfig = readFileSync(join(result.directory, 'bunfig.toml'), 'utf8');
      expect(bunfig).toBe(scopedBunfig(registry));
      expect(Bun.TOML.parse(bunfig)).toEqual({ install: { scopes: { '@putnami': `${registry}/` } } });

      // A URL may hold characters a TOML string must escape, or that the URL
      // normalizes: the file always parses to the normalized href.
      for (const [given, href] of [
        ['https://npm.example\\dev', 'https://npm.example/dev'],
        ['https://x.dev/"a"', 'https://x.dev/%22a%22'],
        ['http://localhost:4873/path/', 'http://localhost:4873/path/'],
      ] as const) {
        expect(Bun.TOML.parse(scopedBunfig(given))).toEqual({ install: { scopes: { '@putnami': href } } });
      }

      for (const bad of [
        'npm.putnami.dev',
        'ftp://npm.putnami.dev',
        'not a url',
        'https://user:secret@npm.example.dev',
        'https://token@npm.example.dev',
      ]) {
        expect(() =>
          createProject({ directory: 'other', versions, putnamiVersion: '0.6.0', registry: bad, cwd }),
        ).toThrow(CreateError);
      }
      expect(existsSync(join(cwd, 'other'))).toBe(false);
    },
  );
});

describe('the pins the package declares', () => {
  specTest(
    'every framework package a template names is an optional workspace peer',
    {
      feature: FEATURE,
      requirement: 'pins-the-framework-it-ships-with',
      check: 'every-template-framework-package-is-pinned',
    },
    () => {
      const manifest = createManifest();
      const named = new Set<string>();
      for (const template of Object.values(TEMPLATES)) {
        const rendered = JSON.parse(template.files['package.json.template'] ?? '{}') as Manifest;
        for (const name of Object.keys({ ...rendered.dependencies, ...rendered.devDependencies })) {
          if (name.startsWith('@putnami/')) {
            named.add(name);
          }
        }
      }
      expect(named.size).toBeGreaterThan(0);
      for (const name of named) {
        expect({
          name,
          specifier: manifest.peerDependencies[name],
          optional: manifest.peerDependenciesMeta[name]?.optional,
        }).toEqual({
          name,
          specifier: 'workspace:*',
          optional: true,
        });
      }
      // A pin no template names would republish this package for nothing.
      expect(Object.keys(manifest.peerDependencies).sort()).toEqual([...named].sort());
    },
  );
});

describe('readPinnedVersions', () => {
  test('reads the nearest package.json of @putnami/create', () => {
    const root = tempDir();
    writeFileSync(
      join(root, 'package.json'),
      JSON.stringify({ name: '@putnami/create', version: '0.6.0', peerDependencies: versions }),
    );
    mkdirSync(join(root, 'bin'));
    writeFileSync(join(root, 'bin', 'package.json'), JSON.stringify({ name: 'other' }));
    expect(readPinnedVersions(join(root, 'bin'))).toEqual({ version: '0.6.0', versions });
  });

  test('fails when no package.json of @putnami/create holds the directory', () => {
    expect(() => readPinnedVersions(tempDir())).toThrow(/@putnami\/create/);
  });

  test('reads this package in the workspace, where the pins are workspace selectors', () => {
    expect(readPinnedVersions().versions['@putnami/application']).toBe('workspace:*');
  });
});

describe('run', () => {
  function io(cwd: string) {
    const out: string[] = [];
    const err: string[] = [];
    return { io: { out: (l: string) => out.push(l), err: (l: string) => err.push(l), cwd }, out, err };
  }
  const pinned = () => ({ version: '0.6.0', versions: { ...versions } });

  test('creates the project the arguments name and prints the next commands', () => {
    const cwd = tempDir();
    const { io: cli, out } = io(cwd);
    expect(run(['app', '--template=server', '--registry', 'https://npm.putnami.dev'], cli, pinned)).toBe(0);
    expect(out.join('\n')).toContain('Created app from typescript-server in app');
    expect(out.join('\n')).toContain('bun dev');
    expect(existsSync(join(cwd, 'app', 'src', 'api', 'get.ts'))).toBe(true);
    expect(existsSync(join(cwd, 'app', 'bunfig.toml'))).toBe(true);
  });

  test('prints the help', () => {
    const { io: cli, out } = io(tempDir());
    expect(run(['--help'], cli, pinned)).toBe(0);
    expect(out.join('\n')).toContain('--template <name>');
  });

  test('a usage error exits 2 and a refused create exits 1', () => {
    const cwd = tempDir();
    const cases: [string[], number, RegExp][] = [
      [[], 2, /name the directory/],
      [['app', '--color'], 2, /unknown option --color/],
      [['app', 'other'], 2, /unexpected argument other/],
      [['app', '--template'], 2, /--template needs a value/],
      [['app', '-t', 'desktop'], 1, /no template desktop/],
    ];
    for (const [args, code, message] of cases) {
      const { io: cli, err } = io(cwd);
      expect(run(args, cli, pinned)).toBe(code);
      expect(err.join('\n')).toMatch(message);
    }
    const { io: cli, err } = io(cwd);
    expect(run(['app'], cli, () => ({ version: '0.0.0', versions: {} }))).toBe(1);
    expect(err.join('\n')).toContain('pins no version');
  });
});
