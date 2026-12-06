import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { negotiateContentEncoding } from '../../src/http/content-coding';

const spec = {
  feature: 'typescript/http-services',
  requirement: 'content-coding-negotiation',
  check: 'a-coding-weighted-zero-is-refused',
} as const;

describe('negotiateContentEncoding', () => {
  specTest('answers gzip only to a header that accepts it', spec, () => {
    const cases: [string | null, string | undefined][] = [
      [null, undefined],
      ['', undefined],
      ['identity', undefined],
      ['gzip', 'gzip'],
      ['gzip;q=0', undefined],
      ['br, gzip', 'gzip'],
      ['br', undefined],
      ['GZIP', 'gzip'],
      ['x-gzip', 'gzip'],
      ['*', 'gzip'],
      ['*;q=0', undefined],
      ['gzip;q=0, *', undefined],
      ['br;q=1, gzip;q=0.000', undefined],
      ['gzip; q=0.5', 'gzip'],
      ['gzip;Q=1.000', 'gzip'],
      ['gzip;q=0.5, identity', undefined],
      ['gzip, identity;q=0.5', 'gzip'],
      ['gzip;q=2', undefined],
      ['gzip;q=abc', undefined],
      ['gzip, gzip;q=0', 'gzip'],
    ];
    for (const [header, expected] of cases) {
      expect([header, negotiateContentEncoding(header, ['gzip'])]).toEqual([header, expected]);
    }
  });

  specTest('chooses the coding of highest quality, the first offered on a tie', spec, () => {
    const offered = ['gzip', 'deflate'] as const;
    expect(negotiateContentEncoding('gzip, deflate', offered)).toBe('gzip');
    expect(negotiateContentEncoding('deflate, gzip', offered)).toBe('gzip');
    expect(negotiateContentEncoding('gzip;q=0.5, deflate', offered)).toBe('deflate');
    expect(negotiateContentEncoding('gzip;q=0, deflate', offered)).toBe('deflate');
    expect(negotiateContentEncoding('gzip;q=0, deflate;q=0', offered)).toBeUndefined();
  });

  specTest('answers the same for a header it has already parsed', spec, () => {
    for (let i = 0; i < 3; i++) {
      expect(negotiateContentEncoding('gzip;q=0, deflate', ['gzip', 'deflate'])).toBe('deflate');
    }
    // More distinct headers than the cache keeps: it starts over and still answers each.
    for (let i = 0; i < 100; i++) {
      expect(negotiateContentEncoding(`x-${i}, gzip`, ['gzip'])).toBe('gzip');
    }
    const long = `${'x-custom;q=0.1, '.repeat(30)}gzip`;
    expect(negotiateContentEncoding(long, ['gzip'])).toBe('gzip');
    expect(negotiateContentEncoding(long, ['gzip'])).toBe('gzip');
  });
});
