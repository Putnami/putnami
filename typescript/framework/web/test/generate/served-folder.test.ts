/**
 * The generate step, the client build and the server read publicFolder from
 * the configuration files alike: with `putnami.publicFolder: assets` in
 * conf/.env.yaml, and another folder in package.json#putnami, the prerendered
 * home page of the 03-web sample, its scripts and the client budget of the
 * route manifest all come from `.gen/assets`, and the server answers the home
 * page with the prerendered file.
 *
 * It runs `bun test` on a copy of the 03-web sample that holds only its
 * package.json and src/, so the pages come from the module the generate step
 * writes, as they do in an application.
 */
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';

// The run bundles the client and spawns three hooks: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const SPEC = {
  feature: 'typescript/web-application-delivery',
  requirement: 'served-folder-from-configuration-files',
} as const;
const SAMPLE = resolve(import.meta.dir, '../../../../samples/03-web');

const SERVED_FOLDER_TEST = `import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { react } from '@putnami/web';

let testApp: TestApp | undefined;
afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
});

it('serves the prerendered page, its scripts and its budget from the configured folder', async () => {
  testApp = await createTestApp({ plugins: [react()] });
  const gen = join(process.cwd(), '.gen');
  const prerendered = join(gen, 'assets', 'static', 'index.html');
  expect(existsSync(prerendered)).toBe(true);
  expect(existsSync(join(gen, 'elsewhere'))).toBe(false);
  expect(existsSync(join(gen, 'public'))).toBe(false);

  const res = await testApp.fetch('/');
  expect(res.status).toBe(200);
  const html = await res.text();
  expect(html).toBe(readFileSync(prerendered, 'utf8'));

  const scripts = [...html.matchAll(/<script[^>]*\\ssrc="(\\/[^"]+\\.js)"/g)].map((match) => match[1] as string);
  expect(scripts.length).toBeGreaterThan(0);
  for (const script of scripts) {
    expect({ script, status: (await testApp.fetch(script)).status }).toEqual({ script, status: 200 });
  }

  const manifest = JSON.parse(readFileSync(join(gen, 'putnami-web-manifest.json'), 'utf8'));
  expect(manifest.bundles.hydrateBytes).toBeGreaterThan(0);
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

describe('the served folder of a generated web app', () => {
  let project: string;

  beforeEach(() => {
    project = mkdtempSync(join(tmpdir(), 'putnami-served-folder-'));
    const pkg = JSON.parse(readFileSync(join(SAMPLE, 'package.json'), 'utf8')) as Record<string, unknown>;
    writeFileSync(
      join(project, 'package.json'),
      `${JSON.stringify({ ...pkg, putnami: { publicFolder: 'elsewhere' } })}\n`,
    );
    cpSync(join(SAMPLE, 'src'), join(project, 'src'), { recursive: true });
    symlinkSync(join(SAMPLE, 'node_modules'), join(project, 'node_modules'));
    mkdirSync(join(project, 'conf'));
    writeFileSync(join(project, 'conf', '.env.yaml'), 'putnami:\n  publicFolder: assets\n');
    mkdirSync(join(project, 'test'));
    writeFileSync(join(project, 'test', 'served-folder.test.ts'), SERVED_FOLDER_TEST);
  });

  afterEach(() => {
    rmSync(project, { recursive: true, force: true });
  });

  specTest(
    'the prerendered pages, the client scripts and the manifest budget share the configured folder',
    { ...SPEC, check: 'the-prerender-and-the-client-scripts-share-the-served-folder' },
    () => {
      const run = Bun.spawnSync([process.execPath, 'test'], { cwd: project, env: { ...bareEnv(), PWD: project } });
      const output = run.stderr.toString();
      expect({ exitCode: run.exitCode, output: output.slice(-4000) }).toMatchObject({ exitCode: 0 });
      expect(output).toContain('1 pass');
    },
  );
});
