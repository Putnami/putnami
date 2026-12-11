import { afterEach, describe, expect } from 'bun:test';
import { ContainerContext } from '@putnami/runtime/inject';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api';
import { endpoint } from '../../src/api/route/endpoint';
import { application, type Plugin } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import { logger } from '../../src/http/logger.plugin';
import { emitRoutes, type ServerRouteShape } from '../../src/http/route-generation';
import type { ServerOptions } from '../../src/http/server.config';

/**
 * Each option that switches a feature off removes what the feature runs on
 * the request path: the lines of the generated route, which a request runs,
 * and the objects it builds per request. Each test switches one option off
 * against the same server with it on.
 */

const requirement = { feature: 'typescript/http-services', requirement: 'switched-off-feature-costs-nothing' } as const;

const stops: (() => Promise<void>)[] = [];
afterEach(async () => {
  while (stops.length > 0) await stops.pop()?.();
});

class Greeting {
  readonly text = 'hello';
}

/** A server with `options`, its routes: a GET, a POST with a body, a route that injects a singleton, and one that answers HTML only. */
async function serve(options: ServerOptions, plugins: Plugin[] = [], scoped = false) {
  const server = http({ port: 0, routes: false, ...options });
  server.get('/page', () => '<p>page</p>', { accept: ['text/html'] });
  const app = application();
  app.provide(Greeting, () => new Greeting(), scoped ? { scope: 'scoped' } : {});
  for (const plugin of plugins) app.use(plugin);
  app.use(server).use(
    api({ autoScan: false })
      .register(
        'items',
        endpoint().handle(async () => ({ items: [] })),
        'GET',
      )
      .register(
        'items',
        endpoint()
          .body({ name: String })
          .handle(async (ctx) => ({ name: (await ctx.body()).name })),
        'POST',
      )
      .register(
        'greeting',
        endpoint()
          .inject({ greeting: Greeting })
          .handle(async (ctx) => ({ greeting: ctx.deps.greeting.text })),
        'GET',
      ),
  );
  await app.start();
  stops.push(() => app.stop());
  return { app, server, base: `http://localhost:${server.getServer()?.port}` };
}

/** The routes the server generates for its shape with `options`: what each of its requests runs. */
async function generated(options: ServerOptions, plugins: Plugin[] = []): Promise<string> {
  const { server } = await serve(options, plugins);
  return emitRoutes(server.routeShape() as ServerRouteShape);
}

/** The secure defaults the cases switch one option off from: no deadline, no negotiation, unless a case asks. */
const SECURE: ServerOptions = { requestTimeoutMs: 0, contentNegotiation: false };

describe('a switched-off feature leaves its request path', () => {
  specTest(
    'http({ securityHeaders: false }) emits no security headers line',
    { ...requirement, check: 'switched-off-security-headers-emit-no-line' },
    async () => {
      expect(await generated(SECURE)).toContain('http({ securityHeaders }): leave');
      expect(await generated({ ...SECURE, securityHeaders: false })).not.toContain('securityHeaders');
    },
  );

  specTest(
    'http({ originGuard: false }) emits no origin guard line',
    { ...requirement, check: 'a-switched-off-origin-guard-emits-no-line' },
    async () => {
      expect(await generated(SECURE)).toContain('http({ originGuard })');
      expect(await generated({ ...SECURE, originGuard: false })).not.toContain('originGuard');
    },
  );

  specTest(
    'http({ secure: false }) emits no protection line',
    { ...requirement, check: 'secure-false-emits-no-protection-line' },
    async () => {
      const code = await generated({ ...SECURE, secure: false });
      for (const option of ['securityHeaders', 'originGuard', 'httpMethods', 'rt.form(']) {
        expect(code).not.toContain(option);
      }
    },
  );

  specTest(
    "http({ httpMethods: false }) leaves the routes' code as it is: HEAD, OPTIONS and 405 are answered outside it",
    { ...requirement, check: 'switched-off-http-methods-leave-the-route-code' },
    async () => {
      const on = await generated(SECURE);
      expect(on).not.toContain('httpMethods');
      expect(await generated({ ...SECURE, httpMethods: false })).toBe(on);
    },
  );

  specTest(
    'http({ requestTimeoutMs: 0 }) emits no deadline line, and the context records no arrival',
    { ...requirement, check: 'a-route-without-deadline-emits-no-deadline-line' },
    async () => {
      const on = await generated({ ...SECURE, requestTimeoutMs: 30_000 });
      expect(on).toContain('http({ requestTimeoutMs }): on');
      const off = await generated(SECURE);
      expect(off).not.toContain('requestTimeoutMs');
      expect(off).not.toContain('rt.held(');
      expect(off).not.toContain('rt.hold(');
    },
  );

  specTest(
    'http({ maxBodySizeBytes: 0 }) emits no body bound line',
    { ...requirement, check: 'an-unbounded-body-emits-no-bound-line' },
    async () => {
      const on = await generated(SECURE);
      expect(on).toContain('rt.bound(ctx); // http({ maxBodySizeBytes })');
      const off = await generated({ ...SECURE, maxBodySizeBytes: 0 });
      expect(off).not.toContain('maxBodySizeBytes');
      expect(off).not.toContain('rt.refusal(');
    },
  );

  specTest(
    'http({ contentNegotiation: false }) matches no Accept on any route',
    { ...requirement, check: 'a-server-without-negotiation-matches-no-accept' },
    async () => {
      expect(await generated({ ...SECURE, contentNegotiation: true })).toContain('rt.negotiated(');
      expect(await generated(SECURE)).not.toContain('rt.negotiated(');
    },
  );

  specTest(
    'http({ asyncContext: false }) emits no async context line',
    { ...requirement, check: 'a-server-without-async-context-emits-none' },
    async () => {
      expect(await generated(SECURE)).toContain('rt.inContext(');
      const off = await generated({ ...SECURE, asyncContext: false });
      expect(off).not.toContain('rt.inContext(');
      expect(off).not.toContain('rt.current(');
    },
  );

  specTest(
    'a server without compression runs no compression on its routes',
    { ...requirement, check: 'a-server-without-compression-runs-no-compression' },
    async () => {
      // Off, the default: each route is a function of Bun's table, and no form acts on it.
      const off = (await serve({ ...SECURE, secure: false, httpMethods: false })).server.routeShape()?.routes;
      expect(off?.map((route) => route.forms.length)).toEqual([0, 0, 0, 0]);
      // On, compression wraps every answer: the routes go through the middleware chain.
      const on = await serve({ ...SECURE, secure: false, httpMethods: false, compression: true });
      expect(on.server.routeShape()?.routes).toEqual([]);
    },
  );

  specTest(
    'a server without the request log emits no log line',
    { ...requirement, check: 'a-server-without-request-log-emits-no-log-line' },
    async () => {
      expect(await generated(SECURE, [logger()])).toContain('logger()');
      expect(await generated(SECURE)).not.toContain('logger()');
    },
  );

  specTest(
    'a server on the cookie session store, the default, runs no session middleware',
    { ...requirement, check: 'a-cookie-session-store-runs-no-session-middleware' },
    async () => {
      const { server } = await serve({ ...SECURE, secure: false, httpMethods: false });
      // No middleware of the application, the session's included, acts on a route.
      expect(server.routeShape()?.routes.flatMap((route) => route.forms)).toEqual([]);
    },
  );

  specTest(
    'a request that injects a singleton builds no DI scope when no provider is scoped',
    { ...requirement, check: 'a-request-with-no-scoped-provider-builds-no-scope' },
    async () => {
      const created = ContainerContext.prototype.createScopeSync;
      let scopes = 0;
      ContainerContext.prototype.createScopeSync = function (this: ContainerContext) {
        scopes++;
        return created.call(this);
      };
      try {
        const shared = await serve(SECURE);
        for (let i = 0; i < 3; i++) {
          const response = await fetch(`${shared.base}/greeting`);
          expect(await response.json()).toEqual({ greeting: 'hello' });
        }
        expect(scopes).toBe(0);
        // A scoped provider: each request that resolves builds its own scope.
        const own = await serve(SECURE, [], true);
        for (let i = 0; i < 3; i++) {
          const response = await fetch(`${own.base}/greeting`);
          expect(await response.json()).toEqual({ greeting: 'hello' });
        }
        expect(scopes).toBe(3);
      } finally {
        ContainerContext.prototype.createScopeSync = created;
      }
    },
  );
});
