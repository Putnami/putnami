import { describe, expect, it } from 'bun:test';
import { buildHttpContext } from '../../src/http/http-context.builder';
import type { HttpRequestContextInternal } from '../../src/http/http-context.type';
import { HttpResponse } from '../../src/http/http-response';
import { SecurityHeadersMiddleware } from '../../src/http/security-headers.middleware';

const HSTS = 'Strict-Transport-Security';

/** A real request context for `url`, with `headers` on its request. */
function context(url: string, headers?: Record<string, string>): HttpRequestContextInternal {
  return buildHttpContext<HttpRequestContextInternal>({ req: new Request(url, { headers }), url, method: 'GET' });
}

async function headersOf(ctx: HttpRequestContextInternal): Promise<HttpResponse | undefined> {
  return SecurityHeadersMiddleware()(ctx, async () => HttpResponse.json({ ok: true }));
}

describe('SecurityHeadersMiddleware on a real request context', () => {
  it('sends HSTS for an https URL', async () => {
    const response = await headersOf(context('https://example.com/tasks'));
    expect(response?.getHeader(HSTS)).toBe('max-age=31536000; includeSubDomains');
    expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
  });

  it('sends HSTS for a plaintext URL a proxy forwarded as https', async () => {
    const response = await headersOf(context('http://example.com/tasks', { 'x-forwarded-proto': 'https' }));
    expect(response?.getHeader(HSTS)).toBe('max-age=31536000; includeSubDomains');
  });

  it('sends no HSTS for a plaintext URL, or one forwarded as http', async () => {
    expect((await headersOf(context('http://example.com/tasks')))?.getHeader(HSTS)).toBeUndefined();
    const forwarded = context('http://example.com/tasks', { 'x-forwarded-proto': 'http' });
    const response = await headersOf(forwarded);
    expect(response?.getHeader(HSTS)).toBeUndefined();
    expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
  });

  it('answers the same once the request built its URL scanner or its secured accessor', async () => {
    for (const build of [(c: HttpRequestContextInternal) => c.path(), (c: HttpRequestContextInternal) => c.secured()]) {
      const https = context('https://example.com/tasks');
      build(https);
      expect((await headersOf(https))?.getHeader(HSTS)).toBeDefined();

      const forwarded = context('http://example.com/tasks', { 'x-forwarded-proto': 'https' });
      build(forwarded);
      expect((await headersOf(forwarded))?.getHeader(HSTS)).toBeDefined();

      const plain = context('http://example.com/tasks');
      build(plain);
      expect((await headersOf(plain))?.getHeader(HSTS)).toBeUndefined();
    }
  });

  it('answers for a context that replaced its secured accessor', async () => {
    const ctx = context('http://example.com/tasks');
    ctx.secured = () => true;
    expect((await headersOf(ctx))?.getHeader(HSTS)).toBeDefined();
  });
});

/** A request that counts the reads of its native `headers`, which Bun builds on the first read. */
function countingContext(url: string): { ctx: HttpRequestContextInternal; reads: { headers: number } } {
  const target = new Request(url);
  const reads = { headers: 0 };
  const req = new Proxy(target, {
    get(request, key) {
      if (key === 'headers') reads.headers++;
      const value = Reflect.get(request, key, request);
      return typeof value === 'function' ? value.bind(request) : value;
    },
  });
  return { ctx: buildHttpContext<HttpRequestContextInternal>({ req, url, method: 'GET' }), reads };
}

describe('SecurityHeadersMiddleware with HSTS off', () => {
  const noHsts = SecurityHeadersMiddleware({ strictTransportSecurity: false });

  it('reads no request header for a JSON answer or another answer', async () => {
    for (const answer of [
      () => HttpResponse.json({ ok: true }),
      () => new HttpResponse('<p>ok</p>', { headers: { 'Content-Type': 'text/html' } }),
    ]) {
      const { ctx, reads } = countingContext('http://example.com/tasks');
      const response = await noHsts(ctx, async () => answer());
      expect(response?.getHeader(HSTS)).toBeUndefined();
      expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
      expect(reads.headers).toBe(0);
    }
  });

  it('sends no HSTS over HTTPS', async () => {
    const response = await noHsts(context('https://example.com/tasks'), async () => HttpResponse.json({ ok: true }));
    expect(response?.getHeader(HSTS)).toBeUndefined();
    expect(response?.getHeader('Content-Security-Policy')).toBe("frame-ancestors 'none'");
  });
});
