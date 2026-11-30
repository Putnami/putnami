/**
 * The bundled serve entry putnami-build writes: the bytes `putnami build`
 * writes for the same inputs. The corpus is the one the TypeScript
 * extension's Go writer replays (internal/build/bundled_serve_parity_test.go).
 */
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import {
  CONFIG_DEFINITIONS_PATH,
  readConfigDefinitionPaths,
  removeConfigDefinitionPaths,
  writeConfigDefinitionPaths,
} from '../../src/build/config-definitions';
import {
  activationFromGenerate,
  embeddedConfigFiles,
  isImportableServerLoader,
  projectServeEntry,
  writeBundledServe,
} from '../../src/build/bundled-serve';

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'build-runner' } as const;

interface CorpusCase {
  name: string;
  files: Record<string, string | { base64: string }>;
  loaders: { key: string; path: string }[];
  configPaths: string[];
  expect: Record<string, string> | null;
}

const corpus = JSON.parse(readFileSync(join(import.meta.dir, '../fixtures/bundled-serve-parity.json'), 'utf8')) as {
  cases: CorpusCase[];
};

function writeFiles(project: string, files: Record<string, string | { base64: string }>): void {
  for (const [rel, content] of Object.entries(files)) {
    mkdirSync(dirname(join(project, rel)), { recursive: true });
    writeFileSync(join(project, rel), typeof content === 'string' ? content : Buffer.from(content.base64, 'base64'));
  }
}

describe('bundled serve entry', () => {
  let project: string;

  beforeEach(() => {
    project = mkdtempSync(join(tmpdir(), 'putnami-bundled-serve-'));
  });

  afterEach(() => {
    rmSync(project, { recursive: true, force: true });
  });

  specTest(
    'writes the bytes of the CLI writer for every corpus case',
    { ...SPEC, check: 'the-bundled-entry-matches-the-cli-entry' },
    () => {
      expect(corpus.cases.length).toBeGreaterThan(0);
      for (const c of corpus.cases) {
        const dir = join(project, String(corpus.cases.indexOf(c)));
        writeFiles(dir, c.files);
        const entry = writeBundledServe(dir, {
          loaders: c.loaders.map((loader) => ({ key: loader.key, path: join(dir, loader.path) })),
          configPaths: c.configPaths,
        });
        if (c.expect === null) {
          expect(entry).toBeUndefined();
          continue;
        }
        expect(entry).toBe(join(dir, '.gen/src/serve.bundled.ts'));
        for (const [name, want] of Object.entries(c.expect)) {
          expect(readFileSync(join(dir, '.gen/src', name), 'utf8')).toBe(want);
        }
      }
    },
  );

  it('quotes every specifier and key as a JavaScript literal that reads back the same text', () => {
    const escapes = corpus.cases.find((c) => c.name.startsWith('escapes'));
    const loaders = escapes?.expect?.['serve.bundled.loaders.ts'] ?? '';
    const literals = [...loaders.matchAll(/(?:from |registerModuleLoader\()("(?:[^"\\]|\\.)*")/g)].map((match) =>
      // biome-ignore lint/security/noGlobalEval: the corpus literal is the subject of the test
      (0, eval)(match[1] as string),
    );
    expect(literals).toContain('./new\u2FFC/\u{1FAE9}.gen');
    expect(literals).toContain('./\u{1F600}/q"uote/d.gen');
    expect(literals).toContain('odd\u0001-loader');
    expect(literals).toContain('line\u2028-loader');
    expect(literals).toContain('unicode\u2FFC\u{1FAE9}-loader');
    // The quoted lines hold nothing but printable ASCII; the config list is JSON, as Go encodes it.
    const quoted = loaders
      .split('\n')
      .filter((line) => line.startsWith('import') || line.startsWith('registerModuleLoader'));
    expect(quoted.every((line) => /^[\x20-\x7e]*$/.test(line))).toBe(true);
  });

  it('finds the serve entry the ./serve export names, else src/serve.ts', () => {
    writeFiles(project, {
      'package.json': JSON.stringify({ exports: { './serve': { bun: './src/start.ts' } } }),
      'src/start.ts': '',
    });
    expect(projectServeEntry(project)).toBe('src/start.ts');
    writeFiles(project, { 'package.json': JSON.stringify({ exports: { './serve': './lib/serve.js' } }) });
    expect(projectServeEntry(project)).toBe('');
    writeFiles(project, { 'src/serve.ts': '' });
    expect(projectServeEntry(project)).toBe('src/serve.ts');
    writeFiles(project, { 'package.json': '{ not json' });
    expect(projectServeEntry(project)).toBe('src/serve.ts');
  });

  it('embeds no machine-local config and no secrets', () => {
    writeFiles(project, {
      'conf/.env.yaml': '',
      'conf/.env.staging.yaml': '',
      'conf/.env.local.yaml': '',
      'conf/.env.prod.yaml': '',
      'conf/.env..yaml': '',
      'conf/.secrets.staging.yaml': '',
    });
    mkdirSync(join(project, 'conf', '.env.dir.yaml'));
    expect([...embeddedConfigFiles(project).keys()].sort()).toEqual(['', 'staging']);
  });

  it('activates the server loaders the generate step exported, and asserts no config definition without a file', () => {
    const activation = activationFromGenerate(project, {
      'api-loader': join(project, '.gen/src/api/.api.gen.ts'),
      'react-client-loader': '.gen/src/app/.react-client.gen.tsx',
      'react-loader': '.gen/src/app/.react-application.gen.tsx',
      'schema-loader': '.gen/schema/openapi.json',
      'version-info': '.gen/version.json',
    });
    expect(activation).toEqual({
      loaders: [
        { key: 'api-loader', path: join(project, '.gen/src/api/.api.gen.ts') },
        { key: 'react-loader', path: join(project, '.gen/src/app/.react-application.gen.tsx') },
      ],
      configPaths: [],
    });
  });

  it('asserts the config definitions the generate step wrote, and refuses a malformed file', () => {
    writeConfigDefinitionPaths(project, ['b.path', 'a.path', 'b.path']);
    expect(readFileSync(join(project, CONFIG_DEFINITIONS_PATH), 'utf8')).toBe('[\n  "a.path",\n  "b.path"\n]\n');
    expect(activationFromGenerate(project, {}).configPaths).toEqual(['a.path', 'b.path']);
    for (const text of ['{', '{"a":1}', '[""]', '[1]']) {
      writeFileSync(join(project, CONFIG_DEFINITIONS_PATH), text);
      expect(() => readConfigDefinitionPaths(project)).toThrow(/invalid config definitions/);
    }
    removeConfigDefinitionPaths(project);
    expect(readConfigDefinitionPaths(project)).toEqual([]);
  });

  it('treats only a non-client *-loader module as a server loader', () => {
    expect(isImportableServerLoader('api-loader', 'x.MTS')).toBe(true);
    expect(isImportableServerLoader('react-client-loader', 'x.tsx')).toBe(false);
    expect(isImportableServerLoader('api-loader', 'x')).toBe(false);
    expect(isImportableServerLoader('loader-info', 'x.ts')).toBe(false);
  });
});
