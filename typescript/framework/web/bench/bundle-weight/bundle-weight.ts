/**
 * Attributes the minified bytes of a hydrate bundle to the source modules
 * they come from.
 *
 * Run:  bun run bench/bundle-weight/bundle-weight.ts [--entry <path>] [--localized true]
 *       (from typescript/framework/web; the 03-web entry needs the sample
 *        built: ./putnamiw build --projects @example/03-web)
 *
 * Without `--entry`, it weighs two hydrate entries:
 *
 *   - minimal — the entry the client generator writes for
 *               test/fixtures/bundle-weight-app: a layout with links, a page
 *               and a page with a loader, with no form, fetcher, island or
 *               locale;
 *   - 03-web  — the generated entry of typescript/samples/03-web.
 *
 * Each build uses the flags of `runClientBuild`
 * (src/ssr/generator/client-build.worker.ts), with external source maps that
 * name the module each minified byte comes from. `--localized true` builds as
 * for an application with locales; by default the build drops the locale
 * code, as for both applications here. The bytes are
 * deterministic for one Bun version; the gzip of a group alone is an
 * estimate, since gzip compresses a group better inside its bundle.
 */

import { gzipSync } from 'bun';
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { join, relative, resolve } from 'node:path';
import { localizedBuildDefine } from '../../src/ssr/generator/localized-build';
import { productionBuildsPlugin } from '../../src/ssr/generator/production-builds';
import { ReactClientGenerator } from '../../src/ssr/generator/react-client.generator';

const packageRoot = resolve(import.meta.dir, '..', '..');
const workDir = resolve(import.meta.dir, '.gen');
const fixtureApp = resolve(packageRoot, 'test', 'fixtures', 'bundle-weight-app', 'app');
const sampleEntry = resolve(
  packageRoot,
  '..',
  '..',
  'samples',
  '03-web',
  '.gen',
  'src',
  'app',
  '.react-client.gen.tsx',
);

interface Chunk {
  file: string;
  raw: number;
  gzip: number;
}

interface Weight {
  chunks: Chunk[];
  /** Minified bytes by source module, as the source maps name it. */
  bySource: Map<string, string[]>;
}

function print(line: string): void {
  process.stdout.write(`${line}\n`);
}

function argument(name: string): string | undefined {
  const index = process.argv.indexOf(`--${name}`);
  return index >= 0 ? process.argv[index + 1] : undefined;
}

/** Writes the entry the client generator writes for the fixture application. */
function minimalEntry(): string {
  const genDir = join(workDir, 'minimal');
  mkdirSync(genDir, { recursive: true });
  // The generator names the project root in its header and clears the dev
  // client under it: keep both inside the bench's own output.
  process.env['PUTNAMI_PROJECT_ROOT'] = genDir;
  const entry = join(genDir, '.react-client.gen.tsx');
  const options = { scannedDir: fixtureApp, relativeGenDir: relative(genDir, fixtureApp) };
  const generator = new ReactClientGenerator(entry, options.relativeGenDir, fixtureApp);
  generator.addLayout('layout.tsx', options);
  generator.addPage('page.tsx', options);
  generator.addPage('posts/page.tsx', options);
  generator.write();
  return entry;
}

const BASE64 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
const BASE64_VALUE = new Map([...BASE64].map((char, index) => [char, index]));

/** The fields of one source map segment, each a base64 VLQ. */
function decodeSegment(segment: string): number[] {
  const fields: number[] = [];
  let shift = 0;
  let value = 0;
  for (const char of segment) {
    const digit = BASE64_VALUE.get(char) ?? 0;
    value += (digit & 31) << shift;
    if (digit & 32) {
      shift += 5;
    } else {
      fields.push(value & 1 ? -(value >>> 1) : value >>> 1);
      value = 0;
      shift = 0;
    }
  }
  return fields;
}

/** Builds `entry` as a client build does, and maps each minified byte to its source. */
async function weigh(name: string, entry: string, localized: boolean): Promise<Weight> {
  const outdir = join(workDir, 'out', name);
  rmSync(outdir, { recursive: true, force: true });
  const result = await Bun.build({
    entrypoints: [entry],
    outdir,
    target: 'browser',
    format: 'esm',
    minify: true,
    define: { 'process.env.NODE_ENV': '"production"', ...localizedBuildDefine(localized) },
    banner: '"use client"',
    splitting: true,
    sourcemap: 'external',
    external: ['bun'],
    conditions: ['browser'],
    plugins: [productionBuildsPlugin()],
    throw: false,
  });
  if (!result.success) {
    throw new AggregateError(result.logs, `the ${name} build failed`);
  }
  const chunks: Chunk[] = [];
  const bySource = new Map<string, string[]>();
  for (const file of readdirSync(outdir).filter((f) => f.endsWith('.js'))) {
    const code = readFileSync(join(outdir, file), 'utf8');
    // The client build writes no source map: the comments that name this one are not shipped.
    const shipped = code.replace(/\n\/\/# (?:debugId|sourceMappingURL)=[^\n]*/g, '');
    chunks.push({ file, raw: Buffer.byteLength(shipped), gzip: gzipSync(Buffer.from(shipped)).length });
    const map = JSON.parse(readFileSync(join(outdir, `${file}.map`), 'utf8')) as {
      sources: string[];
      mappings: string;
    };
    const lines = code.split('\n');
    let source = 0;
    map.mappings.split(';').forEach((lineMappings, lineIndex) => {
      const line = lines[lineIndex] ?? '';
      let column = 0;
      const segments: { column: number; source: number }[] = [];
      for (const segment of lineMappings.split(',')) {
        if (!segment) continue;
        const fields = decodeSegment(segment);
        column += fields[0] ?? 0;
        if (fields.length > 1) source += fields[1] ?? 0;
        segments.push({ column, source: fields.length > 1 ? source : -1 });
      }
      segments.forEach((segment, index) => {
        const end = segments[index + 1]?.column ?? line.length;
        const mapped = segment.source >= 0 ? map.sources[segment.source] : undefined;
        const sourceName = mapped === undefined ? '(unmapped)' : resolve(outdir, mapped);
        const texts = bySource.get(sourceName) ?? [];
        texts.push(line.slice(segment.column, end));
        bySource.set(sourceName, texts);
      });
    });
  }
  return { chunks, bySource };
}

/** The group a source belongs to: a package, a directory of a framework package, or the application. */
function groupOf(source: string): string {
  const nodeModules = source.lastIndexOf('node_modules/');
  if (nodeModules >= 0) {
    const [scope = '', name = ''] = source.slice(nodeModules + 'node_modules/'.length).split('/');
    return scope.startsWith('@') ? `${scope}/${name}` : scope;
  }
  const framework = source.match(/typescript\/framework\/([^/]+)\/src\/([^/]+(?:\/[^/.]+)?)/);
  if (framework) return `@putnami/${framework[1]} ${framework[2]}`;
  return source.startsWith('(') ? source : 'application';
}

function bytes(texts: string[]): { raw: number; gzip: number } {
  const text = texts.join('');
  return { raw: Buffer.byteLength(text), gzip: gzipSync(Buffer.from(text)).length };
}

function report(name: string, weight: Weight): void {
  const raw = weight.chunks.reduce((sum, chunk) => sum + chunk.raw, 0);
  const gzip = weight.chunks.reduce((sum, chunk) => sum + chunk.gzip, 0);
  print(`\n${name}: ${gzip} B gzip, ${raw} B raw, ${weight.chunks.length} chunks`);

  const groups = new Map<string, string[]>();
  for (const [source, texts] of weight.bySource) {
    const group = groupOf(source);
    groups.set(group, [...(groups.get(group) ?? []), ...texts]);
  }
  print('  by group: raw minified bytes, gzip alone');
  const rows = [...groups].map(([group, texts]) => ({ group, ...bytes(texts) })).sort((a, b) => b.raw - a.raw);
  for (const row of rows) {
    print(`  ${String(row.raw).padStart(8)}  ${String(row.gzip).padStart(7)}  ${row.group}`);
  }

  print('  framework modules: raw minified bytes');
  const modules = [...weight.bySource]
    .filter(([source]) => groupOf(source).startsWith('@putnami/'))
    .map(([source, texts]) => ({ source: source.replace(/.*typescript\/framework\//, ''), raw: bytes(texts).raw }))
    .sort((a, b) => b.raw - a.raw);
  for (const row of modules) print(`  ${String(row.raw).padStart(8)}  ${row.source}`);
}

const localized = argument('localized') === 'true';
const entry = argument('entry');
const entries: [string, string][] = entry ? [['entry', resolve(entry)]] : [['minimal', minimalEntry()]];
if (!entry) {
  if (existsSync(sampleEntry)) entries.push(['03-web', sampleEntry]);
  else print('03-web: not built; run ./putnamiw build --projects @example/03-web first');
}
print(`Bun ${Bun.version}, localized ${localized}`);
for (const [name, path] of entries) report(name, await weigh(name, path, localized));
