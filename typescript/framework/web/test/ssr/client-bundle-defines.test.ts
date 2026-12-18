import { afterAll, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { runClientBuild } from '../../src/ssr/generator/client-build.worker';

// What a production client bundle defines, as `doc/configuration.md` states it: `process.env.NODE_ENV`
// is folded to "production", so a browser library that reads it runs unchanged; any other
// `process.env` read is left as written, and throws in the browser.

const packageRoot = resolve(import.meta.dir, '..', '..');
// Under node_modules, which git ignores: an interrupted run leaves no file in the tree.
const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
mkdirSync(testRoot, { recursive: true });
const workDir = mkdtempSync(join(testRoot, 'client-bundle-defines-'));
const entry = resolve(workDir, 'entry.ts');

/** The text of the entry file of a production client build of `source`. */
async function bundled(source: string): Promise<string> {
  writeFileSync(entry, source);
  const outdir = resolve(workDir, 'out');
  await runClientBuild({
    entrypoint: entry,
    outdir,
    entryNaming: 'entry.[ext]',
    reportPath: resolve(workDir, 'report.json'),
    projectRoot: packageRoot,
  });
  return readFileSync(resolve(outdir, 'entry.js'), 'utf8');
}

describe('client bundle defines', () => {
  afterAll(() => rmSync(workDir, { recursive: true, force: true }));

  it('folds process.env.NODE_ENV to "production"', async () => {
    const text = await bundled('globalThis.mode = process.env.NODE_ENV;\n');

    expect(text).toContain('"production"');
    expect(text).not.toContain('NODE_ENV');
  });

  it('drops the code a library guards with a NODE_ENV check', async () => {
    const text = await bundled(
      "if (process.env.NODE_ENV !== 'production') globalThis.warning = 'development only';\nglobalThis.ready = 1;\n",
    );

    expect(text).not.toContain('development only');
    expect(text).not.toContain('process');
  });

  it('leaves any other process.env read as written, whatever the build environment holds', async () => {
    // PATH is set when the process starts, so a build that inlined the environment would show its value.
    const path = process.env['PATH'] ?? '';
    const text = await bundled('globalThis.flag = process.env.PATH;\n');

    expect(path.length).toBeGreaterThan(0);
    expect(text).toContain('process.env.PATH');
    expect(text).not.toContain(path);
  });
});
