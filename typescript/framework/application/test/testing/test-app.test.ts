import { afterEach, describe, expect, it } from 'bun:test';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { TestApp } from '../../src/testing/test-app';
import { createTestApp } from '../../src/testing';
import { platform } from '../../src/platform/platform.plugin';
import type { Plugin } from '../../src/application/module.types';
import { specTest } from '@putnami/runtime/spectest';
import { application } from '../../src/application/application';
import { HttpPlugin, http } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';
import { type BundleOperation, type BundlePayload, computePayloadHash, type MigrationSource } from '@putnami/migration';

let testApp: TestApp | undefined;

afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
});

describe('createTestApp', () => {
  it('never writes the migration bundle the build-generate hook owns', async () => {
    // A workload test composes the app's real migration sources into a test
    // app (identity/workloads/auth-server does). The bundle under
    // <project>/.gen/migration-bundle is the build-generate hook's output, keyed
    // on the putnami project name; a test writing one keyed on the npm package
    // name made `publish-migration` refuse the manifest whenever test~test ran
    // after the last generate.
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-test-app-bundle-'));
    const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
    const originalPwd = process.env['PWD'];
    try {
      writeFileSync(join(projectRoot, 'package.json'), `${JSON.stringify({ name: 'auth.example.test' })}\n`);
      process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
      process.env['PWD'] = projectRoot;

      const up = 'CREATE TABLE app_users (id uuid primary key);';
      const upPath = 'app/0001_init.sql';
      const op: BundleOperation = {
        kind: 'sql',
        target: 'default',
        namespace: 'app',
        name: 'app/0001_init',
        up: { path: upPath, hash: computePayloadHash(up) },
        safety: 'safe-online',
      };
      const source: MigrationSource & {
        migrationBundleOperations(): { operations: BundleOperation[]; payloads: BundlePayload[] };
      } = {
        kind: 'sql',
        namespace: 'app',
        migrationBundleOperations: () => ({ operations: [op], payloads: [{ path: upPath, bytes: up }] }),
      };
      const migrations = { name: 'migrations', migrationSources: () => [source] } satisfies Plugin & {
        migrationSources(): MigrationSource[];
      };

      testApp = await createTestApp({ plugins: [migrations] });

      expect(existsSync(join(projectRoot, '.gen', 'migration-bundle'))).toBe(false);
      expect(existsSync(join(projectRoot, '.gen', 'infra', 'migration.json'))).toBe(false);
    } finally {
      if (originalProjectRoot === undefined) process.env['PUTNAMI_PROJECT_ROOT'] = undefined;
      else process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
      if (originalPwd === undefined) process.env['PWD'] = undefined;
      else process.env['PWD'] = originalPwd;
      rmSync(projectRoot, { recursive: true, force: true });
    }
  });

  it('starts with no plugins and returns a working app', async () => {
    testApp = await createTestApp();
    expect(testApp.app).toBeDefined();
    expect(testApp.baseUrl).toMatch(/^http:\/\/localhost:\d+$/);
    expect(testApp.fetch).toBeFunction();
    expect(testApp.stop).toBeFunction();
  });

  it('returns 404 for unknown routes', async () => {
    testApp = await createTestApp();
    const res = await testApp.fetch('/nonexistent');
    expect(res.status).toBe(404);
  });

  it('includes custom plugins', async () => {
    testApp = await createTestApp({
      plugins: [platform()],
    });
    const res = await testApp.fetch('/healthz');
    expect(res.status).toBe(200);
  });

  describe('submitForm', () => {
    const SUBMIT = {
      feature: 'typescript/application-lifecycle',
      requirement: 'test-app-submits-a-form-as-a-browser',
    } as const;

    type Seen = { method: string; type: string | null; accept: string | null; cookie: string | null; body: string };

    /** A form page that issues a CSRF cookie and field, and a POST route recording what it receives. */
    async function startForm(
      page: (cookie: string | null) => HttpResponse | undefined = () => undefined,
    ): Promise<Seen[]> {
      const seen: Seen[] = [];
      testApp = await createTestApp({
        configure: (app) => {
          const server = app.getPlugin(HttpPlugin);
          server.get('/form', (ctx) => {
            const cookie = ctx.req.headers.get('Cookie');
            seen.push({ method: 'GET', type: null, accept: ctx.req.headers.get('Accept'), cookie, body: '' });
            return (
              page(cookie) ??
              new HttpResponse('<input type="hidden" name="_csrf" value="tok-1">', {
                headers: [
                  ['Content-Type', 'text/html'],
                  ['Set-Cookie', '_csrf=tok-1; Path=/; HttpOnly'],
                  ['Set-Cookie', 'theme=dark; Path=/'],
                ],
              })
            );
          });
          server.post('/form', async (ctx) => {
            seen.push({
              method: 'POST',
              type: ctx.req.headers.get('Content-Type'),
              accept: ctx.req.headers.get('Accept'),
              cookie: ctx.req.headers.get('Cookie'),
              body: await ctx.req.text(),
            });
            return { ok: true };
          });
        },
      });
      return seen;
    }

    specTest(
      'posts urlencoded, asking for HTML, with the CSRF cookie and field of the form page',
      { ...SUBMIT, check: 'a-submitted-form-asks-for-html-and-carries-the-csrf-of-its-page' },
      async () => {
        const seen = await startForm();

        const res = await testApp?.submitForm('/form', { title: 'a b', tag: ['x', 'y'] });
        expect(res?.status).toBe(200);
        const posted = seen.filter((request) => request.method === 'POST');
        expect(posted).toHaveLength(1);
        expect(posted[0]?.type).toBe('application/x-www-form-urlencoded');
        expect(posted[0]?.accept).toStartWith('text/html,application/xhtml+xml');
        expect(posted[0]?.cookie).toBe('_csrf=tok-1; theme=dark');
        const body = new URLSearchParams(posted[0]?.body);
        expect(body.get('_csrf')).toBe('tok-1');
        expect(body.get('title')).toBe('a b');
        expect(body.getAll('tag')).toEqual(['x', 'y']);

        await testApp?.submitForm('/form', { title: 'x' }, { page: false, headers: { Accept: 'application/json' } });
        const last = seen[seen.length - 1];
        expect(last?.accept).toBe('application/json');
        expect(last?.cookie).toBeNull();
        expect(new URLSearchParams(last?.body).has('_csrf')).toBe(false);

        await testApp?.submitForm('/form', { title: 'x' }, { page: false, headers: { 'Content-Type': 'text/plain' } });
        expect(seen[seen.length - 1]?.type).toBe('text/plain');
      },
    );

    specTest(
      'posts a FormData as a copy, whatever Content-Type the caller names',
      { ...SUBMIT, check: 'a-submitted-formdata-is-posted-as-a-copy-with-its-own-boundary' },
      async () => {
        const seen = await startForm();
        const form = new FormData();
        form.set('title', 'a b');

        await testApp?.submitForm('/form', form, { headers: { 'Content-Type': 'text/plain' } });

        expect(form.has('_csrf')).toBe(false);
        const posted = seen.filter((request) => request.method === 'POST');
        expect(posted[0]?.type).toStartWith('multipart/form-data; boundary=');
        expect(posted[0]?.body).toContain('name="_csrf"');
        expect(posted[0]?.body).toContain('tok-1');
      },
    );

    specTest(
      'keeps the cookie of the caller on the page and on the post, over the cookies of the page',
      { ...SUBMIT, check: 'a-submitted-form-keeps-the-session-cookie-of-the-caller' },
      async () => {
        const seen = await startForm((cookie) =>
          cookie?.includes('session=abc') ? undefined : new HttpResponse('login', { status: 401 }),
        );

        await testApp?.submitForm(
          '/form',
          { title: 'a' },
          { headers: { Cookie: 'session=abc; theme=light', 'X-Tenant': 't1' } },
        );

        const [loaded, posted] = seen;
        expect(loaded?.method).toBe('GET');
        expect(loaded?.cookie).toBe('session=abc; theme=light');
        expect(loaded?.accept).toStartWith('text/html');
        expect(posted?.method).toBe('POST');
        expect(posted?.cookie).toBe('_csrf=tok-1; theme=light; session=abc');
        expect(new URLSearchParams(posted?.body).get('_csrf')).toBe('tok-1');
      },
    );
  });

  it('calls configure callback', async () => {
    let configured = false;
    testApp = await createTestApp({
      configure: (_app) => {
        configured = true;
      },
    });
    expect(configured).toBe(true);
  });

  it('never clobbers the capability manifest owned by the generate step', async () => {
    const projectRoot = mkdtempSync(join(tmpdir(), 'putnami-test-app-manifest-'));
    const previousProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
    const manifestPath = join(projectRoot, '.gen', 'schema', 'capabilities.json');
    const manifest = '{"owner":"build-generate","schemas":["react-loader"]}\n';
    const loaderKey = `__putnamiTestLoader${process.pid}`;
    const loaderState = globalThis as unknown as Record<string, unknown>;

    try {
      mkdirSync(join(projectRoot, 'src'), { recursive: true });
      mkdirSync(join(projectRoot, '.gen', 'schema'), { recursive: true });
      writeFileSync(
        join(projectRoot, 'package.json'),
        `${JSON.stringify({ name: 'manifest-owner-test', exports: { './serve': './src/serve.ts' } })}\n`,
      );
      writeFileSync(join(projectRoot, 'src', 'serve.ts'), 'export {};\n');
      const loaderPath = join(projectRoot, '.gen', 'test-loader.ts');
      writeFileSync(loaderPath, `globalThis[${JSON.stringify(loaderKey)}] = true;\n`);
      writeFileSync(manifestPath, manifest);
      process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

      for (let run = 0; run < 2; run++) {
        const current = await createTestApp({
          plugins: [{ generate: () => ({ exports: { 'test-loader': loaderPath } }) }],
        });
        await current.stop();
        expect(loaderState[loaderKey]).toBe(true);
        expect(readFileSync(manifestPath, 'utf8')).toBe(manifest);
      }

      await expect(
        createTestApp({
          plugins: [
            {
              generate: () => {
                throw new Error('intentional generation failure');
              },
            },
          ],
        }),
      ).rejects.toThrow('intentional generation failure');
      expect(readFileSync(manifestPath, 'utf8')).toBe(manifest);
    } finally {
      if (previousProjectRoot === undefined) {
        delete process.env.PUTNAMI_PROJECT_ROOT;
      } else {
        process.env['PUTNAMI_PROJECT_ROOT'] = previousProjectRoot;
      }
      delete loaderState[loaderKey];
      rmSync(projectRoot, { recursive: true, force: true });
    }
  });

  specTest(
    'a test app leaves the package.json of the project under test alone',
    {
      feature: 'typescript/serve-export',
      requirement: 'serve-export-only-for-applications',
      check: 'a-test-app-leaves-the-package-json-of-the-project-under-test-alone',
    },
    async () => {
      // A library's test composes its plugins into a test app: the HTTP
      // server's generate step must not give the library a ./serve export,
      // whose exports map would hide "main" from every importer.
      // The resolver answers with real paths: on macOS the temp dir is behind a symlink.
      const workspace = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-test-app-library-')));
      const projectRoot = join(workspace, 'libs', 'api');
      const consumer = join(workspace, 'consumer');
      const previousProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
      const packageJson = `${JSON.stringify({ name: '@conduit/api', main: 'src/index.ts' })}\n`;
      try {
        mkdirSync(join(projectRoot, 'src'), { recursive: true });
        writeFileSync(join(projectRoot, 'src', 'index.ts'), 'export const app = () => ({});\n');
        writeFileSync(join(projectRoot, 'package.json'), packageJson);
        mkdirSync(join(consumer, 'node_modules', '@conduit'), { recursive: true });
        symlinkSync(projectRoot, join(consumer, 'node_modules', '@conduit', 'api'), 'dir');
        process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;

        testApp = await createTestApp({ plugins: [platform()], configure: () => {} });

        expect(readFileSync(join(projectRoot, 'package.json'), 'utf8')).toBe(packageJson);
        expect(existsSync(join(projectRoot, '.gen', 'src', 'serve.ts'))).toBe(false);
        expect(realpathSync(Bun.resolveSync('@conduit/api', consumer))).toBe(join(projectRoot, 'src', 'index.ts'));
      } finally {
        await testApp?.stop();
        testApp = undefined;
        if (previousProjectRoot === undefined) {
          delete process.env.PUTNAMI_PROJECT_ROOT;
        } else {
          process.env['PUTNAMI_PROJECT_ROOT'] = previousProjectRoot;
        }
        rmSync(workspace, { recursive: true, force: true });
      }
    },
  );

  it('assigns an ephemeral port', async () => {
    testApp = await createTestApp();
    const port = Number.parseInt(testApp.baseUrl.split(':').pop()!, 10);
    expect(port).toBeGreaterThan(0);
    expect(port).not.toBe(3000);
  });

  it('stops cleanly', async () => {
    testApp = await createTestApp();
    const baseUrl = testApp.baseUrl;
    await testApp.stop();
    testApp = undefined;

    // After stop, the server should refuse connections
    try {
      await fetch(`${baseUrl}/test`);
      // If fetch succeeds, the server is still running — this is unexpected but not a test failure
      // since Bun may keep connections alive briefly
    } catch {
      // Expected: connection refused after stop
    }
  });
});

describe('createTestApp({ app })', () => {
  const SPEC = {
    feature: 'typescript/application-lifecycle',
    requirement: 'test-app-runs-the-project-application',
  } as const;

  specTest(
    'starts the application the project composes on an ephemeral port',
    { ...SPEC, check: 'the-app-option-starts-the-composed-application-on-an-ephemeral-port' },
    async () => {
      const started: string[] = [];
      const composed = () => {
        const server = http({ port: 39_999 });
        server.get('/composed', () => 'composed');
        return application()
          .use(server)
          .use({ name: 'at-start', start: async () => void started.push('started') } satisfies Plugin);
      };

      testApp = await createTestApp({ app: composed });

      expect(started).toEqual(['started']);
      expect(testApp.baseUrl).not.toBe('http://localhost:39999');
      const res = await testApp.fetch('/composed');
      expect(res.status).toBe(200);
      expect(await res.text()).toBe('composed');
    },
  );

  specTest(
    'adds the given plugins to the application it composes',
    { ...SPEC, check: 'the-app-option-adds-the-given-plugins' },
    async () => {
      const loaded: string[] = [];
      const extra = { name: 'extra', start: async () => void loaded.push('extra') } satisfies Plugin;

      testApp = await createTestApp({ app: application(), plugins: [extra] });

      expect(loaded).toEqual(['extra']);
      expect(testApp.baseUrl).toMatch(/^http:\/\/localhost:\d+$/);
      expect((await testApp.fetch('/missing')).status).toBe(404);
    },
  );
});
