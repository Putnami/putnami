import { afterEach, describe, expect } from 'bun:test';
import { named, useContext } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import type { InjectMap } from '../../src/api/route/endpoint.types';
import { type Application, application } from '../../src/application';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { http } from '../../src/http/http.plugin';

// The two ways to extend an endpoint: a preset, a function that returns a
// configured builder, and a request-scoped provider computed from the request
// and read through .inject().

class Tenant {
  constructor(readonly id: string) {}
}

class Features {
  readonly enabled: ReadonlySet<string>;

  constructor(tenant: Tenant) {
    this.enabled = new Set(tenant.id === 'acme' ? ['reports'] : []);
  }
}

const Clock = named<() => number>('clock');

describe('endpoint presets and request-scoped context', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(configure: (plugin: ReturnType<typeof api>) => void) {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    configure(plugin);
    let built = 0;
    app = application()
      .provide(Clock, () => () => 42)
      .provide(
        Tenant,
        () => {
          built++;
          return new Tenant(useContext<HttpRequestContext>().req.headers.get('x-tenant') ?? 'public');
        },
        { scope: 'scoped' },
      )
      .provide(Features, { scope: 'scoped', deps: [Tenant] })
      .use(httpPlugin)
      .use(plugin);
    await app.start();
    return { base: `http://localhost:${httpPlugin.getServer()?.port}`, built: () => built };
  }

  specTest(
    'resolves a request-scoped provider from each request, once per request, only where injected',
    {
      feature: 'typescript/http-services',
      requirement: 'request-scoped-providers-carry-per-request-data',
      check: 'a-request-scoped-provider-is-built-once-per-request-where-injected',
    },
    async () => {
      const served = await serve((plugin) => {
        plugin.register(
          '/whoami',
          {
            GET: endpoint()
              .inject({ tenant: Tenant, again: Tenant })
              .handle((ctx) => ({ tenant: ctx.deps.tenant.id, same: ctx.deps.tenant === ctx.deps.again })),
          },
          'GET',
        );
        plugin.register(
          '/reports',
          {
            GET: endpoint()
              .inject({ features: Features })
              .handle((ctx) => ({ reports: ctx.deps.features.enabled.has('reports') })),
          },
          'GET',
        );
        plugin.register('/plain', { GET: endpoint(() => ({ ok: true })) }, 'GET');
      });

      const acme = await fetch(`${served.base}/whoami`, { headers: { 'x-tenant': 'acme' } });
      expect(await acme.json()).toEqual({ tenant: 'acme', same: true });
      const other = await fetch(`${served.base}/whoami`);
      expect(await other.json()).toEqual({ tenant: 'public', same: true });
      expect(served.built()).toBe(2);

      const plain = await fetch(`${served.base}/plain`, { headers: { 'x-tenant': 'acme' } });
      expect(await plain.json()).toEqual({ ok: true });
      expect(served.built()).toBe(2);

      const reports = await fetch(`${served.base}/reports`, { headers: { 'x-tenant': 'acme' } });
      expect(await reports.json()).toEqual({ reports: true });
      expect(served.built()).toBe(3);
    },
  );

  specTest(
    'gives each route a fresh builder from a preset, with the preset options and the route own tokens',
    {
      feature: 'typescript/http-services',
      requirement: 'request-scoped-providers-carry-per-request-data',
      check: 'a-preset-gives-each-route-a-fresh-builder',
    },
    async () => {
      const tenantScoped = <M extends InjectMap>(tokens: M) =>
        endpoint()
          .rateLimit({ windowMs: 60_000, max: 100 })
          .inject({ tenant: Tenant, ...tokens });

      const first = tenantScoped({ clock: Clock }).handle((ctx) => ({
        tenant: ctx.deps.tenant.id,
        at: ctx.deps.clock(),
      }));
      const second = tenantScoped({}).handle((ctx) => ({ tenant: ctx.deps.tenant.id }));
      expect(first).not.toBe(second);
      // A builder shared by the two routes would carry two rate limits on each.
      expect(first.middleware).toHaveLength(1);
      expect(second.middleware).toHaveLength(1);

      const served = await serve((plugin) => {
        plugin.register('/first', { GET: first }, 'GET');
        plugin.register('/second', { GET: second }, 'GET');
      });

      const one = await fetch(`${served.base}/first`, { headers: { 'x-tenant': 'acme' } });
      expect(await one.json()).toEqual({ tenant: 'acme', at: 42 });
      expect(one.headers.get('RateLimit-Limit')).toBe('100');
      const two = await fetch(`${served.base}/second`, { headers: { 'x-tenant': 'globex' } });
      expect(await two.json()).toEqual({ tenant: 'globex' });
    },
  );

  specTest(
    'adds the tokens of a second .inject() to those a preset injected',
    {
      feature: 'typescript/http-services',
      requirement: 'request-scoped-providers-carry-per-request-data',
      check: 'a-second-inject-adds-to-the-tokens-a-preset-injected',
    },
    async () => {
      const tenantScoped = () => endpoint().inject({ tenant: Tenant });
      const route = tenantScoped()
        .inject({ clock: Clock })
        .handle((ctx) => ({ tenant: ctx.deps.tenant.id, at: ctx.deps.clock() }));
      // The same key in a later call replaces the earlier token.
      const replaced = tenantScoped()
        .inject({ tenant: Clock })
        .handle((ctx) => ({ at: ctx.deps.tenant() }));

      const served = await serve((plugin) => {
        plugin.register('/both', { GET: route }, 'GET');
        plugin.register('/replaced', { GET: replaced }, 'GET');
      });

      const both = await fetch(`${served.base}/both`, { headers: { 'x-tenant': 'acme' } });
      expect(await both.json()).toEqual({ tenant: 'acme', at: 42 });
      const other = await fetch(`${served.base}/replaced`, { headers: { 'x-tenant': 'acme' } });
      expect(await other.json()).toEqual({ at: 42 });
      expect(served.built()).toBe(1);
    },
  );
});
