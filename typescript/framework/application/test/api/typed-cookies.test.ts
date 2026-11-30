import { afterAll, afterEach, beforeEach, describe, expect } from 'bun:test';
import { Int, OneOf, Optional, resetConfigLoader } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { z } from 'zod';
import type { DiscoveredRoute } from '../../src/api';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import type { EndpointDefinition } from '../../src/api/route/endpoint.types';
import { type Application, application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import type { HttpMethod } from '../../src/http/http-method.type';
import { generateOpenApiSpec } from '../../src/openapi/openapi';

const feature = 'typescript/api-contracts';
const requirement = 'typed-cookies';

const ORIGINAL_CONFIG_DATA = process.env.CONFIG_DATA;
const OLD_SECRET = 'o'.repeat(32);
const NEW_SECRET = 'n'.repeat(40);

function setSecrets(secrets: string[] | undefined): void {
  process.env.CONFIG_DATA = JSON.stringify(secrets ? { cookies: { secrets } } : {});
  resetConfigLoader();
}

/** The value of each Set-Cookie line, by cookie name. */
function setCookies(res: Response): Record<string, string> {
  const result: Record<string, string> = {};
  for (const line of res.headers.getSetCookie()) {
    const [pair] = line.split(';');
    const eq = pair.indexOf('=');
    result[pair.slice(0, eq)] = decodeURIComponent(pair.slice(eq + 1));
  }
  return result;
}

describe('typed cookies', () => {
  let app: Application | undefined;

  beforeEach(() => setSecrets([NEW_SECRET]));

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  afterAll(() => {
    if (ORIGINAL_CONFIG_DATA === undefined) delete process.env.CONFIG_DATA;
    else process.env.CONFIG_DATA = ORIGINAL_CONFIG_DATA;
    resetConfigLoader();
  });

  /** Stops the application a failed start left behind. */
  async function stopApp() {
    await app?.stop().catch(() => {});
    app = undefined;
  }

  async function serve(routes: Record<string, { method: HttpMethod; definition: EndpointDefinition }>) {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    for (const [path, { method, definition }] of Object.entries(routes)) {
      plugin.register(path, { [method]: definition }, method);
    }
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  const prefs = endpoint()
    .cookies(
      { theme: Optional(OneOf('light', 'dark')), visits: Optional(Int), cart: Optional(String) },
      {
        signed: ['cart'],
      },
    )
    .handle((ctx) => {
      const { theme, visits, cart } = ctx.cookieParams();
      const count: number = (visits ?? 0) + 1;
      ctx.setCookie('visits', count);
      if (!cart) ctx.setCookie('cart', 'c-42', { maxAge: 60 });
      return { theme: theme ?? null, visits: count, cart: cart ?? null };
    });

  specTest(
    'a native cookie schema reads typed values from the request',
    { feature, requirement, check: 'a-declared-cookie-is-validated-and-typed' },
    async () => {
      const baseUrl = await serve({ '/prefs': { method: 'GET', definition: prefs } });
      const res = await fetch(`${baseUrl}/prefs`, { headers: { Cookie: 'theme=dark; visits=3; other=x' } });
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ theme: 'dark', visits: 4, cart: null });
    },
  );

  specTest(
    'a Standard Schema cookie validator types the cookies it declares',
    { feature, requirement, check: 'a-declared-cookie-is-validated-and-typed' },
    async () => {
      const definition = endpoint()
        .cookies(z.object({ lang: z.enum(['en', 'fr']).default('en'), seen: z.coerce.number().optional() }))
        .handle((ctx) => {
          const { lang, seen } = ctx.cookieParams();
          const language: 'en' | 'fr' = lang;
          return { language, seen: seen ?? null };
        });
      const baseUrl = await serve({ '/lang': { method: 'GET', definition } });
      expect(await (await fetch(`${baseUrl}/lang`, { headers: { Cookie: 'lang=fr; seen=2' } })).json()).toEqual({
        language: 'fr',
        seen: 2,
      });
      expect(await (await fetch(`${baseUrl}/lang`)).json()).toEqual({ language: 'en', seen: null });
      const refused = await fetch(`${baseUrl}/lang`, { headers: { Cookie: 'lang=de' } });
      expect(refused.status).toBe(400);
      const body = (await refused.json()) as { errors?: { field: string }[] };
      expect(body.errors?.map((error) => error.field)).toEqual(['cookies.lang']);
    },
  );

  specTest(
    'an invalid or missing required cookie answers 400',
    { feature, requirement, check: 'an-invalid-cookie-answers-400' },
    async () => {
      const definition = endpoint()
        .cookies({ tenant: String, page: Optional(Int) })
        .handle((ctx) => ctx.cookieParams());
      const baseUrl = await serve({ '/tenant': { method: 'GET', definition } });
      const invalid = await fetch(`${baseUrl}/tenant`, { headers: { Cookie: 'tenant=a; page=x' } });
      expect(invalid.status).toBe(400);
      const body = (await invalid.json()) as { errors?: { field: string }[] };
      expect(body.errors?.map((error) => error.field)).toEqual(['cookies.page']);
      expect((await fetch(`${baseUrl}/tenant`)).status).toBe(400);
      expect((await fetch(`${baseUrl}/tenant`, { headers: { Cookie: 'tenant=a' } })).status).toBe(200);
    },
  );

  specTest(
    'a handler writes its declared cookies, a signed one with its signature, and clears one',
    { feature, requirement, check: 'a-handler-writes-a-declared-cookie-typed-and-signed' },
    async () => {
      const logout = endpoint()
        .cookies({ cart: Optional(String) }, { signed: ['cart'] })
        .handle((ctx) => {
          ctx.clearCookie('cart');
        });
      const baseUrl = await serve({
        '/prefs': { method: 'GET', definition: prefs },
        '/logout': { method: 'POST', definition: logout },
      });
      const first = await fetch(`${baseUrl}/prefs`);
      const lines = first.headers.getSetCookie();
      expect(lines.find((line) => line.startsWith('visits='))).toBe('visits=1; Path=/; HttpOnly; SameSite=Lax');
      const written = setCookies(first);
      expect(written['cart']).toMatch(/^c-42\.[A-Za-z0-9_-]{43}$/);
      expect(lines.find((line) => line.startsWith('cart='))).toContain('Max-Age=60');

      // The signed value the browser sends back reads as the plain value.
      const second = await fetch(`${baseUrl}/prefs`, {
        headers: { Cookie: `visits=${written['visits']}; cart=${encodeURIComponent(written['cart'])}` },
      });
      expect(await second.json()).toEqual({ theme: null, visits: 2, cart: 'c-42' });
      expect(setCookies(second)['cart']).toBeUndefined();

      const cleared = await fetch(`${baseUrl}/logout`, { method: 'POST' });
      expect(cleared.status).toBe(204);
      expect(cleared.headers.getSetCookie()).toEqual(['cart=; Max-Age=0; Path=/; HttpOnly; SameSite=Lax']);
    },
  );

  specTest(
    'a handler cannot write a value that would not read back',
    { feature, requirement, check: 'a-handler-writes-a-declared-cookie-typed-and-signed' },
    async () => {
      const definition = endpoint()
        .cookies({ tags: Optional(String) })
        .handle((ctx) => {
          ctx.setCookie('tags', ['a', 'b'] as unknown as string);
        });
      const baseUrl = await serve({ '/tags': { method: 'GET', definition } });
      const res = await fetch(`${baseUrl}/tags`);
      expect(res.status).toBe(500);
      expect(res.headers.getSetCookie()).toEqual([]);
    },
  );

  specTest(
    'an application that declares a signed cookie without valid secrets fails to start',
    { feature, requirement, check: 'a-handler-writes-a-declared-cookie-typed-and-signed' },
    async () => {
      setSecrets(undefined);
      await expect(serve({ '/prefs': { method: 'GET', definition: prefs } })).rejects.toThrow(
        'cookies.secrets is not set',
      );
      await stopApp();
      setSecrets(['short']);
      await expect(serve({ '/prefs': { method: 'GET', definition: prefs } })).rejects.toThrow(
        'a signing secret needs at least 32',
      );
      await stopApp();

      // A secret removed after start still fails the request that signs, not silently.
      setSecrets([NEW_SECRET]);
      const baseUrl = await serve({ '/prefs': { method: 'GET', definition: prefs } });
      setSecrets(undefined);
      expect((await fetch(`${baseUrl}/prefs`)).status).toBe(500);
    },
  );

  specTest(
    'a handler cannot write an attribute a browser would misread or a cookie it would drop',
    { feature, requirement, check: 'a-handler-writes-a-declared-cookie-typed-and-signed' },
    async () => {
      const write = (options: Record<string, unknown>, value = 'v') =>
        endpoint()
          .cookies({ c: Optional(String) })
          .handle((ctx) => {
            ctx.setCookie('c', value, options);
          });
      const baseUrl = await serve({
        '/path': { method: 'GET', definition: write({ path: '/; Domain=evil.example' }) },
        '/domain': { method: 'GET', definition: write({ domain: 'a.example\r\nX: y' }) },
        '/none': { method: 'GET', definition: write({ sameSite: 'none', secure: false }) },
        '/big': { method: 'GET', definition: write({}, 'x'.repeat(5000)) },
        '/ok': { method: 'GET', definition: write({ sameSite: 'none', secure: true }) },
      });
      for (const path of ['/path', '/domain', '/none', '/big']) {
        const res = await fetch(`${baseUrl}${path}`);
        expect(res.status).toBe(500);
        expect(res.headers.getSetCookie()).toEqual([]);
      }
      expect((await fetch(`${baseUrl}/ok`)).headers.getSetCookie()).toEqual([
        'c=v; Path=/; HttpOnly; Secure; SameSite=None',
      ]);
    },
  );

  specTest(
    'a cookie signed with a secret rotated to second place still verifies',
    { feature, requirement, check: 'a-cookie-signed-with-an-older-secret-verifies' },
    async () => {
      setSecrets([OLD_SECRET]);
      const baseUrl = await serve({ '/prefs': { method: 'GET', definition: prefs } });
      const signedWithOld = setCookies(await fetch(`${baseUrl}/prefs`))['cart'];

      setSecrets([NEW_SECRET, OLD_SECRET]);
      const rotated = await fetch(`${baseUrl}/prefs`, {
        headers: { Cookie: `cart=${encodeURIComponent(signedWithOld)}` },
      });
      expect(((await rotated.json()) as { cart: string | null }).cart).toBe('c-42');

      // Once the old secret is removed, its cookies read as absent and are written again.
      setSecrets([NEW_SECRET]);
      const retired = await fetch(`${baseUrl}/prefs`, {
        headers: { Cookie: `cart=${encodeURIComponent(signedWithOld)}` },
      });
      expect(((await retired.json()) as { cart: string | null }).cart).toBeNull();
      const rewritten = setCookies(retired)['cart'];
      expect(rewritten).not.toBe(signedWithOld);
      expect(rewritten.startsWith('c-42.')).toBe(true);
    },
  );

  specTest(
    'a tampered, unsigned or transplanted signed cookie reads as absent',
    { feature, requirement, check: 'a-tampered-or-unsigned-signed-cookie-reads-as-absent' },
    async () => {
      const required = endpoint()
        .cookies({ cart: String, basket: Optional(String) }, { signed: ['cart', 'basket'] })
        .handle((ctx) => ctx.cookieParams());
      const baseUrl = await serve({
        '/prefs': { method: 'GET', definition: prefs },
        '/required': { method: 'GET', definition: required },
      });
      const signed = setCookies(await fetch(`${baseUrl}/prefs`))['cart'];
      const tag = signed.slice(signed.lastIndexOf('.') + 1);
      const read = async (cookie: string) =>
        ((await (await fetch(`${baseUrl}/prefs`, { headers: { Cookie: cookie } })).json()) as { cart: string | null })
          .cart;

      expect(await read(`cart=${encodeURIComponent(signed)}`)).toBe('c-42');
      expect(await read(`cart=${encodeURIComponent(`c-43.${tag}`)}`)).toBeNull();
      expect(await read(`cart=${encodeURIComponent(`c-42.${tag.slice(0, -1)}A`)}`)).toBeNull();
      expect(await read('cart=c-42')).toBeNull();
      // One tag has one spelling: a non-canonical base64url form of it does not verify.
      expect(await read(`cart=${encodeURIComponent(`c-42.${tag.replace(/_/g, '/').replace(/-/g, '+')}`)}`)).toBe(
        /[-_]/.test(tag) ? null : 'c-42',
      );
      const last = tag.at(-1) ?? 'A';
      const sibling = 'AEIMQUYcgkosw048'.includes(last) ? String.fromCharCode(last.charCodeAt(0) + 1) : 'A';
      expect(await read(`cart=${encodeURIComponent(`c-42.${tag.slice(0, -1)}${sibling}`)}`)).toBeNull();
      expect(await read('cart=')).toBeNull();

      // A required signed cookie that does not verify answers 400, as a missing one does.
      expect((await fetch(`${baseUrl}/required`, { headers: { Cookie: 'cart=c-42' } })).status).toBe(400);
      const ok = await fetch(`${baseUrl}/required`, { headers: { Cookie: `cart=${encodeURIComponent(signed)}` } });
      expect(await ok.json()).toEqual({ cart: 'c-42' });
      // The signature covers the name: a value signed as cart does not verify as basket.
      const moved = await fetch(`${baseUrl}/required`, {
        headers: { Cookie: `cart=${encodeURIComponent(signed)}; basket=${encodeURIComponent(signed)}` },
      });
      expect(await moved.json()).toEqual({ cart: 'c-42' });
    },
  );

  specTest(
    'a declaration refuses an invalid cookie name, a signed name outside the schema and a stream',
    { feature, requirement, check: 'a-declared-cookie-is-validated-and-typed' },
    async () => {
      const { Stream } = await import('@putnami/runtime');
      expect(() => endpoint().cookies({ 'bad name': String })).toThrow('is not a valid cookie name');
      expect(() => endpoint().cookies({ cart: String }, { signed: ['basket' as 'cart'] })).toThrow(
        'the signed cookie "basket" is not in the schema',
      );
      expect(() =>
        endpoint()
          .cookies({ cart: String })
          .returns(Stream({ event: String }))
          .handle(() => undefined),
      ).toThrow('.cookies() is accepted on a unary endpoint only');
      const plain = endpoint().handle(() => undefined);
      expect(plain.schemas?.cookies).toBeUndefined();
      expect(plain.handler.name).not.toBe('cookieValidation');
    },
  );

  specTest(
    'the OpenAPI document publishes declared cookies as cookie parameters, except in a first-party contract',
    { feature, requirement, check: 'the-contract-publishes-cookie-parameters' },
    () => {
      const standard = endpoint()
        .cookies(z.object({ lang: z.enum(['en', 'fr']).optional() }))
        .handle(() => undefined);
      const route = (path: string, definition: EndpointDefinition): DiscoveredRoute =>
        ({ method: 'GET', path, schemas: definition.schemas }) as DiscoveredRoute;
      const doc = generateOpenApiSpec([route('/prefs', prefs), route('/lang', standard)], {
        info: { title: 'Shop', version: '1.0.0' },
      });
      expect(doc.paths['/prefs']['get'].parameters).toEqual([
        { name: 'theme', in: 'cookie', required: false, schema: { type: 'string', enum: ['light', 'dark'] } },
        expect.objectContaining({ name: 'visits', in: 'cookie', required: false }),
        { name: 'cart', in: 'cookie', required: false, schema: { type: 'string' } },
      ]);
      expect(doc.paths['/lang']['get'].parameters).toEqual([
        { name: 'lang', in: 'cookie', required: false, schema: { type: 'string', enum: ['en', 'fr'] } },
      ]);

      const contracted = generateOpenApiSpec(
        [
          {
            ...route('/prefs', prefs),
            meta: { client: { security: { alternatives: [{ allOf: [] }] } } },
          } as DiscoveredRoute,
        ],
        {
          info: { title: 'Shop', version: '1.0.0' },
          client: { service: { id: 'shop', audience: 'api://shop' }, credentials: {} },
        },
      );
      expect(contracted.paths['/prefs']['get'].parameters).toBeUndefined();
    },
  );
});
