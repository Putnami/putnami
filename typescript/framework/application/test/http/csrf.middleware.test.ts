import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { CSRF_TOKEN_CONTEXT_KEY, type CsrfOptions, maskCsrfToken } from '../../src/http/csrf.middleware';
import { http } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';
import { application } from '../../src/application';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route';

const matchingToken = {
  feature: 'typescript/authentication-authorization',
  requirement: 'cross-site-request-forgery',
  check: 'an-unsafe-request-needs-a-matching-csrf-token',
};
const apiExempt = {
  feature: 'typescript/authentication-authorization',
  requirement: 'cross-site-request-forgery',
  check: 'api-routes-are-csrf-exempt-unless-they-opt-in',
};
const maskedToken = {
  feature: 'typescript/authentication-authorization',
  requirement: 'cross-site-request-forgery',
  check: 'a-masked-csrf-token-is-accepted-and-a-tampered-one-refused',
};
const oversizedForm = {
  feature: 'typescript/authentication-authorization',
  requirement: 'cross-site-request-forgery',
  check: 'an-oversized-form-body-is-refused-first',
};

describe('CsrfMiddleware', () => {
  it('should allow safe methods (GET) without a token', async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/data', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/data`);
    expect(res.status).toBe(200);

    // Should set the CSRF cookie
    const setCookie = res.headers.get('Set-Cookie');
    expect(setCookie).toContain('_csrf=');
    expect(setCookie).toContain('SameSite=Strict');
    expect(setCookie).toContain('Secure');

    await app.stop();
  });

  it('should preserve an explicit secure: false override for local HTTP development', async () => {
    const httpPlugin = http({ port: 0, csrf: { secure: false } });
    httpPlugin.get('/data', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/data`);
    expect(res.status).toBe(200);

    const setCookie = res.headers.get('Set-Cookie');
    expect(setCookie).toContain('_csrf=');
    expect(setCookie).not.toContain('Secure');

    await app.stop();
  });

  specTest('should reject POST without CSRF token', matchingToken, async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.post('/submit', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ data: 'test' }),
    });
    expect(res.status).toBe(403);
    const body = await res.json();
    expect(body.error).toBe('CSRF token mismatch');

    await app.stop();
  });

  specTest('should accept POST with valid CSRF token', matchingToken, async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // First GET to obtain the CSRF cookie
    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const csrfToken = tokenMatch?.[1];

    // POST with the token in header and cookie
    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Cookie: `_csrf=${csrfToken}`,
        'X-CSRF-Token': csrfToken ?? '',
      },
      body: JSON.stringify({ data: 'test' }),
    });
    expect(postRes.status).toBe(200);
    expect(postRes.headers.get('Set-Cookie')).toBeNull();
    const body = await postRes.json();
    expect(body.submitted).toBe(true);

    await app.stop();
  });

  it('should reuse a valid incoming token without rewriting the cookie on concurrent requests', async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    const tokenResponse = (ctx: unknown) =>
      HttpResponse.json({ token: (ctx as Record<string, unknown>)[CSRF_TOKEN_CONTEXT_KEY] ?? null });
    httpPlugin.get('/form', tokenResponse);
    httpPlugin.get('/prefetch', tokenResponse);

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const first = await fetch(`${baseUrl}/form`);
    const token = first.headers.get('Set-Cookie')?.match(/_csrf=([^;]+)/)?.[1];
    expect(token).toBeTruthy();

    const [form, prefetch] = await Promise.all(
      ['/form', '/prefetch'].map((path) =>
        fetch(`${baseUrl}${path}`, {
          headers: { Cookie: `_csrf=${token}` },
        }),
      ),
    );

    for (const res of [form, prefetch]) {
      expect(res.status).toBe(200);
      expect(res.headers.get('Set-Cookie')).toBeNull();
      expect((await res.json()).token).toBe(token);
    }

    await app.stop();
  });

  it('should replace an invalid signed cookie on a safe request', async () => {
    const httpPlugin = http({ port: 0, csrf: { secret: 'super-secret' } });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/form`, {
      headers: { Cookie: '_csrf=forged.invalid' },
    });

    expect(res.status).toBe(200);
    const setCookie = res.headers.get('Set-Cookie');
    expect(setCookie).toContain('_csrf=');
    expect(setCookie).not.toContain('forged.invalid');

    await app.stop();
  });

  specTest('should reject POST with mismatched CSRF token', matchingToken, async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.post('/submit', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Cookie: '_csrf=validtoken',
        'X-CSRF-Token': 'wrongtoken',
      },
      body: JSON.stringify({ data: 'test' }),
    });
    expect(res.status).toBe(403);

    await app.stop();
  });

  it('should support custom cookie and header names', async () => {
    const httpPlugin = http({ port: 0, csrf: { cookieName: 'my-csrf', headerName: 'X-My-Token' } });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/my-csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const token = tokenMatch?.[1];

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Cookie: `my-csrf=${token}`,
        'X-My-Token': token ?? '',
      },
      body: JSON.stringify({}),
    });
    expect(postRes.status).toBe(200);
    expect(postRes.headers.get('Set-Cookie')).toBeNull();

    await app.stop();
  });

  it('should accept signed cookie tokens', async () => {
    const httpPlugin = http({ port: 0, csrf: { secret: 'super-secret' } });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const signedToken = tokenMatch?.[1] || '';
    const rawToken = signedToken.split('.')[0];

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Cookie: `_csrf=${signedToken}`,
        'X-CSRF-Token': rawToken,
      },
      body: JSON.stringify({}),
    });
    expect(postRes.status).toBe(200);
    expect(postRes.headers.get('Set-Cookie')).toBeNull();

    await app.stop();
  });

  it('should skip CSRF validation for routes with csrfExempt option', async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.post('/token', () => HttpResponse.json({ access_token: 'abc' }), { csrfExempt: true });
    httpPlugin.post('/introspect', () => HttpResponse.json({ active: true }), { csrfExempt: true });
    httpPlugin.post('/submit', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // csrfExempt routes should succeed without CSRF token
    const tokenRes = await fetch(`${baseUrl}/token`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ grant_type: 'authorization_code' }),
    });
    expect(tokenRes.status).toBe(200);
    expect((await tokenRes.json()).access_token).toBe('abc');

    // No CSRF cookie should be set on exempt routes
    expect(tokenRes.headers.get('Set-Cookie')).toBeNull();

    const introspectRes = await fetch(`${baseUrl}/introspect`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: 'abc' }),
    });
    expect(introspectRes.status).toBe(200);

    // Non-exempt route should still require CSRF token
    const submitRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
    expect(submitRes.status).toBe(403);

    await app.stop();
  });

  it('should let the router return 404 for an unmatched unsafe request', async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/known', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/definitely-not-a-route`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });

    expect(res.status).toBe(404);
    expect(res.headers.get('Set-Cookie')).toBeNull();

    await app.stop();
  });

  specTest('should automatically exempt api() routes from CSRF validation', apiExempt, async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.post('/consent', () => HttpResponse.json({ ok: true }));

    const apiPlugin = api({ autoScan: false });
    apiPlugin.register('/token', { POST: endpoint(() => ({ access_token: 'abc' })) }, 'POST');
    apiPlugin.register('/revoke', { POST: endpoint(() => ({ revoked: true })) }, 'POST');

    const app = application().use(httpPlugin).use(apiPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // api() routes should bypass CSRF without any token
    const tokenRes = await fetch(`${baseUrl}/token`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ grant_type: 'authorization_code' }),
    });
    expect(tokenRes.status).toBe(200);

    const revokeRes = await fetch(`${baseUrl}/revoke`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
    expect(revokeRes.status).toBe(200);

    // http() route should still require CSRF token
    const consentRes = await fetch(`${baseUrl}/consent`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
    expect(consentRes.status).toBe(403);

    await app.stop();
  });

  specTest('enforces CSRF on api() routes when opted in with api({ csrf: true })', apiExempt, async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));

    const apiPlugin = api({ autoScan: false, csrf: true });
    apiPlugin.register('/orders', { POST: endpoint(() => ({ created: true })) }, 'POST');

    const app = application().use(httpPlugin).use(apiPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // Without a token the opted-in api() route is now rejected.
    const noTokenRes = await fetch(`${baseUrl}/orders`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
    expect(noTokenRes.status).toBe(403);

    // Obtain a token from a safe request, then the POST succeeds.
    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const csrfToken = setCookie.match(/_csrf=([^;]+)/)?.[1];
    expect(csrfToken).toBeTruthy();

    const okRes = await fetch(`${baseUrl}/orders`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Cookie: `_csrf=${csrfToken}`,
        'X-CSRF-Token': csrfToken as string,
      },
      body: JSON.stringify({}),
    });
    expect(okRes.status).toBe(200);

    await app.stop();
  });

  it('should accept POST with CSRF token in form body field', async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // First GET to obtain the CSRF cookie
    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const csrfToken = tokenMatch?.[1];

    // POST with the token in form body (no header) — simulates plain HTML form submission
    const formBody = new URLSearchParams();
    formBody.set('_csrf', csrfToken!);
    formBody.set('name', 'test');

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: `_csrf=${csrfToken}`,
      },
      body: formBody.toString(),
    });
    expect(postRes.status).toBe(200);
    const body = await postRes.json();
    expect(body.submitted).toBe(true);

    await app.stop();
  });

  it('should accept POST with CSRF form token when Content-Type has a no-space charset param', async () => {
    // Regression: media-type parsing must not require '; ' before params, else
    // `application/x-www-form-urlencoded;charset=utf-8` is not recognised as a
    // form body and the token is never extracted.
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const csrfToken = tokenMatch?.[1];

    const formBody = new URLSearchParams();
    formBody.set('_csrf', csrfToken!);
    formBody.set('name', 'test');

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded;charset=utf-8',
        Cookie: `_csrf=${csrfToken}`,
      },
      body: formBody.toString(),
    });
    expect(postRes.status).toBe(200);
    const body = await postRes.json();
    expect(body.submitted).toBe(true);

    await app.stop();
  });

  specTest('should reject POST with wrong CSRF token in form body field', matchingToken, async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // First GET to obtain the CSRF cookie
    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const csrfToken = tokenMatch?.[1];

    // POST with wrong token in form body
    const formBody = new URLSearchParams();
    formBody.set('_csrf', 'wrong-token');

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: `_csrf=${csrfToken}`,
      },
      body: formBody.toString(),
    });
    expect(postRes.status).toBe(403);

    await app.stop();
  });

  it('should prefer header token over form body field', async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // First GET to obtain the CSRF cookie
    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const csrfToken = tokenMatch?.[1];

    // POST with valid header but wrong body — header should take precedence
    const formBody = new URLSearchParams();
    formBody.set('_csrf', 'wrong-token');

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: `_csrf=${csrfToken}`,
        'X-CSRF-Token': csrfToken ?? '',
      },
      body: formBody.toString(),
    });
    expect(postRes.status).toBe(200);

    await app.stop();
  });

  it('should support custom fieldName for form body token', async () => {
    const httpPlugin = http({ port: 0, csrf: { fieldName: 'csrf_token' } });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    const csrfToken = tokenMatch?.[1];

    // POST with custom field name
    const formBody = new URLSearchParams();
    formBody.set('csrf_token', csrfToken!);

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: `_csrf=${csrfToken}`,
      },
      body: formBody.toString(),
    });
    expect(postRes.status).toBe(200);

    await app.stop();
  });

  specTest('should reject oversized form bodies with 413 before extracting the CSRF token', oversizedForm, async () => {
    const httpPlugin = http({ port: 0, csrf: true, maxBodySizeBytes: 1024 });
    let handlerCalled = false;
    httpPlugin.post('/submit', () => {
      handlerCalled = true;
      return HttpResponse.json({ submitted: true });
    });

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // A cookie token (any value without a secret) reaches the form-token
    // extraction path when no header token is sent — the pre-fix code would
    // buffer the whole body via formData() here.
    const formBody = new URLSearchParams();
    formBody.set('_csrf', 'sometoken');
    formBody.set('payload', 'x'.repeat(4096));

    const res = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: '_csrf=sometoken',
      },
      body: formBody.toString(),
    });

    // Same behavior as parseBody's maxBodySizeBytes guard: 413 Payload Too
    // Large — not a 403 CSRF mismatch after buffering the oversized body.
    expect(res.status).toBe(413);
    expect(await res.text()).toContain('Payload Too Large');
    expect(handlerCalled).toBe(false);

    await app.stop();
  });

  it('should honour a CsrfOptions maxBodySizeBytes override for form-token extraction', async () => {
    // Server default limit (1 MiB) stays in place; the CSRF-level override is
    // stricter and must win for the form-token extraction path.
    const httpPlugin = http({ port: 0, csrf: { maxBodySizeBytes: 512 } });
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    const formBody = new URLSearchParams();
    formBody.set('_csrf', 'sometoken');
    formBody.set('payload', 'x'.repeat(2048));

    const res = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: '_csrf=sometoken',
      },
      body: formBody.toString(),
    });
    expect(res.status).toBe(413);

    await app.stop();
  });

  it('should still accept form-body tokens within maxBodySizeBytes', async () => {
    const httpPlugin = http({ port: 0, csrf: true, maxBodySizeBytes: 1024 });
    httpPlugin.get('/form', () => HttpResponse.json({ ok: true }));
    httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    const getRes = await fetch(`${baseUrl}/form`);
    const setCookie = getRes.headers.get('Set-Cookie') || '';
    const csrfToken = setCookie.match(/_csrf=([^;]+)/)?.[1];
    expect(csrfToken).toBeTruthy();

    const formBody = new URLSearchParams();
    formBody.set('_csrf', csrfToken!);

    const postRes = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: `_csrf=${csrfToken}`,
      },
      body: formBody.toString(),
    });
    expect(postRes.status).toBe(200);
    expect((await postRes.json()).submitted).toBe(true);

    await app.stop();
  });

  it('should reject when using memory store without issued token', async () => {
    const httpPlugin = http({ port: 0, csrf: { storage: 'memory' } });
    httpPlugin.post('/submit', () => HttpResponse.json({ ok: true }));

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/submit`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Cookie: '_csrf=random',
        'X-CSRF-Token': 'random',
      },
      body: JSON.stringify({}),
    });
    expect(res.status).toBe(403);

    await app.stop();
  });

  it('publishes the effective token on the request context for SSR renderers', async () => {
    const httpPlugin = http({ port: 0, csrf: true });
    httpPlugin.get('/form', (ctx) =>
      HttpResponse.json({ token: (ctx as unknown as Record<string, unknown>)[CSRF_TOKEN_CONTEXT_KEY] ?? null }),
    );

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

    // First visit: the request carries no cookie yet, but the published token
    // must be the one this response's Set-Cookie establishes — this is what
    // lets SSR render a working <CsrfInput /> on the very first response.
    const first = await fetch(`${baseUrl}/form`);
    const firstBody = await first.json();
    const setCookie = first.headers.get('Set-Cookie') || '';
    const tokenMatch = setCookie.match(/_csrf=([^;]+)/);
    expect(tokenMatch).toBeTruthy();
    expect(firstBody.token).toBe(tokenMatch?.[1]);

    // Return visit with the cookie: the published token is the cookie's token.
    const second = await fetch(`${baseUrl}/form`, { headers: { Cookie: `_csrf=${firstBody.token}` } });
    const secondBody = await second.json();
    expect(secondBody.token).toBe(firstBody.token);

    await app.stop();
  });

  describe('a token masked per response', () => {
    /** A server whose page answers its token masked, as a renderer embeds it. */
    async function serve(csrf: true | CsrfOptions) {
      const httpPlugin = http({ port: 0, csrf });
      httpPlugin.get('/form', (ctx) => {
        const token = (ctx as unknown as Record<string, unknown>)[CSRF_TOKEN_CONTEXT_KEY] as string;
        return HttpResponse.json({ masked: maskCsrfToken(token) });
      });
      httpPlugin.post('/submit', () => HttpResponse.json({ submitted: true }));
      const app = application().use(httpPlugin);
      await app.start();
      const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
      return { app, baseUrl };
    }

    /** Opens the page; answers the cookie the client holds and the masked value the page carried. */
    async function open(baseUrl: string, cookie?: string): Promise<{ cookie: string; masked: string }> {
      const res = await fetch(`${baseUrl}/form`, cookie ? { headers: { Cookie: `_csrf=${cookie}` } } : {});
      const set = /_csrf=([^;]+)/.exec(res.headers.get('Set-Cookie') ?? '')?.[1];
      const { masked } = (await res.json()) as { masked: string };
      return { cookie: set ?? (cookie as string), masked };
    }

    function postHeader(baseUrl: string, cookie: string, value: string) {
      return fetch(`${baseUrl}/submit`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Cookie: `_csrf=${cookie}`, 'X-CSRF-Token': value },
        body: '{}',
      });
    }

    function postField(baseUrl: string, cookie: string, value: string) {
      return fetch(`${baseUrl}/submit`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', Cookie: `_csrf=${cookie}` },
        body: new URLSearchParams({ _csrf: value }),
      });
    }

    function tamper(masked: string): string {
      const bytes = Buffer.from(masked, 'base64url');
      bytes[bytes.length - 1] = (bytes[bytes.length - 1] as number) ^ 1;
      return bytes.toString('base64url');
    }

    it('masks the same token differently on each call, 171 characters for the default token', () => {
      const token = 'ab'.repeat(32);
      const first = maskCsrfToken(token);
      const second = maskCsrfToken(token);
      expect(first).not.toBe(second);
      expect(first).toHaveLength(171);
      expect(first).toMatch(/^[A-Za-z0-9_-]+$/);
    });

    for (const [mode, csrf] of [
      ['the default cookie', true],
      ['a signed cookie', { secret: 'super-secret' }],
      ['the memory store', { storage: 'memory' }],
    ] as const) {
      specTest(`accepts each response's mask by header and by field, with ${mode}`, maskedToken, async () => {
        const { app, baseUrl } = await serve(csrf);
        try {
          const first = await open(baseUrl);
          const second = await open(baseUrl, first.cookie);
          expect(second.cookie).toBe(first.cookie);
          expect(second.masked).not.toBe(first.masked);

          expect((await postHeader(baseUrl, first.cookie, first.masked)).status).toBe(200);
          expect((await postField(baseUrl, first.cookie, second.masked)).status).toBe(200);
        } finally {
          await app.stop();
        }
      });
    }

    specTest('accepts a mask with a custom store', maskedToken, async () => {
      const issued = new Map<string, number>();
      const store = {
        get: (token: string) => (issued.has(token) ? { expiresAt: issued.get(token) } : undefined),
        set: (token: string, entry: { expiresAt?: number }) => {
          issued.set(token, entry.expiresAt ?? Date.now() + 60_000);
        },
      };
      const { app, baseUrl } = await serve({ store });
      try {
        const { cookie, masked } = await open(baseUrl);
        expect(issued.has(cookie)).toBe(true);
        expect((await postField(baseUrl, cookie, masked)).status).toBe(200);
        expect((await postHeader(baseUrl, cookie, tamper(masked))).status).toBe(403);
      } finally {
        await app.stop();
      }
    });

    specTest('still accepts the raw token a client reads from the cookie', maskedToken, async () => {
      const { app, baseUrl } = await serve(true);
      try {
        const { cookie } = await open(baseUrl);
        expect((await postHeader(baseUrl, cookie, cookie)).status).toBe(200);
        expect((await postField(baseUrl, cookie, cookie)).status).toBe(200);
      } finally {
        await app.stop();
      }
    });

    specTest('refuses a tampered, malformed or foreign mask with 403', maskedToken, async () => {
      const { app, baseUrl } = await serve(true);
      try {
        const { cookie, masked } = await open(baseUrl);
        const other = await open(baseUrl);
        for (const value of [tamper(masked), masked.slice(1), `${masked}!`, 'A', other.masked]) {
          expect((await postHeader(baseUrl, cookie, value)).status).toBe(403);
          expect((await postField(baseUrl, cookie, value)).status).toBe(403);
        }
      } finally {
        await app.stop();
      }
    });

    specTest('masks a token that is not hex, as a client or a custom store sets it', maskedToken, async () => {
      const { app, baseUrl } = await serve(true);
      try {
        const { masked } = await open(baseUrl, 'qa-token');
        expect(masked).not.toContain('qa-token');
        expect((await postField(baseUrl, 'qa-token', masked)).status).toBe(200);
        expect((await postField(baseUrl, 'other-token', masked)).status).toBe(403);
      } finally {
        await app.stop();
      }
    });
  });
});
