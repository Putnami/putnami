import { describe, expect, it } from 'bun:test';
import {
  HttpResponse,
  json,
  badRequest,
  unauthorized,
  forbidden,
  notFound,
  internalServerError,
} from '../../src/http/http-response';

describe('HttpResponse.json()', () => {
  it('should set Content-Type to application/json', () => {
    const res = HttpResponse.json({ ok: true });
    expect(res.getHeader('Content-Type')).toBe('application/json');
  });

  it('should default status to 200', () => {
    const res = HttpResponse.json({ ok: true });
    expect(res.status).toBe(200);
  });

  it('should allow overriding status', () => {
    const res = HttpResponse.json({ error: 'not found' }, { status: 404 });
    expect(res.status).toBe(404);
  });

  it('should preserve caller-provided headers (record form)', () => {
    const res = HttpResponse.json({ ok: true }, { headers: { 'Cache-Control': 'no-store', 'X-Custom': 'value' } });
    expect(res.getHeader('Cache-Control')).toBe('no-store');
    expect(res.getHeader('X-Custom')).toBe('value');
    expect(res.getHeader('Content-Type')).toBe('application/json');
  });

  it('should preserve caller-provided headers (tuple array form)', () => {
    const res = HttpResponse.json(
      { ok: true },
      {
        headers: [
          ['Cache-Control', 'no-store'],
          ['X-Custom', 'value'],
        ],
      },
    );
    expect(res.getHeader('Cache-Control')).toBe('no-store');
    expect(res.getHeader('X-Custom')).toBe('value');
    expect(res.getHeader('Content-Type')).toBe('application/json');
  });

  it('should let Content-Type: application/json win over caller Content-Type', () => {
    const res = HttpResponse.json({ ok: true }, { headers: { 'Content-Type': 'text/plain' } });
    expect(res.getHeader('Content-Type')).toBe('application/json');
  });

  it('should expose rawData()', () => {
    const data = { id: 1, name: 'test' };
    const res = HttpResponse.json(data);
    expect(res.rawData()).toBe(data);
  });
});

describe('json() standalone function', () => {
  it('should delegate to HttpResponse.json()', () => {
    const res = json({ ok: true }, { status: 201, headers: { 'X-Req-Id': '123' } });
    expect(res.status).toBe(201);
    expect(res.getHeader('X-Req-Id')).toBe('123');
    expect(res.getHeader('Content-Type')).toBe('application/json');
  });
});

describe('error helpers with optional body', () => {
  it('should return default body when no argument', () => {
    expect(badRequest().status).toBe(400);
    expect(badRequest().rawData()).toEqual({ error: 'Bad Request' });

    expect(unauthorized().status).toBe(401);
    expect(unauthorized().rawData()).toEqual({ error: 'Unauthorized' });

    expect(forbidden().status).toBe(403);
    expect(forbidden().rawData()).toEqual({ error: 'Forbidden' });

    expect(notFound().status).toBe(404);
    expect(notFound().rawData()).toEqual({ error: 'Not Found' });

    expect(internalServerError().status).toBe(500);
    expect(internalServerError().rawData()).toEqual({ error: 'Internal Server Error' });
  });

  it('should use custom body when provided', () => {
    const body = { error: 'invalid_client', error_description: 'Invalid credentials' };
    const res = unauthorized(body);
    expect(res.status).toBe(401);
    expect(res.rawData()).toEqual(body);
  });

  it('should work with static methods too', () => {
    const body = { error: 'access_denied', reason: 'scope mismatch' };
    const res = HttpResponse.forbidden(body);
    expect(res.status).toBe(403);
    expect(res.rawData()).toEqual(body);
  });
});

describe('new HttpResponse(body, { headers })', () => {
  const forms: [string, () => Headers | [string, string][]][] = [
    [
      'a Headers instance',
      () => {
        const headers = new Headers({ 'content-type': 'text/event-stream', 'x-stream': 'v1' });
        headers.append('set-cookie', 'a=1; Path=/');
        headers.append('set-cookie', 'b=2; Path=/');
        return headers;
      },
    ],
    [
      'an array of pairs',
      () => [
        ['content-type', 'text/event-stream'],
        ['x-stream', 'v1'],
        ['set-cookie', 'a=1; Path=/'],
        ['set-cookie', 'b=2; Path=/'],
      ],
    ],
  ];

  for (const [form, make] of forms) {
    it(`answers with every header of ${form}, each Set-Cookie included`, async () => {
      const res = new HttpResponse('data', { status: 201, headers: make() }).get();
      expect(res.status).toBe(201);
      expect(res.headers.get('content-type')).toBe('text/event-stream');
      expect(res.headers.get('x-stream')).toBe('v1');
      expect(res.headers.getSetCookie()).toEqual(['a=1; Path=/', 'b=2; Path=/']);
      expect(await res.text()).toBe('data');
    });
  }

  it('answers with every header of a plain object', () => {
    const res = new HttpResponse('data', {
      headers: { 'content-type': 'text/plain', 'set-cookie': 'a=1; Path=/' },
    }).get();
    expect(res.headers.get('content-type')).toBe('text/plain');
    expect(res.headers.getSetCookie()).toEqual(['a=1; Path=/']);
  });

  it('keeps the headers and the status text of a Response passed as an init', async () => {
    const upstream = new Response('streamed', {
      status: 202,
      statusText: 'Accepted Later',
      headers: [
        ['x-vercel-ai-ui-message-stream', 'v1'],
        ['set-cookie', 'a=1'],
        ['set-cookie', 'b=2'],
      ],
    });
    const res = new HttpResponse(upstream.body ?? undefined, {
      status: upstream.status,
      statusText: upstream.statusText,
      headers: upstream.headers,
    }).get();
    expect(res.status).toBe(202);
    expect(res.statusText).toBe('Accepted Later');
    expect(res.headers.get('x-vercel-ai-ui-message-stream')).toBe('v1');
    expect(res.headers.getSetCookie()).toEqual(['a=1', 'b=2']);
    expect(await res.text()).toBe('streamed');
  });

  it('replaces a header of a Headers init whatever the case of its name', () => {
    const res = new HttpResponse('data', { headers: new Headers({ 'Cache-Control': 'no-store' }) });
    res.setHeader('Cache-Control', 'public, max-age=60');
    expect(res.getHeaders('cache-control')).toEqual(['public, max-age=60']);
  });

  it('answers the body and the status text a redirect is given, and none by default', async () => {
    const moved = new HttpResponse('see /x', { status: 302, statusText: 'Moved', headers: { Location: '/x' } }).get();
    expect(moved.status).toBe(302);
    expect(moved.statusText).toBe('Moved');
    expect(moved.headers.get('location')).toBe('/x');
    expect(await moved.text()).toBe('see /x');
    expect(HttpResponse.redirect('/x').get().body).toBeNull();
  });

  it('gives another status its own reason phrase', () => {
    const res = new HttpResponse('data', { status: 202, statusText: 'Accepted Later' });
    expect(res.withStatus(202).get().statusText).toBe('Accepted Later');
    expect(res.withStatus(500).get().statusText).not.toBe('Accepted Later');
  });

  it('keeps every Set-Cookie of a Headers passed to HttpResponse.json()', () => {
    const headers = new Headers({ 'content-type': 'text/plain' });
    headers.append('set-cookie', 'a=1');
    headers.append('set-cookie', 'b=2');
    const res = HttpResponse.json({ ok: true }, { headers }).get();
    expect(res.headers.get('content-type')).toBe('application/json');
    expect(res.headers.getSetCookie()).toEqual(['a=1', 'b=2']);
  });

  it('keeps the status text HttpResponse.json() is given, with or without headers', () => {
    expect(HttpResponse.json({}, { status: 418, statusText: 'Teapot' }).get().statusText).toBe('Teapot');
    expect(HttpResponse.json({}, { status: 418, statusText: 'Teapot', headers: {} }).get().statusText).toBe('Teapot');
    expect(
      HttpResponse.json({}, { headers: null as never })
        .get()
        .headers.get('content-type'),
    ).toBe('application/json');
  });
});
