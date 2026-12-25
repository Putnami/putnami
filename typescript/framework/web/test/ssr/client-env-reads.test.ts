import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { type BunMetafile, includedModules } from '../../src/ssr/generator/bundle-modules';
import { runClientBuild } from '../../src/ssr/generator/client-build.worker';
import {
  CLIENT_ENV_DOCS,
  clientEnvReads,
  unguardedEnvReads,
  warnClientEnvReads,
} from '../../src/ssr/generator/client-env-reads';

// A module shared by server and client code that reads `process.env` throws
// `process is not defined` in the browser; the client build names the variable
// and the file before the page fails to hydrate.

const packageRoot = resolve(import.meta.dir, '..', '..');
const dir = resolve(packageRoot, 'test', 'fixtures', `.client-env.${process.pid}`);

/** The reads the production client build of `entry` keeps, as the build reports them. */
async function buildReads(
  source: string,
  modules: Record<string, string> = {},
): Promise<ReturnType<typeof clientEnvReads>> {
  const name = `entry-${Math.random().toString(36).slice(2)}`;
  const entry = resolve(dir, `${name}.ts`);
  for (const [file, text] of Object.entries(modules)) writeFileSync(resolve(dir, file), text);
  writeFileSync(entry, source);
  const outdir = resolve(dir, `out-${name}`);
  const report = await runClientBuild({
    entrypoint: entry,
    outdir,
    entryNaming: 'main.[hash].[ext]',
    reportPath: resolve(dir, `${name}.report.json`),
    projectRoot: packageRoot,
  });
  const code = readdirSync(outdir)
    .filter((file) => file.endsWith('.js'))
    .map((file) => readFileSync(resolve(outdir, file), 'utf8'));
  return clientEnvReads(includedModules(report.metafile as BunMetafile), code, (module) => {
    try {
      return readFileSync(resolve(module), 'utf8');
    } catch {
      return undefined;
    }
  }).map((read) => ({ ...read, file: read.file.slice(read.file.lastIndexOf('/') + 1) }));
}

describe('process.env reads a client bundle keeps', () => {
  beforeAll(() => mkdirSync(dir, { recursive: true }));
  afterAll(() => rmSync(dir, { recursive: true, force: true }));

  it('names each variable other than NODE_ENV that the bundle reads, with its file and line', async () => {
    const reads = await buildReads(
      [
        "export const isDemo = process.env.IS_DEMO === '1';",
        "export const mode = process.env.NODE_ENV === 'production' ? 'prod' : 'dev';",
        "export const runner = process.env['PLAYWRIGHT'];",
      ].join('\n'),
    );

    expect(reads.map(({ variable, line }) => ({ variable, line }))).toEqual([
      { variable: 'IS_DEMO', line: 1 },
      { variable: 'PLAYWRIGHT', line: 3 },
    ]);
    expect(reads[0]?.file).toMatch(/^entry-.*\.ts$/);
  });

  it('reports nothing for NODE_ENV alone or a read guarded by typeof process', async () => {
    const reads = await buildReads(
      [
        "export const dev = process.env.NODE_ENV !== 'production';",
        "export const demo = typeof process !== 'undefined' ? process.env.IS_DEMO : undefined;",
      ].join('\n'),
    );

    expect(reads).toEqual([]);
  });

  it('reports nothing for a read the bundle dropped', async () => {
    const reads = await buildReads("import { shown } from './shared';\nconsole.log(shown);", {
      'shared.ts': [
        'export function serverOnly() {',
        '  return process.env.SECRET;',
        '}',
        'export const shown = 1;',
      ].join('\n'),
    });

    expect(reads).toEqual([]);
  });
});

describe('the warning of the reads', () => {
  /** The hook events `run` writes on stdout. */
  function events(run: () => void): { type?: string; level?: string; message?: string }[] {
    const written: string[] = [];
    const write = process.stdout.write;
    process.stdout.write = ((chunk: string) => {
      written.push(String(chunk));
      return true;
    }) as typeof process.stdout.write;
    try {
      run();
    } finally {
      process.stdout.write = write;
    }
    return written.flatMap((chunk) => chunk.split('\n').filter(Boolean)).map((line) => JSON.parse(line));
  }

  it('is one hook log event that names each variable, its file and the configuration page', () => {
    const emitted = events(() =>
      warnClientEnvReads([
        { variable: 'FOO', file: 'src/app/flags.ts', line: 3, form: 'member' },
        { variable: 'BAR', file: 'src/app/demo.ts', line: 1, form: 'member' },
      ]),
    );

    expect(emitted).toHaveLength(1);
    expect(emitted[0]?.type).toBe('log');
    expect(emitted[0]?.level).toBe('warn');
    const message = emitted[0]?.message ?? '';
    expect(message).toContain('process.env.FOO');
    expect(message).toContain('src/app/flags.ts:3');
    expect(message).toContain('process is not defined');
    expect(message).toContain('src/app/demo.ts');
    expect(message).toContain('process.env.BAR (line 1)');
    expect(message).toContain(`Docs: ${CLIENT_ENV_DOCS}`);
    expect(CLIENT_ENV_DOCS).toBe('https://putnami.dev/docs/frameworks/typescript/configuration#in-client-code');
  });

  it('emits nothing when the bundle keeps no read', () => {
    expect(events(() => warnClientEnvReads([]))).toEqual([]);
  });

  it('skips comments, a block a typeof process test guards, and packages of node_modules', () => {
    const source = [
      '// process.env.A',
      '/* process.env.B',
      '   process.env.C */',
      "if (typeof process !== 'undefined') {",
      '  flags.d = process.env.D;',
      '}',
      'const e = process.env.E;',
    ].join('\n');
    expect(unguardedEnvReads(source)).toEqual([{ variable: 'E', line: 7, form: 'member' }]);
    const reads = clientEnvReads(
      ['node_modules/lib/index.js', 'src/a.ts'],
      ['process.env.FOO'],
      () => 'process.env.FOO',
    );
    expect(reads).toEqual([{ variable: 'FOO', file: 'src/a.ts', line: 1, form: 'member' }]);
  });

  it('reads past a comment marker or a brace inside a string', () => {
    const source = [
      "const url = 'https://api.example.com/' + process.env.API_KEY;",
      'const input = <input accept="image/*" />;',
      "const b = process.env['B'];",
      "if (typeof process !== 'undefined') {",
      "  const links = { home: 'https://example.com/{' };",
      '  flags.c = process.env.C;',
      '}',
      'const d = `${process.env.D}/*`;',
      "const e = '\\'' + process.env.E;",
    ].join('\n');
    expect(unguardedEnvReads(source)).toEqual([
      { variable: 'API_KEY', line: 1, form: 'member' },
      { variable: 'B', line: 3, form: 'member' },
      { variable: 'D', line: 8, form: 'member' },
      { variable: 'E', line: 9, form: 'member' },
    ]);
  });

  it('reads past a regular expression with a quote or a backtick, and an apostrophe in JSX text', () => {
    const source = [
      'const markdown = /[`*_]/g;',
      'const a = process.env.A;',
      "if (typeof process !== 'undefined') {",
      "  items.map((i) => <li>It's {i}</li>);",
      '}',
      'const b = process.env.B;',
      'const half = total / 2 / count;',
      'const c = process.env.C;',
    ].join('\n');
    expect(unguardedEnvReads(source)).toEqual([
      { variable: 'A', line: 2, form: 'member' },
      { variable: 'B', line: 6, form: 'member' },
      { variable: 'C', line: 8, form: 'member' },
    ]);
  });
});

describe('a public setting read in a form the build does not inline', () => {
  it('names the form to write', async () => {
    const { clientEnvMistake } = await import('../../src/ssr/generator/client-env-reads');
    const mistake = clientEnvMistake(
      [{ variable: 'basePath', file: 'src/config.ts', line: 3, form: 'optional' }],
      new Set(['basePath']),
      false,
    );
    expect(mistake?.fix).toBe(
      'basePath is a public setting, which the build inlines where code reads it as process.env.basePath: write the read (line 3) in that form, not as a destructuring of process.env nor as process.env?.basePath.',
    );
    const destructured = clientEnvMistake(
      [{ variable: 'basePath', file: 'src/config.ts', line: 3, form: 'destructuring' }],
      new Set(['basePath']),
      true,
    );
    expect(destructured?.fix).toBe(
      'basePath is a public setting, which the build inlines where code reads it as process.env.basePath: write the read (line 3) in that form, not as a destructuring of process.env.',
    );
    expect(clientEnvMistake([{ variable: 'API_KEY', file: 'src/config.ts', line: 1 }])?.fix).toContain(
      'declare it under putnami.react.public in conf/.env.yaml',
    );
  });
});

describe('the reads a scan finds through ?. and a destructuring', () => {
  it('names each variable a line reads, rest elements aside', async () => {
    const { unguardedEnvReads, bundledEnvVariables } = await import('../../src/ssr/generator/client-env-reads');
    expect(
      unguardedEnvReads("const { basePath, mode: m = '' , ...rest } = process.env;\nconst a = process.env?.API;").map(
        (r) => r.variable,
      ),
    ).toEqual(['basePath', 'mode', 'API']);
    expect([...bundledEnvVariables('var{cloudMode:e}=process.env,t=process.env?.basePath;')]).toEqual([
      'basePath',
      'cloudMode',
    ]);
  });
});

describe('a public setting read as process.env.NAME', () => {
  it('is no mistake, since the build inlines it', async () => {
    const { clientEnvMistake } = await import('../../src/ssr/generator/client-env-reads');
    const publicNames = new Set(['basePath']);
    expect(
      clientEnvMistake([{ variable: 'basePath', file: 'src/links.ts', line: 1, form: 'member' }], publicNames),
    ).toBeUndefined();
  });

  it('nor is process.env?.NAME on a Bun that inlines it, Bun 1.5.0 and later', async () => {
    const { clientEnvMistake, inlinesOptionalReads } = await import('../../src/ssr/generator/client-env-reads');
    const publicNames = new Set(['basePath']);
    const optional = [{ variable: 'basePath', file: 'src/a.ts', line: 2, form: 'optional' as const }];
    expect(clientEnvMistake(optional, publicNames, true)).toBeUndefined();
    expect(clientEnvMistake(optional, publicNames, false)?.file).toBe('src/a.ts');
    expect([inlinesOptionalReads('1.4.5'), inlinesOptionalReads('1.5.0'), inlinesOptionalReads('1.5.1')]).toEqual([
      false,
      true,
      true,
    ]);
  });
});
