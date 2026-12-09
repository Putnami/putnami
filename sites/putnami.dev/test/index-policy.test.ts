import { afterAll, afterEach, describe, expect, it } from 'bun:test';
import { readFileSync } from 'node:fs';
import {
  type Application,
  application,
  HttpPlugin,
  HttpResponse,
  http,
  type Module,
  type Plugin,
  platform,
  staticFiles,
} from '@putnami/application';
import { resetConfigLoader } from '@putnami/runtime';
import { specTest } from '@putnami/spectest';
import { joinPath } from '@putnami/utils';
import { DISALLOW_ALL_ROBOTS_TXT, indexPolicy } from '../src/plugins/index-policy.plugin';

const PROJECT_ROOT = joinPath(import.meta.dir, '..');
const WORKSPACE_ROOT = joinPath(PROJECT_ROOT, '..', '..');
const COMMITTED_ROBOTS_TXT = readFileSync(joinPath(PROJECT_ROOT, 'public', 'robots.txt'));
const NOINDEX = 'noindex, nofollow';

/**
 * A page, a redirect and a not-found page, the answers of the site no static
 * file stands in for. The not-found page is a catch-all route, as the site's
 * is, so an unknown path is answered through the chain.
 */
class PagesPlugin implements Plugin {
  async warmup(app: Module): Promise<void> {
    const httpPlugin = await app.ensurePlugin(HttpPlugin);
    httpPlugin.get(
      '/page',
      () => new HttpResponse('<!doctype html><title>page</title>', { headers: { 'Content-Type': 'text/html' } }),
    );
    httpPlugin.get('/moved', () => new HttpResponse(undefined, { status: 301, headers: { Location: '/page' } }));
    httpPlugin.get(
      '/*',
      () =>
        new HttpResponse('<!doctype html><title>not found</title>', {
          status: 404,
          headers: { 'Content-Type': 'text/html' },
        }),
    );
  }
}

const originalConfigData = process.env['CONFIG_DATA'];

/**
 * Start the site's index policy composed as `src/main.ts` composes it, last,
 * behind the platform probes, a page, a redirect and the real public folder.
 */
async function startSite(config: Record<string, unknown>): Promise<{ app: Application; baseUrl: string }> {
  process.env['CONFIG_DATA'] = JSON.stringify(config);
  resetConfigLoader();
  const app = application()
    .use(http({ port: 0 }))
    .use(platform({ prefix: '/_' }))
    .use(new PagesPlugin())
    .use(staticFiles({ publicFolder: 'public' }))
    .use(indexPolicy());
  await app.start();
  return { app, baseUrl: `http://localhost:${app.getPlugin(HttpPlugin).getServer()?.port}` };
}

describe('index policy', () => {
  const running: Application[] = [];

  afterEach(async () => {
    await Promise.all(running.splice(0).map((app) => app.stop()));
  });

  afterAll(() => {
    if (originalConfigData === undefined) delete process.env['CONFIG_DATA'];
    else process.env['CONFIG_DATA'] = originalConfigData;
    resetConfigLoader();
  });

  async function site(config: Record<string, unknown>): Promise<string> {
    const started = await startSite(config);
    running.push(started.app);
    return started.baseUrl;
  }

  specTest(
    'marks a page, a static file, a redirect, the not-found page and a platform probe noindex when the deployment is not indexable',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'staging-stays-off-the-index',
      check: 'off-index-responses-carry-noindex',
    },
    async () => {
      const baseUrl = await site({ app: { indexable: false } });
      const answers: Record<string, number> = {
        '/page': 200,
        '/favicon.ico': 200,
        '/moved': 301,
        '/missing': 404,
        '/_/livez': 200,
      };
      for (const [path, status] of Object.entries(answers)) {
        // biome-ignore lint/performance/noAwaitInLoops: one request at a time, so a failure names its path
        const res = await fetch(`${baseUrl}${path}`, { redirect: 'manual' });
        await res.arrayBuffer();
        expect({ path, status: res.status, robots: res.headers.get('x-robots-tag') }).toEqual({
          path,
          status,
          robots: NOINDEX,
        });
      }
      const head = await fetch(`${baseUrl}/favicon.ico`, { method: 'HEAD' });
      expect(head.headers.get('x-robots-tag')).toBe(NOINDEX);
    },
  );

  it('leaves the server its own answer to a request the chain does not answer', async () => {
    const answer = async (config: Record<string, unknown>) => {
      const baseUrl = await site(config);
      const res = await fetch(`${baseUrl}/favicon.ico`, { method: 'POST' });
      await res.arrayBuffer();
      return { status: res.status, allow: res.headers.get('allow') };
    };
    const indexable = await answer({});
    expect(indexable.status).toBe(405);
    expect(await answer({ app: { indexable: false } })).toEqual(indexable);
  });

  it('keeps the secure-by-default headers on the robots.txt it answers', async () => {
    const baseUrl = await site({ app: { indexable: false } });
    const res = await fetch(`${baseUrl}/robots.txt`);
    await res.text();
    expect(res.headers.get('x-content-type-options')).toBe('nosniff');
  });

  specTest(
    'serves a robots.txt that disallows every path when the deployment is not indexable',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'staging-stays-off-the-index',
      check: 'off-index-robots-disallow-every-path',
    },
    async () => {
      const baseUrl = await site({ app: { indexable: false } });
      const res = await fetch(`${baseUrl}/robots.txt`);
      expect(res.status).toBe(200);
      expect(res.headers.get('content-type')).toContain('text/plain');
      expect(res.headers.get('x-robots-tag')).toBe(NOINDEX);
      const body = await res.text();
      expect(body).toBe(DISALLOW_ALL_ROBOTS_TXT);
      expect(body.split('\n')).toEqual(['User-agent: *', 'Disallow: /', '']);

      const head = await fetch(`${baseUrl}/robots.txt`, { method: 'HEAD' });
      expect(head.status).toBe(200);
      expect(head.headers.get('content-type')).toContain('text/plain');
      expect(await head.text()).toBe('');
    },
  );

  specTest(
    'sends no header and serves the committed robots.txt by default',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'staging-stays-off-the-index',
      check: 'indexable-environment-is-unchanged',
    },
    async () => {
      for (const config of [{}, { app: { indexable: true } }]) {
        // biome-ignore lint/performance/noAwaitInLoops: one site at a time, so a failure names its config
        const baseUrl = await site(config);
        for (const path of ['/page', '/favicon.ico', '/moved', '/missing', '/robots.txt']) {
          // biome-ignore lint/performance/noAwaitInLoops: one request at a time, so a failure names its path
          const res = await fetch(`${baseUrl}${path}`, { redirect: 'manual' });
          await res.arrayBuffer();
          expect({ path, robots: res.headers.get('x-robots-tag') }).toEqual({ path, robots: null });
        }
        const robots = await fetch(`${baseUrl}/robots.txt`);
        expect(Buffer.from(await robots.arrayBuffer()).equals(COMMITTED_ROBOTS_TXT)).toBe(true);
      }
    },
  );
});

describe('deployed composition', () => {
  specTest(
    'composes the index policy last, so its prepended middleware runs ahead of every other plugin',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'staging-stays-off-the-index',
      check: 'off-index-responses-carry-noindex',
    },
    () => {
      const source = readFileSync(joinPath(PROJECT_ROOT, 'src', 'main.ts'), 'utf8');
      // Comments do not compose anything: a commented-out `.use(...)` is gone.
      const code = source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '');
      const plugins = [...code.matchAll(/\.use\(\s*([A-Za-z_$][\w$]*)/g)].map((match) => match[1]);

      expect(code).toContain("from './plugins/index-policy.plugin'");
      expect(plugins.filter((plugin) => plugin === 'indexPolicy')).toEqual(['indexPolicy']);
      // Each plugin prepends at warmup, in composition order: the last one runs first.
      expect(plugins.at(-1)).toBe('indexPolicy');
      for (const plugin of [
        'http',
        'platform',
        'trace',
        'api',
        'react',
        'installerRun',
        'staticFiles',
        'publicSurface',
      ]) {
        expect({ plugin, composed: plugins.includes(plugin) }).toEqual({ plugin, composed: true });
      }
    },
  );
});

/**
 * The configuration the platform publishes for an environment, computed by the
 * Cloud extension's own `config publish --dry-run`: it merges the shared
 * `conf/.env.yaml` and `conf/env.<env>.yaml` in publish order and writes
 * nothing. It stores no schema default: the site resolves those at boot. No value of the files read alone says
 * what the environment gets: a value in the shared file reaches them all.
 */
function publishedConfig(environment: string): Record<string, Record<string, unknown>> {
  const run = Bun.spawnSync(
    ['./putnamiw', 'cloud', 'config', 'publish', '--app', 'putnami.dev', '--env', environment, '--dry-run', '--json'],
    { cwd: WORKSPACE_ROOT, stdout: 'pipe', stderr: 'pipe' },
  );
  if (run.exitCode !== 0) {
    throw new Error(
      `config publish --dry-run failed for ${environment}: ${run.stderr.toString()}${run.stdout.toString()}`,
    );
  }
  const plan = JSON.parse(run.stdout.toString()) as {
    data: { valuesPaths: string[]; configs: { path: string; values: Record<string, unknown> }[] };
  };
  const projectConf = joinPath(PROJECT_ROOT, 'conf');
  expect(plan.data.valuesPaths).toContain(joinPath(projectConf, `env.${environment}.yaml`));
  return Object.fromEntries(plan.data.configs.map((config) => [config.path, config.values]));
}

describe('deployed environments', () => {
  specTest(
    'publishes staging off the index and without audience measurement, and prod indexable',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'staging-stays-off-the-index',
      check: 'staging-config-is-off-index-and-unmeasured',
    },
    async () => {
      const staging = publishedConfig('staging');
      expect(staging['app']?.['indexable']).toBe(false);
      expect(staging['analytics']?.['enabled']).toBe(false);

      // Prod keeps the default and the measurement it had. Publish stores no
      // schema default, so prod sets no `app.indexable`: boot the site on what
      // prod publishes and read what it serves.
      const prod = publishedConfig('prod');
      expect(prod['app']?.['indexable']).not.toBe(false);
      expect(prod['analytics']?.['enabled']).toBe(true);
      const { app, baseUrl } = await startSite(prod);
      try {
        const page = await fetch(`${baseUrl}/page`);
        await page.arrayBuffer();
        expect(page.headers.get('x-robots-tag')).toBeNull();
        const robots = await fetch(`${baseUrl}/robots.txt`);
        expect(Buffer.from(await robots.arrayBuffer()).equals(COMMITTED_ROBOTS_TXT)).toBe(true);
      } finally {
        await app.stop();
        if (originalConfigData === undefined) delete process.env['CONFIG_DATA'];
        else process.env['CONFIG_DATA'] = originalConfigData;
        resetConfigLoader();
      }
    },
    // Two runs of the CLI, each a few seconds on a loaded machine: well past bun's 5 s default.
    { timeout: 60_000 },
  );

  specTest(
    'publishes dev, and so each pull request preview, off the index and without audience measurement',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'staging-stays-off-the-index',
      check: 'dev-config-is-off-index-and-unmeasured',
    },
    () => {
      const dev = publishedConfig('dev');
      expect(dev['app']?.['indexable']).toBe(false);
      expect(dev['analytics']?.['enabled']).toBe(false);
    },
    { timeout: 60_000 },
  );
});
