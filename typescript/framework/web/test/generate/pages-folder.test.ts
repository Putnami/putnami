/**
 * The generate step and the server read the pages folder from the
 * configuration files alone: with `putnami.react.scanPath: src/pages` in
 * conf/.env.yaml, another folder in package.json#putnami and a third in
 * react(), the generate step writes the route module of src/pages and the
 * server loads it and answers the home page.
 *
 * It runs `bun test` on a copy of the 03-web sample whose pages live in
 * src/pages, so the pages come from the module the generate step writes, as
 * they do in an application.
 */
import { cpSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';

// The run bundles the client and spawns the hooks: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const SPEC = {
  feature: 'typescript/web-application-delivery',
  requirement: 'pages-folder-from-configuration-files',
} as const;
const SAMPLE = resolve(import.meta.dir, '../../../../samples/03-web');

const PAGES_FOLDER_TEST = `import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { react } from '@putnami/web';

let testApp: TestApp | undefined;
afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
});

it('serves the pages of the folder the configuration files name', async () => {
  testApp = await createTestApp({ plugins: [react({ scanPath: 'src/ignored' })] });
  const gen = join(process.cwd(), '.gen');
  expect(existsSync(join(gen, 'src', 'pages', '.react-application.gen.tsx'))).toBe(true);
  expect(existsSync(join(gen, 'src', 'elsewhere'))).toBe(false);
  expect(existsSync(join(gen, 'src', 'ignored'))).toBe(false);

  const res = await testApp.fetch('/');
  expect(res.status).toBe(200);
  expect(await res.text()).toContain('<html');
}, 120_000);
`;

/** The environment of a shell with no Putnami CLI: no PUTNAMI_* variable. */
function bareEnv(): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) env[key] = value;
  }
  return env;
}

describe('the pages folder of a generated web app', () => {
  let project: string;

  beforeEach(() => {
    project = mkdtempSync(join(tmpdir(), 'putnami-pages-folder-'));
    const pkg = JSON.parse(readFileSync(join(SAMPLE, 'package.json'), 'utf8')) as Record<string, unknown>;
    writeFileSync(
      join(project, 'package.json'),
      `${JSON.stringify({ ...pkg, putnami: { react: { scanPath: 'src/elsewhere' } } })}\n`,
    );
    cpSync(join(SAMPLE, 'src'), join(project, 'src'), { recursive: true });
    renameSync(join(project, 'src', 'app'), join(project, 'src', 'pages'));
    symlinkSync(join(SAMPLE, 'node_modules'), join(project, 'node_modules'));
    mkdirSync(join(project, 'conf'));
    writeFileSync(join(project, 'conf', '.env.yaml'), 'putnami:\n  react:\n    scanPath: src/pages\n');
    mkdirSync(join(project, 'test'));
    writeFileSync(join(project, 'test', 'pages-folder.test.ts'), PAGES_FOLDER_TEST);
  });

  afterEach(() => {
    rmSync(project, { recursive: true, force: true });
  });

  specTest(
    'the generate step writes the routes of the configured folder and the server serves them',
    { ...SPEC, check: 'the-generate-step-and-the-server-read-one-pages-folder' },
    () => {
      const run = Bun.spawnSync([process.execPath, 'test'], { cwd: project, env: { ...bareEnv(), PWD: project } });
      const output = run.stderr.toString();
      expect({ exitCode: run.exitCode, output: output.slice(-4000) }).toMatchObject({ exitCode: 0 });
      expect(output).toContain('1 pass');
    },
  );
});
