/**
 * The entries load where Bun is absent, as under Vitest on Node: each entry is
 * bundled with its dependencies, with every read of a Bun global (`Bun`,
 * `HTMLRewriter`, `import.meta.dir` and its siblings) turned into a read of an
 * absent value, then imported in a process of its own: Bun's, and Node's when
 * one is on the PATH. A Bun API read when a module loads fails the import there
 * as it fails on Node, and a `bun:` module the bundle still imports fails the check.
 */
import { afterAll, expect, setDefaultTimeout } from 'bun:test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';

setDefaultTimeout(60_000);

const packageRoot = join(import.meta.dir, '..');
const outdir = mkdtempSync(join(tmpdir(), 'putnami-application-entries-'));

afterAll(() => rmSync(outdir, { recursive: true, force: true }));

// A Bun-only global, read as absent. `globalThis.Bun` is rewritten after the build: the bundler reads
// a value import from `bun` through it, after `define` applies.
const ABSENT_BUN_GLOBALS: Record<string, string> = {
  Bun: 'undefined',
  HTMLRewriter: 'undefined',
  'import.meta.dir': 'undefined',
  'import.meta.file': 'undefined',
  'import.meta.path': 'undefined',
  'import.meta.main': 'undefined',
};
const BUN_MODULE_IMPORT = /(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)["'](bun(?::[\w-]+)?)["']/g;
const NODE = Bun.which('node');

/** Import `bundle` with the runtime at `runtime`; answers its error, or `''`. */
function importWith(runtime: string, bundle: string): string {
  const script = `try { await import(${JSON.stringify(bundle)}); } catch (e) { console.error(String(e?.message ?? e) || 'import failed'); process.exit(1); } process.exit(0);`;
  const args = runtime === NODE ? [runtime, '--input-type=module', '-e', script] : [runtime, '-e', script];
  const run = Bun.spawnSync(args, { stdout: 'ignore', stderr: 'pipe', timeout: 30_000 });
  if (run.exitCode === 0) return '';
  return `${runtime === NODE ? 'node' : 'bun'} exit ${run.exitCode ?? run.signalCode}: ${run.stderr.toString().trim()}`;
}

/** Bundle the entry at `entry` without Bun and import it in a process of its own; answers its errors, or `''`. */
async function loadWithoutBun(entry: string): Promise<string> {
  const name = entry.replaceAll('/', '-');
  const built = await Bun.build({
    entrypoints: [join(packageRoot, entry)],
    target: 'bun',
    format: 'esm',
    define: ABSENT_BUN_GLOBALS,
    outdir,
    naming: `${name}.mjs`,
  });
  expect(built.success).toBe(true);
  const bundle = join(outdir, `${name}.mjs`);
  const code = (await Bun.file(bundle).text()).replaceAll('globalThis.Bun', 'globalThis.__absentBun');
  await Bun.write(bundle, code);
  const bunModules = [...new Set([...code.matchAll(BUN_MODULE_IMPORT)].map((match) => match[1]))];
  const errors = [
    ...(bunModules.length > 0 ? [`imports ${bunModules.join(', ')}`] : []),
    importWith(process.execPath, bundle),
    ...(NODE ? [importWith(NODE, bundle)] : []),
  ].filter(Boolean);
  return errors.join('; ');
}

specTest(
  'the main, testing, contracts and http-routes entries load without Bun',
  {
    feature: 'typescript/entries-outside-bun',
    requirement: 'bun-apis-bind-on-use',
    check: 'the-application-entries-load-without-bun',
  },
  async () => {
    const entries = ['src/index.ts', 'src/testing/index.ts', 'src/contracts/index.ts', 'src/http-routes/index.ts'];
    const errors: Record<string, string> = {};
    for (const entry of entries) errors[entry] = await loadWithoutBun(entry);
    expect(errors).toEqual(Object.fromEntries(entries.map((entry) => [entry, ''])));
  },
);
