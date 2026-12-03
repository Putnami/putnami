import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { readFileSync } from 'node:fs';
import { type Application, HttpPlugin } from '@putnami/application';
import { specTest } from '@putnami/spectest';
import { fileExists, joinPath } from '@putnami/utils';
import { ReactPlugin } from '@putnami/web';
import { createStagingApp, resolveProductionContentLockPath } from '../src/main';

const PROJECT_ROOT = joinPath(import.meta.dir, '..');
const WORKSPACE_ROOT = joinPath(PROJECT_ROOT, '..', '..');

function readJson(path: string): Record<string, unknown> {
  return JSON.parse(readFileSync(path, 'utf8')) as Record<string, unknown>;
}

async function startSkipGenerate(app: Application): Promise<void> {
  const generatedReactApp = '.gen/src/app/.react-application.gen.tsx';
  const reactPlugin = app.findPlugin(ReactPlugin);
  if (reactPlugin) reactPlugin.reactApplicationPath = generatedReactApp;

  const plugins = app.collectPlugins();
  for (const { plugin, owner } of plugins) {
    // biome-ignore lint/performance/noAwaitInLoops: plugins warm up in composition order
    await plugin.warmup?.(owner);
  }
  await Promise.all(plugins.map(({ plugin, owner }) => plugin.start?.(owner)));
  app.markAsRunning();
}

describe('public canary staging declaration', () => {
  specTest(
    'follows canary with only the staging workload while production stays on latest',
    {
      feature: 'putnami-dev/public-canary-staging',
      requirement: 'canary-is-isolated-from-production',
      check: 'environment-channels-and-workload-selections-are-isolated',
    },
    () => {
      const ci = readJson(joinPath(WORKSPACE_ROOT, 'putnami.ci.json')) as {
        envs: Record<string, { channel: string; workloads: { select: string[] }[] }>;
      };

      expect(ci.envs['staging']).toEqual({
        channel: 'canary',
        workloads: [{ select: ['sites/staging.putnami.dev'] }],
      });
      expect(ci.envs['prod']).toEqual({
        channel: 'latest',
        workloads: [{ select: ['sites/putnami.dev', 'sites/telemetry.putnami.dev'] }],
      });
    },
  );

  specTest(
    'owns only the staging host with a public, independently scaled runtime',
    {
      feature: 'putnami-dev/public-canary-staging',
      requirement: 'staging-has-its-own-public-host',
      check: 'dedicated-runtime-claims-only-staging-host',
    },
    () => {
      expect(readJson(joinPath(PROJECT_ROOT, 'infra', 'runtime.json'))).toEqual({
        ingress: { domains: ['staging.putnami.dev'] },
        scaling: { max: 1, concurrency: 500 },
        security: { platformAuth: 'disabled' },
      });
    },
  );

  specTest(
    'does not compose analytics and suppresses the inherited audience secret',
    {
      feature: 'putnami-dev/public-canary-staging',
      requirement: 'staging-does-not-collect-audience-data',
      check: 'analytics-is-disabled-and-inherited-secret-is-suppressed',
    },
    () => {
      const app = createStagingApp(0);
      expect(app.collectPlugins().some(({ plugin }) => plugin.name === '@putnami/analytics')).toBe(false);
      expect(readFileSync(joinPath(PROJECT_ROOT, 'conf', '.env.yaml'), 'utf8')).toContain(
        'analytics:\n  enabled: false',
      );
      expect(readJson(joinPath(PROJECT_ROOT, 'infra', 'overrides.json'))).toEqual({
        $schema: 'https://putnami.dev/schemas/putnami-infra-overrides.json',
        ignore: { secrets: ['analytics.secret'] },
      });
    },
  );

  specTest(
    'resolves the shared content pin without requiring a deployed workspace',
    {
      feature: 'putnami-dev/public-canary-staging',
      requirement: 'canary-is-isolated-from-production',
      check: 'staging-content-pin-resolves-from-its-own-project-root',
    },
    () => {
      expect(resolveProductionContentLockPath('/workspace/sites/staging.putnami.dev')).toBe(
        '/workspace/sites/putnami.dev/content.lock.json',
      );
      expect(resolveProductionContentLockPath('/app')).toBe('/putnami.dev/content.lock.json');
    },
  );
});

describe('public canary staging response', () => {
  let app: Application;
  let baseUrl: string;

  beforeAll(async () => {
    app = createStagingApp(0);
    if (fileExists(joinPath(PROJECT_ROOT, '.gen', 'src', 'app', '.react-application.gen.tsx'))) {
      await startSkipGenerate(app);
    } else {
      await app.build({ publishCapabilityManifest: false });
      await app.start();
    }
    baseUrl = `http://localhost:${app.getPlugin(HttpPlugin).getServer()?.port}`;
  });

  afterAll(async () => {
    await app.stop();
  });

  specTest(
    'serves the canary home with the response indexing control',
    {
      feature: 'putnami-dev/public-canary-staging',
      requirement: 'staging-is-not-indexed',
      check: 'home-sends-noindex-header',
    },
    async () => {
      const response = await fetch(baseUrl);
      const html = await response.text();

      expect(response.status).toBe(200);
      expect(response.headers.get('x-robots-tag')).toBe('noindex, nofollow');
      expect(html).toContain('Same React.');
      expect(html).toContain('A tenth of the CPU.');
    },
  );

  specTest(
    'disallows crawlers and applies the response header to static routes too',
    {
      feature: 'putnami-dev/public-canary-staging',
      requirement: 'staging-is-not-indexed',
      check: 'robots-file-and-static-response-are-noindex',
    },
    async () => {
      const response = await fetch(`${baseUrl}/robots.txt`);
      expect(response.status).toBe(200);
      expect(response.headers.get('x-robots-tag')).toBe('noindex, nofollow');
      expect(await response.text()).toBe('User-agent: *\nDisallow: /\n');
    },
  );
});
