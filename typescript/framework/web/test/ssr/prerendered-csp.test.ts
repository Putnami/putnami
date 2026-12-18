/**
 * A page served from its prerender carries no nonce: its CSP allows each
 * inline script of its document head by the sha256 hash the build recorded,
 * and no other inline script. Each request runs the middlewares of the React
 * application's HTTP plugin around the route it matches, so the header comes
 * from the security headers the application applies.
 */
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterAll, beforeAll, describe, expect } from 'bun:test';
import {
  clearCache,
  type HttpMiddleware,
  HttpPlugin,
  type HttpResponse,
  type RouteHandler,
} from '@putnami/application';
import { runInContext } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import React from 'react';
// putnami:allow-import white-box: reads the source module, not the package entry
import { composeMiddlewareChain } from '../../../application/src/http/route-scope';
import { Script } from '../../src/client/document/script';
import { prerenderStaticRoutes } from '../../src/ssr/generator/static-prerender';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import { clearTagRegistry } from '../../src/ssr/static-serve.utils';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const SPEC = { feature: 'typescript/web-application-delivery', requirement: 'prerendered-page-csp' } as const;

// The `<` of the head script reaches the page as written: the browser hashes the text between the tags.
const HEAD_SCRIPT = "if (1 < 2) document.documentElement.dataset.mode = 'dark';";
const BODY_SCRIPT = 'window.injected = true;';
const DATA_BLOCK = '{"@type":"WebPage"}';

const sha256Source = (content: string) => `'sha256-${createHash('sha256').update(content).digest('base64')}'`;

function Home() {
  return React.createElement(
    React.Fragment,
    null,
    React.createElement(Script, null, HEAD_SCRIPT),
    React.createElement(Script, { type: 'application/ld+json' }, DATA_BLOCK),
    React.createElement('script', null, BODY_SCRIPT),
    React.createElement('p', null, 'home'),
  );
}

/** The script-src directive of a policy. */
function scriptSrc(policy: string | null): string | undefined {
  return policy
    ?.split(';')
    .map((directive) => directive.trim())
    .find((directive) => directive.startsWith('script-src '));
}

interface PluginInternals {
  router: { find: (ctx: never) => { route: string; handler: RouteHandler; params?: Record<string, string> }[] };
  buildMiddlewares: () => HttpMiddleware[];
}

let assetsDir: string;
let plugin: HttpPlugin;

/** The response the application gives a browser that requests `pathname`. */
async function fetchPage(pathname: string): Promise<HttpResponse> {
  const url = `http://localhost${pathname}`;
  const headers = new Headers({ Accept: 'text/html' });
  const ctx: Record<string, unknown> = {
    req: new Request(url, { headers }),
    url,
    method: 'GET',
    headers,
    params: {},
    queryParams: () => ({}),
    body: async () => undefined,
    path: () => pathname,
    host: () => 'localhost',
    secured: () => true,
    statusCode: 0,
  };
  const internals = plugin as unknown as PluginInternals;
  const matched = internals.router.find(ctx as never);
  const first = matched[0];
  if (!first) throw new Error(`no route matches ${pathname}`);
  Object.assign(ctx, { __matchedHandlers: matched, route: first.route, params: first.params ?? {}, statusCode: 200 });
  const chain = composeMiddlewareChain(internals.buildMiddlewares());
  return (await runInContext(ctx as never, () =>
    chain(ctx as never, async () => (await first.handler(ctx as never)) as HttpResponse),
  )) as HttpResponse;
}

const policyOf = (res: HttpResponse) => res.getHeader('Content-Security-Policy') ?? null;

beforeAll(async () => {
  assetsDir = mkdtempSync(join(tmpdir(), 'putnami-prerendered-csp-'));
  plugin = new HttpPlugin();
  const reactApplication = new ReactApplication(createMockReactConfig({ assetsDir, isDevelopment: false }), plugin);
  for (const pathname of ['/', '/live']) {
    reactApplication.reactPage(pathname, { page: { default: page().render(Home) }, static: { mode: 'ssg' } });
  }
  reactApplication.reactPage('/news', {
    page: { default: page().render(Home) },
    static: { mode: 'isr', revalidate: { seconds: 60 } },
  });
  // The home and news pages are prerendered: /live renders when it is requested.
  await prerenderStaticRoutes(
    reactApplication,
    [
      { route: '/', staticConfig: { mode: 'ssg' } },
      { route: '/news', staticConfig: { mode: 'isr', revalidate: { seconds: 60 } } },
    ],
    reactApplication.getStaticOutputDir(),
  );
});

afterAll(async () => {
  clearTagRegistry();
  await clearCache();
  rmSync(assetsDir, { recursive: true, force: true });
});

describe('the CSP of a prerendered page', () => {
  specTest(
    'allows the inline scripts of the page head by their hashes, without unsafe-inline',
    { ...SPEC, check: 'a-prerendered-page-allows-its-head-scripts-by-hash' },
    async () => {
      const res = await fetchPage('/');
      const html = await res.get().text();

      expect(res.status).toBe(200);
      expect(html).toBe(readFileSync(join(assetsDir, 'static', 'index.html'), 'utf8'));
      expect(html).toContain(`<head><script>${HEAD_SCRIPT}</script>`);
      expect(html).toContain(`<script type="application/ld+json">${DATA_BLOCK}</script>`);
      expect(html).not.toContain('nonce');
      const directive = scriptSrc(policyOf(res));
      expect(directive).toContain(sha256Source(HEAD_SCRIPT));
      expect(directive).not.toContain("'unsafe-inline'");
    },
  );

  specTest(
    'allows the head scripts of an ISR page served from its prerender, then from the cache, by their hashes',
    { ...SPEC, check: 'a-prerendered-page-allows-its-head-scripts-by-hash' },
    async () => {
      for (let served = 0; served < 2; served++) {
        const res = await fetchPage('/news');

        expect(res.status).toBe(200);
        expect(await res.get().text()).toBe(readFileSync(join(assetsDir, 'static', 'news.html'), 'utf8'));
        expect(scriptSrc(policyOf(res))).toBe(`script-src 'self' ${sha256Source(HEAD_SCRIPT)}`);
      }
    },
  );

  specTest(
    'allows the head scripts of a static page rendered on request by their hashes',
    { ...SPEC, check: 'a-prerendered-page-allows-its-head-scripts-by-hash' },
    async () => {
      const res = await fetchPage('/live');

      expect(res.status).toBe(200);
      expect(await res.get().text()).toContain(`<head><script>${HEAD_SCRIPT}</script>`);
      expect(scriptSrc(policyOf(res))).toContain(sha256Source(HEAD_SCRIPT));
    },
  );

  specTest(
    'keeps an inline script of the page body blocked',
    { ...SPEC, check: 'a-prerendered-body-script-stays-blocked' },
    async () => {
      const res = await fetchPage('/');

      expect(await res.get().text()).toContain(`<script>${BODY_SCRIPT}</script>`);
      expect(policyOf(res)).not.toContain(sha256Source(BODY_SCRIPT));
    },
  );

  specTest(
    'adds the hashes to script-src and to no other directive',
    { ...SPEC, check: 'the-script-hashes-reach-the-script-src-directive' },
    async () => {
      const res = await fetchPage('/');
      const policy = policyOf(res) ?? '';

      expect(scriptSrc(policy)).toBe(`script-src 'self' ${sha256Source(HEAD_SCRIPT)}`);
      expect(policy.split(sha256Source(HEAD_SCRIPT))).toHaveLength(2);
    },
  );
});
