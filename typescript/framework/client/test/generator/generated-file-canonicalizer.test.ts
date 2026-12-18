import { afterEach, describe, expect, test } from 'bun:test';
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  biomeCommand,
  canonicalizeGeneratedFiles,
  resolveBiomeCli,
  resolveBiomeEnvironment,
} from '../../src/generator/generated-file-canonicalizer';
import type { GeneratedFile } from '../../src/generator/ts/ts-generator';

const tempRoots: string[] = [];

function setupProject(files: Record<string, string>): string {
  const root = mkdtempSync(join(tmpdir(), 'clientgen-canonicalizer-'));
  tempRoots.push(root);
  for (const [relativePath, content] of Object.entries(files)) {
    const path = join(root, relativePath);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, content);
  }
  return root;
}

/**
 * A provider-local Biome that answers as Biome 2.5.3 does on stdin: nothing,
 * with exit 0, for a file larger than its files.maxSize, which
 * `--files-max-size` overrides. Otherwise it answers its input unchanged.
 * `emptyPhase` in its configuration makes that phase answer nothing.
 */
function setupFakeBiomeProject(config: Record<string, unknown>): string {
  const root = setupProject({
    'package.json': JSON.stringify({ private: true }),
    'biome.json': JSON.stringify({ root: true, ...config }),
    'node_modules/@biomejs/biome/package.json': JSON.stringify({
      name: '@biomejs/biome',
      version: '99.0.0-skipping-fixture',
      exports: { './bin/biome': './bin/biome' },
    }),
    'node_modules/@biomejs/biome/bin/biome': `
const { readFileSync } = require('node:fs');
const [phase, ...args] = process.argv.slice(2);
const option = (name) => args.find((arg) => arg.startsWith('--' + name + '='))?.slice(name.length + 3);
const config = JSON.parse(readFileSync(option('config-path'), 'utf8'));
const input = readFileSync(0);
const maxSize = Number(option('files-max-size') ?? config.files?.maxSize ?? 1024 * 1024);
if (input.length > maxSize || config.emptyPhase === phase) process.exit(0);
process.stdout.write(input);
`,
  });
  return root;
}

afterEach(() => {
  for (const root of tempRoots.splice(0)) rmSync(root, { recursive: true, force: true });
});

describe('canonicalizeGeneratedFiles', () => {
  test('uses a provider-local Biome package before the one installed beside @putnami/client', () => {
    const root = setupProject({ 'package.json': JSON.stringify({ private: true }) });
    const biomeCli = join(root, 'node_modules/@biomejs/biome/bin/biome');
    mkdirSync(dirname(biomeCli), { recursive: true });
    writeFileSync(
      join(root, 'node_modules/@biomejs/biome/package.json'),
      JSON.stringify({
        name: '@biomejs/biome',
        version: '99.0.0-provider-fixture',
        exports: { './bin/biome': './bin/biome' },
      }),
    );
    writeFileSync(biomeCli, '// provider-local resolver fixture\n');

    expect(resolveBiomeCli(root)).toBe(biomeCli);
  });

  test('@putnami/client declares no third-party runtime dependency, Biome included', () => {
    const manifest = JSON.parse(readFileSync(join(import.meta.dir, '../../package.json'), 'utf8')) as {
      dependencies?: Record<string, string>;
      peerDependencies?: Record<string, string>;
      optionalDependencies?: Record<string, string>;
      bundleDependencies?: string[];
      bundledDependencies?: string[];
    };
    // Package managers install optional dependencies by default, and bundled ones ship inside the tarball.
    const runtime = [
      ...Object.keys({ ...manifest.dependencies, ...manifest.peerDependencies, ...manifest.optionalDependencies }),
      ...(manifest.bundleDependencies ?? []),
      ...(manifest.bundledDependencies ?? []),
    ];
    expect(runtime.filter((name) => !name.startsWith('@putnami/'))).toEqual([]);
  });

  test('requires a project or workspace Biome configuration', () => {
    const root = setupProject({ 'package.json': JSON.stringify({ private: true }) });

    expect(() =>
      canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [{ path: 'src/client.ts', content: 'export {}\n' }]),
    ).toThrow(/^clientgen_format_config_missing:/);
  });

  test('formats with the biome.jsonc the lint reads', () => {
    const root = setupProject({
      'putnami.workspace.json': '{}\n',
      'biome.jsonc': [
        '{',
        '  // the rules of a migrated project, which the lint formats with too',
        '  "root": true,',
        '  "vcs": { "enabled": false },',
        '  "formatter": { "enabled": true, "indentStyle": "tab" },',
        '}',
        '',
      ].join('\n'),
      'clients/ts/package.json': JSON.stringify({ private: true }),
    });

    expect(
      canonicalizeGeneratedFiles(join(root, 'clients/ts'), join(root, 'clients/ts'), [
        { path: 'src/client.ts', content: 'export function a() {\n  return 1;\n}\n' },
      ]),
    ).toEqual([{ path: 'src/client.ts', content: 'export function a() {\n\treturn 1;\n}\n' }]);
  });

  test('maps a positive scheduler budget without overriding an explicit Rayon setting', () => {
    expect(resolveBiomeEnvironment({ PUTNAMI_CPU_BUDGET: '3' })).toEqual({
      PUTNAMI_CPU_BUDGET: '3',
      RAYON_NUM_THREADS: '3',
    });
    expect(resolveBiomeEnvironment({ PUTNAMI_CPU_BUDGET: '3', RAYON_NUM_THREADS: '7' })).toEqual({
      PUTNAMI_CPU_BUDGET: '3',
      RAYON_NUM_THREADS: '7',
    });
    expect(resolveBiomeEnvironment({ PUTNAMI_CPU_BUDGET: '3.5' })).toEqual({ PUTNAMI_CPU_BUDGET: '3.5' });
    expect(resolveBiomeEnvironment({ PUTNAMI_CPU_BUDGET: '0' })).toEqual({ PUTNAMI_CPU_BUDGET: '0' });
  });

  test('does not expose earlier files when a later file cannot be formatted', () => {
    const root = setupProject({
      'biome.json': JSON.stringify({
        root: true,
        vcs: { enabled: false },
        formatter: { enabled: true },
        linter: { enabled: true, rules: { recommended: false } },
      }),
      'clients/ts/src/first.ts': '// existing first\n',
      'clients/ts/src/second.ts': '// existing second\n',
    });

    expect(() =>
      canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [
        { path: 'src/first.ts', content: 'export const first = true;\n' },
        { path: 'src/second.ts', content: 'export const second = ;\n' },
      ]),
    ).toThrow(/^clientgen_format_failed: Biome format failed for src\/second\.ts/);
    expect(readFileSync(join(root, 'clients/ts/src/first.ts'), 'utf8')).toBe('// existing first\n');
    expect(readFileSync(join(root, 'clients/ts/src/second.ts'), 'utf8')).toBe('// existing second\n');
  });

  test("reports Biome's own diagnostic instead of blaming the provider configuration", () => {
    const root = setupProject({
      'biome.json': JSON.stringify({
        root: true,
        vcs: { enabled: false },
        formatter: { enabled: true },
        linter: { enabled: true, rules: { recommended: false } },
      }),
    });

    // A syntax error in emitted bytes is an emitter defect, not a consumer
    // configuration defect, and the message has to be able to say so.
    let thrown: unknown;
    try {
      canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [
        { path: 'src/broken.ts', content: 'export const value = input.query?["x"];\n' },
      ]);
    } catch (error) {
      thrown = error;
    }
    expect(thrown).toBeInstanceOf(Error);
    const message = (thrown as Error).message;
    expect(message).toContain('clientgen_format_failed');
    expect(message).not.toContain('fix the provider Biome configuration');
    // Biome's own summary says the bytes did not parse.
    expect(message).toContain('parsing errors');
    // Its code frame quotes the offending source, and this message is printed by
    // the standalone CLI, so the frame never reaches it.
    expect(message).not.toContain('input.query');
    expect(message.split('\n')).toHaveLength(1);
  });

  specTest(
    'formats a generated file larger than the configured files.maxSize instead of writing it empty',
    {
      feature: 'typescript/service-clients',
      requirement: 'canonical-generated-sources',
      check: 'a-generated-file-past-biomes-max-size-is-never-written-empty',
    },
    () => {
      const root = setupFakeBiomeProject({ files: { maxSize: 64 } });
      const content = `export const payload = '${'x'.repeat(256)}';\n`;

      expect(canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [{ path: 'src/client.ts', content }])).toEqual([
        { path: 'src/client.ts', content },
      ]);
    },
  );

  for (const phase of ['format', 'lint'] as const) {
    test(`refuses an empty Biome ${phase} answer for a non-empty file`, () => {
      const root = setupFakeBiomeProject({ emptyPhase: phase });
      const content = 'export const value = 1;\n';

      expect(() =>
        canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [{ path: 'src/client.ts', content }]),
      ).toThrow(
        new RegExp(
          `^clientgen_format_failed: Biome ${phase} answered an empty file for src/client\\.ts \\(${content.length} bytes, files\\.maxSize ${content.length + 1}\\)$`,
        ),
      );
    });
  }

  test('keeps an empty generated file empty', () => {
    const root = setupFakeBiomeProject({});

    expect(canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [{ path: 'src/index.ts', content: '' }])).toEqual(
      [{ path: 'src/index.ts', content: '' }],
    );
  });

  test('the installed Biome accepts the files.maxSize the emitter passes over a smaller configured one', () => {
    const root = setupProject({
      'package.json': JSON.stringify({ private: true }),
      'biome.json': JSON.stringify({
        root: true,
        vcs: { enabled: false },
        files: { maxSize: 64 },
        formatter: { enabled: true },
        linter: { enabled: true, rules: { recommended: false } },
        javascript: { formatter: { quoteStyle: 'single' } },
      }),
    });
    const lines = Array.from({ length: 8 }, (_, index) => `export const value${index} = "${index}"`);
    const content = `${lines.join('\n')}\n`;
    const formatted = `${lines.map((line) => `${line.replaceAll('"', "'")};`).join('\n')}\n`;

    expect(canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [{ path: 'src/client.ts', content }])).toEqual([
      { path: 'src/client.ts', content: formatted },
    ]);
  });

  test('uses the installed Biome with an empty PATH and input larger than a pipe buffer', () => {
    const root = setupProject({
      'package.json': JSON.stringify({ name: 'provider', private: true }),
      'biome.json': JSON.stringify({
        root: true,
        vcs: { enabled: false },
        formatter: { enabled: true },
        linter: {
          enabled: true,
          rules: { recommended: false, style: { useConsistentArrayType: 'error' } },
        },
        javascript: { formatter: { quoteStyle: 'single' } },
      }),
    });
    const source = `const values: Array<string> = ["one"];\nconst payload = "${'x'.repeat(128 * 1024)}";\n`;
    const originalPath = process.env['PATH'];

    let generated: GeneratedFile[];
    try {
      process.env['PATH'] = '';
      generated = canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), [
        { path: 'src/client.ts', content: source },
      ]);
    } finally {
      if (originalPath === undefined) Reflect.deleteProperty(process.env, 'PATH');
      else process.env['PATH'] = originalPath;
    }

    expect(generated[0].content).toContain("const values: string[] = ['one'];");
    expect(generated[0].content).toContain('x'.repeat(128 * 1024));
    expect(canonicalizeGeneratedFiles(root, join(root, 'clients/ts'), generated)).toEqual(generated);
  });
});

describe('biomeCommand', () => {
  /** A Biome launcher with the native binaries of `platforms` installed beside it, as a package manager lays them out. */
  function installBiome(platforms: Record<string, string>, executable = true): string {
    const root = setupProject({});
    const launcher = join(root, 'node_modules/@biomejs/biome/bin/biome');
    mkdirSync(dirname(launcher), { recursive: true });
    writeFileSync(launcher, '// launcher fixture\n');
    writeFileSync(join(root, 'node_modules/@biomejs/biome/package.json'), JSON.stringify({ name: '@biomejs/biome' }));
    for (const [pkg, file] of Object.entries(platforms)) {
      const binary = join(root, 'node_modules/@biomejs', pkg, file);
      mkdirSync(dirname(binary), { recursive: true });
      writeFileSync(
        join(root, 'node_modules/@biomejs', pkg, 'package.json'),
        JSON.stringify({ name: `@biomejs/${pkg}` }),
      );
      writeFileSync(binary, '');
      chmodSync(binary, executable ? 0o755 : 0o644);
    }
    return launcher;
  }

  const both = { 'cli-linux-x64': 'biome', 'cli-linux-x64-musl': 'biome' };

  test("runs the native binary the launcher would pick, by the host's C library", () => {
    const launcher = installBiome(both);
    const root = launcher.slice(0, launcher.indexOf('/node_modules/'));
    expect(biomeCommand(launcher, 'linux', 'x64', () => false)).toEqual([
      join(root, 'node_modules/@biomejs/cli-linux-x64/biome'),
    ]);
    expect(biomeCommand(launcher, 'linux', 'x64', () => true)).toEqual([
      join(root, 'node_modules/@biomejs/cli-linux-x64-musl/biome'),
    ]);
  });

  specTest(
    'runs the installed Biome whatever BIOME_BINARY names, and the launcher runs without it',
    {
      feature: 'typescript/service-clients',
      requirement: 'the-formatter-ignores-biome-binary',
      check: 'biome-binary-does-not-choose-the-formatter',
    },
    () => {
      const launcher = installBiome(both);
      const root = launcher.slice(0, launcher.indexOf('/node_modules/'));
      const previous = process.env['BIOME_BINARY'];
      process.env['BIOME_BINARY'] = '/opt/biome';
      try {
        expect(biomeCommand(launcher, 'linux', 'x64', () => false)).toEqual([
          join(root, 'node_modules/@biomejs/cli-linux-x64/biome'),
        ]);
        expect(resolveBiomeEnvironment(process.env)['BIOME_BINARY']).toBeUndefined();
        expect(resolveBiomeEnvironment({ BIOME_BINARY: '/opt/biome', PUTNAMI_CPU_BUDGET: '2' })).toEqual({
          PUTNAMI_CPU_BUDGET: '2',
          RAYON_NUM_THREADS: '2',
        });
      } finally {
        if (previous === undefined) delete process.env['BIOME_BINARY'];
        else process.env['BIOME_BINARY'] = previous;
      }
    },
  );

  test('keeps the launcher when the C library cannot be told, or no executable native binary resolves', () => {
    const launcher = installBiome(both);
    const viaLauncher = [process.execPath, launcher];
    expect(biomeCommand(launcher, 'linux', 'riscv64', () => false)).toEqual(viaLauncher);
    expect(biomeCommand(launcher, 'darwin', 'arm64', () => false)).toEqual(viaLauncher);
    expect(biomeCommand(launcher, 'sunos', 'x64', () => false)).toEqual(viaLauncher);
    expect(biomeCommand(launcher, 'linux', 'x64', () => undefined)).toEqual(viaLauncher);
    const notExecutable = installBiome(both, false);
    expect(biomeCommand(notExecutable, 'linux', 'x64', () => false)).toEqual([process.execPath, notExecutable]);
  });
});
