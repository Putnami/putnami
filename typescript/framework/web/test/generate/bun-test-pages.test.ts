/**
 * `bun test` alone, with no Putnami CLI and no workspace, serves the pages of
 * a web app: createTestApp sees that react() reads a generated route module
 * that is missing, and runs the generate step in process before the build.
 *
 * It runs on a copy of the 03-web sample that holds only its package.json and
 * src/, and lives here because it runs this package's hook: this project's
 * cache key covers the web sources and the sample files it reads.
 */
import { cpSync, existsSync, mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, setDefaultTimeout } from 'bun:test';

// The run bundles the client and spawns three hooks: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const SAMPLE = resolve(import.meta.dir, '../../../../samples/03-web');

const PAGES_TEST = `import { afterAll, beforeAll, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { react } from '@putnami/web';

let testApp: TestApp;
beforeAll(async () => {
  testApp = await createTestApp({ plugins: [react()] });
}, 120_000);
afterAll(async () => {
  await testApp?.stop();
});

it('renders the home page', async () => {
  const res = await testApp.fetch('/');
  expect(res.status).toBe(200);
  expect(res.headers.get('content-type')).toContain('text/html');
});
`;

/** The environment of a shell with no Putnami CLI: no PUTNAMI_* variable. */
function bareEnv(): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) env[key] = value;
  }
  return env;
}

describe('bun test on a web app without the Putnami CLI', () => {
  let project: string;

  beforeEach(() => {
    project = mkdtempSync(join(tmpdir(), 'putnami-bun-test-web-'));
    cpSync(join(SAMPLE, 'package.json'), join(project, 'package.json'));
    cpSync(join(SAMPLE, 'src'), join(project, 'src'), { recursive: true });
    symlinkSync(join(SAMPLE, 'node_modules'), join(project, 'node_modules'));
    mkdirSync(join(project, 'test'));
    writeFileSync(join(project, 'test', 'pages.test.ts'), PAGES_TEST);
  });

  afterEach(() => {
    rmSync(project, { recursive: true, force: true });
  });

  it('generates the pages in process, then reuses them while the sources hold', () => {
    const run = () => Bun.spawnSync([process.execPath, 'test'], { cwd: project, env: { ...bareEnv(), PWD: project } });

    const first = run();
    expect({ exitCode: first.exitCode, output: first.stderr.toString().slice(-4000) }).toMatchObject({ exitCode: 0 });
    expect(existsSync(join(project, '.gen', 'src', 'app', '.react-application.gen.tsx'))).toBe(true);
    expect(existsSync(join(project, '.gen', '.test-generate.json'))).toBe(true);

    // Fresh outputs: the second run generates nothing, so it leaves no new bundle manifest.
    rmSync(join(project, '.gen', 'putnami-web-manifest.json'));
    const second = run();
    expect(second.exitCode).toBe(0);
    expect(existsSync(join(project, '.gen', 'putnami-web-manifest.json'))).toBe(false);
  });
});
