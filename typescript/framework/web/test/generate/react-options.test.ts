/**
 * The options given to react() reach the application that serves the pages:
 * `react({ securityHeaders: false, csrf: false })` sends a page with no CSP
 * and no `_csrf` cookie, while `react()` in the same process keeps both, and
 * `react({ securityHeaders: { contentSecurityPolicy } })` sends that policy
 * with the nonce its page scripts carry.
 *
 * It runs `bun test` on a copy of the 03-web sample that holds only its
 * package.json and src/, so the pages come from the module the generate step
 * writes, as they do in an application, and not from a hand-built one.
 */
import { cpSync, mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';

// The run bundles the client and spawns two hooks: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const SPEC = { feature: 'typescript/web-application-delivery', requirement: 'csrf-and-csp' } as const;
const SAMPLE = resolve(import.meta.dir, '../../../../samples/03-web');

const OPTIONS_TEST = `import { afterEach, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { react } from '@putnami/web';

let testApp: TestApp | undefined;
afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
});

it('react({ securityHeaders: false, csrf: false }) sends no CSP and no _csrf cookie', async () => {
  testApp = await createTestApp({ plugins: [react({ securityHeaders: false, csrf: false })] });
  const res = await testApp.fetch('/');
  expect(res.status).toBe(200);
  expect(res.headers.get('content-security-policy')).toBeNull();
  expect(res.headers.get('x-content-type-options')).toBeNull();
  expect(res.headers.getSetCookie().filter((cookie) => cookie.startsWith('_csrf='))).toEqual([]);
}, 120_000);

it('react({ securityHeaders: { contentSecurityPolicy } }) sends that policy with the nonce of its scripts', async () => {
  const contentSecurityPolicy = "default-src 'self'; script-src 'self' https://cdn.example.com; object-src 'none'";
  testApp = await createTestApp({ plugins: [react({ securityHeaders: { contentSecurityPolicy } })] });
  // /tasks renders per request, so its scripts carry a nonce; / is prerendered.
  const res = await testApp.fetch('/tasks');
  expect(res.status).toBe(200);
  const policy = res.headers.get('content-security-policy') ?? '';
  const nonce = /'nonce-([^']+)'/.exec(policy)?.[1];
  expect(policy).toStartWith("default-src 'self'; script-src 'self' https://cdn.example.com 'nonce-");
  expect(policy).toContain("object-src 'none'");
  const scripts = (await res.text()).match(/<script\\b[^>]*>/g) ?? [];
  expect(scripts.length).toBeGreaterThan(0);
  for (const tag of scripts) expect(tag).toContain(\`nonce="\${nonce}"\`);
}, 120_000);

it('react() sends the CSP and the _csrf cookie', async () => {
  testApp = await createTestApp({ plugins: [react()] });
  const res = await testApp.fetch('/');
  expect(res.status).toBe(200);
  expect(res.headers.get('content-security-policy')).not.toBeNull();
  expect(res.headers.getSetCookie().filter((cookie) => cookie.startsWith('_csrf='))).toHaveLength(1);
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

describe('react() options on a generated web app', () => {
  let project: string;

  beforeEach(() => {
    project = mkdtempSync(join(tmpdir(), 'putnami-react-options-'));
    cpSync(join(SAMPLE, 'package.json'), join(project, 'package.json'));
    cpSync(join(SAMPLE, 'src'), join(project, 'src'), { recursive: true });
    symlinkSync(join(SAMPLE, 'node_modules'), join(project, 'node_modules'));
    mkdirSync(join(project, 'test'));
    writeFileSync(join(project, 'test', 'options.test.ts'), OPTIONS_TEST);
  });

  afterEach(() => {
    rmSync(project, { recursive: true, force: true });
  });

  specTest(
    'the react() options turn off CSRF and the security headers of the generated pages, or set their policy',
    { ...SPEC, check: 'the-react-options-turn-off-csrf-and-security-headers' },
    () => {
      const run = Bun.spawnSync([process.execPath, 'test'], { cwd: project, env: { ...bareEnv(), PWD: project } });
      const output = run.stderr.toString();
      expect({ exitCode: run.exitCode, output: output.slice(-4000) }).toMatchObject({ exitCode: 0 });
      expect(output).toContain('3 pass');
    },
  );
});
