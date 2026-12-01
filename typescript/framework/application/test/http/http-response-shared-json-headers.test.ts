import { describe, expect, it } from 'bun:test';
import { HttpResponse } from '../../src/http/http-response';

describe('HttpResponse.json headers, without the security middleware', () => {
  it('copies the shared header list on setHeader, so a second response does not get the header', () => {
    const first = HttpResponse.json({ n: 1 });
    first.setHeader('X-Correlation-ID', 'abc');
    expect(first.getHeader('X-Correlation-ID')).toBe('abc');

    const second = HttpResponse.json({ n: 2 });
    expect(second.getHeader('X-Correlation-ID')).toBeUndefined();

    const sentFirst = first.get().headers;
    expect(sentFirst.get('x-correlation-id')).toBe('abc');
    expect(sentFirst.get('content-type')).toContain('application/json');
    const sentSecond = second.get().headers;
    expect(sentSecond.get('x-correlation-id')).toBeNull();
    expect(sentSecond.get('content-type')).toContain('application/json');
  });

  it('copies the shared header list on pushHeader, so a second response does not get the header', () => {
    const first = HttpResponse.json({ n: 1 });
    first.pushHeader('Set-Cookie', 'a=1');
    const second = HttpResponse.json({ n: 2 });

    expect(second.getHeaderEntries()).toHaveLength(first.getHeaderEntries().length - 1);
    expect(first.get().headers.get('set-cookie')).toBe('a=1');
    expect(second.get().headers.get('set-cookie')).toBeNull();
  });

  it('keeps a header set on one sent response from reaching the next', () => {
    const sent = HttpResponse.json({ n: 1 }).get();
    sent.headers.set('X-Late', '1');
    const next = HttpResponse.json({ n: 2 }).get().headers;
    expect(next.get('x-late')).toBeNull();
    expect([...next.keys()]).toEqual(['content-type']);
  });

  it('keeps a content type it replaces from reaching the next response', () => {
    const first = HttpResponse.json({ n: 1 });
    first.setHeader('Content-Type', 'application/problem+json');
    expect(first.get().headers.get('content-type')).toBe('application/problem+json');

    const next = HttpResponse.json({ n: 2 }).get().headers.get('content-type');
    expect(next).toContain('application/json');
    expect(next).not.toContain('problem');
  });
});
