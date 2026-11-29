import { afterAll, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

/**
 * The `.returns()` check is a development aid: a served request pays nothing
 * for it in production.
 *
 * The check reads `NODE_ENV` once, when the module loads, so each case runs
 * in its own process, with the environment set before the import: the same
 * endpoint, whose handler answers outside its declared schema, warns in
 * development and stays silent in production.
 */
const packageRoot = join(import.meta.dir, '..', '..', '..');
// Under the ignored node_modules: a folder beside the sources joins the package's source binding while it exists.
const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
mkdirSync(testRoot, { recursive: true });
const probeDir = mkdtempSync(join(testRoot, 'returns-check-'));
const probe = join(probeDir, 'probe.ts');
writeFileSync(
  probe,
  `import { endpoint } from ${JSON.stringify(join(packageRoot, 'src', 'index.ts'))};
import { buildHttpEndpointHandler } from ${JSON.stringify(join(packageRoot, 'src', 'api', 'route', 'endpoint-helpers.ts'))};
const def = endpoint().returns({ id: Number }).handle(() => ({ id: 'not a number' }));
const result = await buildHttpEndpointHandler(def as never)({ route: '/probe' } as never);
console.log('ANSWERED ' + JSON.stringify(result));
`,
);

afterAll(() => rmSync(probeDir, { recursive: true, force: true }));

function serve(nodeEnv: string): string {
  const env: Record<string, string | undefined> = { ...process.env, NODE_ENV: nodeEnv };
  const run = Bun.spawnSync([process.execPath, probe], {
    cwd: packageRoot,
    env,
    stdout: 'pipe',
    stderr: 'pipe',
    timeout: 30_000,
  });
  const output = run.stdout.toString() + run.stderr.toString();
  if (run.exitCode !== 0) throw new Error(`the probe failed:\n${output}`);
  expect(output).toContain('ANSWERED {"id":"not a number"}');
  return output;
}

describe('the .returns() check', () => {
  it('warns on an answer outside its schema in development', () => {
    expect(serve('development')).toContain('[response-validation] /probe');
  });

  it('does not run in production', () => {
    expect(serve('production')).not.toContain('[response-validation]');
  });
});
