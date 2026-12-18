import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { resetConfigLoader, runInContext } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import type { HttpRequestContext } from '../../src/http';
import { cookies } from '../../src/session/cookies';

// Each case starts a Bun process.
setDefaultTimeout(60_000);

const feature = 'typescript/authentication-authorization';
const requirement = 'session-secret-from-env';
const PROBE = join(import.meta.dir, 'fixtures', 'session-secret-probe.ts');
const AUTH_SECRET = 'an-auth-secret-of-more-than-32-characters';
const CONF = 'session:\n  cookieSecret: ${AUTH_SECRET}\n';
const ORIGINAL_CONFIG_DATA = process.env.CONFIG_DATA;

let project: string;

beforeEach(() => {
  project = realpathSync(mkdtempSync(join(tmpdir(), 'session-secret-')));
  writeFileSync(join(project, 'package.json'), JSON.stringify({ name: 'session-secret-app' }));
});

afterEach(() => {
  rmSync(project, { recursive: true, force: true });
  if (ORIGINAL_CONFIG_DATA === undefined) delete process.env.CONFIG_DATA;
  else process.env.CONFIG_DATA = ORIGINAL_CONFIG_DATA;
  resetConfigLoader();
});

/** Runs the probe in `project`, with `AUTH_SECRET` set unless `authSecret` is undefined. */
async function probe(authSecret: string | undefined, embedded?: string): Promise<string> {
  const env: Record<string, string | undefined> = { ...process.env, PUTNAMI_PROJECT_ROOT: project, PWD: project };
  delete env['CONFIG_DATA'];
  if (authSecret === undefined) delete env['AUTH_SECRET'];
  else env['AUTH_SECRET'] = authSecret;
  const child = Bun.spawn([process.execPath, PROBE, ...(embedded ? [embedded] : [])], {
    cwd: project,
    env,
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const [out, err, code] = await Promise.all([
    new Response(child.stdout).text(),
    new Response(child.stderr).text(),
    child.exited,
  ]);
  if (code !== 0) throw new Error(`probe exited ${code}: ${err}`);
  return out;
}

/** The session value `cookiePair` holds, read with `AUTH_SECRET` itself as the cookie secret. */
function readWithTheSecret(cookiePair: string): string | undefined {
  process.env.CONFIG_DATA = JSON.stringify({ session: { cookieSecret: AUTH_SECRET } });
  resetConfigLoader();
  const req = new Request('https://app.example.com/profile', { headers: { Cookie: cookiePair } });
  const context = { req, headers: req.headers, url: req.url } as unknown as HttpRequestContext;
  return runInContext(context, () => cookies().get('session')) as string | undefined;
}

describe('a session secret from an environment variable', () => {
  specTest(
    'cookieSecret: ${AUTH_SECRET} encrypts the session from conf/.env.yaml and from its embedded copy',
    { feature, requirement, check: 'a-cookie-secret-reads-its-environment-variable' },
    async () => {
      // As putnami serve and the tests read it: conf/.env.yaml in the project.
      mkdirSync(join(project, 'conf'));
      writeFileSync(join(project, 'conf', '.env.yaml'), CONF);
      const fromDisk = await probe(AUTH_SECRET);
      expect(fromDisk).toStartWith('cookie session=');
      expect(readWithTheSecret(fromDisk.slice('cookie '.length))).toBe('signed-in');

      // As a compiled executable reads it: the embedded copy, with no conf/ beside it.
      rmSync(join(project, 'conf'), { recursive: true });
      const embedded = join(project, 'embedded.yaml');
      writeFileSync(embedded, CONF);
      const fromEmbedded = await probe(AUTH_SECRET, embedded);
      expect(fromEmbedded).toStartWith('cookie session=');
      expect(readWithTheSecret(fromEmbedded.slice('cookie '.length))).toBe('signed-in');
    },
  );

  specTest(
    'an unresolved reference fails the first cookie access and names the variable',
    { feature, requirement, check: 'an-unresolved-cookie-secret-is-refused' },
    async () => {
      mkdirSync(join(project, 'conf'));
      writeFileSync(join(project, 'conf', '.env.yaml'), CONF);
      expect(await probe(undefined)).toBe(
        'error session.cookieSecret is not set: it reads the environment variable AUTH_SECRET, which is not set',
      );

      // An unset secret names the interpolation as one way to set it.
      writeFileSync(join(project, 'conf', '.env.yaml'), 'session:\n  cookieName: session\n');
      expect(await probe(undefined)).toContain('such as cookieSecret: ${AUTH_SECRET}');
    },
  );
});
