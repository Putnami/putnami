import { describe, expect, it } from 'bun:test';
import { createHmac } from 'node:crypto';
import { specTest } from '@putnami/runtime/spectest';
import type { HttpRequestContext } from '../../../src/http/http-context.type';
import { hmacJwtStrategy } from '../../../src/security/strategies/hmac-jwt.strategy';

const verifiedHs256 = {
  feature: 'typescript/authentication-authorization',
  requirement: 'strategy-composition',
  check: 'an-hs256-jwt-resolves-only-a-verified-token',
};

const schemeWord = {
  feature: 'typescript/authentication-authorization',
  requirement: 'strategy-composition',
  check: 'a-jwt-is-read-under-the-configured-scheme-word',
};

const SECRET = 'realworld-secret';

function encode(value: unknown): string {
  return Buffer.from(JSON.stringify(value)).toString('base64url');
}

function sign(payload: Record<string, unknown>, secret = SECRET, header: Record<string, unknown> = { alg: 'HS256' }) {
  const unsigned = `${encode({ typ: 'JWT', ...header })}.${encode(payload)}`;
  return `${unsigned}.${createHmac('sha256', secret).update(unsigned).digest('base64url')}`;
}

function inOneHour(): number {
  return Math.floor(Date.now() / 1000) + 3600;
}

function ctxWith(authorization?: string): HttpRequestContext {
  const headers: Record<string, string> = authorization ? { Authorization: authorization } : {};
  return { req: new Request('http://localhost/api/user', { headers }) } as HttpRequestContext;
}

describe('hmacJwtStrategy', () => {
  specTest('resolves the claims of a token signed with the key', verifiedHs256, async () => {
    const token = sign({ sub: 'jake', email: 'jake@jake.jake', exp: inOneHour() });
    const principal = await hmacJwtStrategy({ secret: SECRET })(ctxWith(`Bearer ${token}`));
    expect(principal?.sub).toBe('jake');
    expect(principal?.['email']).toBe('jake@jake.jake');
    expect(principal?.kind).toBe('user');
  });

  it('keeps a kind claim the token carries', async () => {
    const token = sign({ sub: 'svc', kind: 'apikey', exp: inOneHour() });
    expect((await hmacJwtStrategy({ secret: SECRET })(ctxWith(`Bearer ${token}`)))?.kind).toBe('apikey');
  });

  specTest('resolves nothing for a token signed with another key', verifiedHs256, async () => {
    const token = sign({ sub: 'jake', exp: inOneHour() }, 'another-secret');
    expect(await hmacJwtStrategy({ secret: SECRET })(ctxWith(`Bearer ${token}`))).toBeUndefined();
  });

  specTest('resolves nothing for a tampered payload', verifiedHs256, async () => {
    const [header, , signature] = sign({ sub: 'jake', exp: inOneHour() }).split('.');
    const forged = `${header}.${encode({ sub: 'admin', exp: inOneHour() })}.${signature}`;
    expect(await hmacJwtStrategy({ secret: SECRET })(ctxWith(`Bearer ${forged}`))).toBeUndefined();
  });

  specTest('resolves nothing for an algorithm other than HS256', verifiedHs256, async () => {
    const strategy = hmacJwtStrategy({ secret: SECRET });
    const none = `${encode({ alg: 'none' })}.${encode({ sub: 'jake', exp: inOneHour() })}.`;
    expect(await strategy(ctxWith(`Bearer ${none}`))).toBeUndefined();
    const hs512 = sign({ sub: 'jake', exp: inOneHour() }, SECRET, { alg: 'HS512' });
    expect(await strategy(ctxWith(`Bearer ${hs512}`))).toBeUndefined();
  });

  specTest('resolves nothing for an expired token, and honors the clock tolerance', verifiedHs256, async () => {
    const token = sign({ sub: 'jake', exp: Math.floor(Date.now() / 1000) - 10 });
    expect(await hmacJwtStrategy({ secret: SECRET })(ctxWith(`Bearer ${token}`))).toBeUndefined();
    const tolerant = hmacJwtStrategy({ secret: SECRET, clockToleranceSeconds: 60 });
    expect((await tolerant(ctxWith(`Bearer ${token}`)))?.sub).toBe('jake');
  });

  specTest('resolves nothing for a token that is not yet valid', verifiedHs256, async () => {
    const token = sign({ sub: 'jake', exp: inOneHour(), nbf: inOneHour() - 60 });
    expect(await hmacJwtStrategy({ secret: SECRET })(ctxWith(`Bearer ${token}`))).toBeUndefined();
  });

  specTest('requires an exp claim unless allowMissingExpiration is set', verifiedHs256, async () => {
    const token = sign({ sub: 'jake' });
    expect(await hmacJwtStrategy({ secret: SECRET })(ctxWith(`Bearer ${token}`))).toBeUndefined();
    const lenient = hmacJwtStrategy({ secret: SECRET, allowMissingExpiration: true });
    expect((await lenient(ctxWith(`Bearer ${token}`)))?.sub).toBe('jake');
  });

  specTest('checks the issuer and the audience when configured', verifiedHs256, async () => {
    const strategy = hmacJwtStrategy({ secret: SECRET, issuer: 'conduit', audience: ['api', 'web'] });
    const good = sign({ sub: 'jake', iss: 'conduit', aud: 'web', exp: inOneHour() });
    expect((await strategy(ctxWith(`Bearer ${good}`)))?.sub).toBe('jake');
    const wrongIssuer = sign({ sub: 'jake', iss: 'other', aud: 'web', exp: inOneHour() });
    expect(await strategy(ctxWith(`Bearer ${wrongIssuer}`))).toBeUndefined();
    const wrongAudience = sign({ sub: 'jake', iss: 'conduit', aud: 'mobile', exp: inOneHour() });
    expect(await strategy(ctxWith(`Bearer ${wrongAudience}`))).toBeUndefined();
  });

  specTest('verifies a token signed with any of the rotating keys', verifiedHs256, async () => {
    const strategy = hmacJwtStrategy({ secret: ['new-secret', SECRET] });
    expect((await strategy(ctxWith(`Bearer ${sign({ sub: 'old', exp: inOneHour() })}`)))?.sub).toBe('old');
    const fresh = sign({ sub: 'new', exp: inOneHour() }, 'new-secret');
    expect((await strategy(ctxWith(`Bearer ${fresh}`)))?.sub).toBe('new');
  });

  specTest('resolves nothing for a malformed token', verifiedHs256, async () => {
    const strategy = hmacJwtStrategy({ secret: SECRET });
    for (const token of ['not-a-jwt', 'a.b', 'a.b.c.d', '!!.??.**']) {
      expect(await strategy(ctxWith(`Bearer ${token}`))).toBeUndefined();
    }
  });

  specTest('refuses an empty key at construction', verifiedHs256, () => {
    expect(() => hmacJwtStrategy({ secret: '' })).toThrow('non-empty secret');
    expect(() => hmacJwtStrategy({ secret: [] })).toThrow('non-empty secret');
    expect(() => hmacJwtStrategy({ secret: [SECRET, ''] })).toThrow('non-empty secret');
  });

  specTest('refuses a clock tolerance that would disable the expiry checks', verifiedHs256, () => {
    for (const clockToleranceSeconds of [Number.NaN, Number.POSITIVE_INFINITY, -1]) {
      expect(() => hmacJwtStrategy({ secret: SECRET, clockToleranceSeconds })).toThrow('clockToleranceSeconds');
    }
  });

  specTest('refuses a scheme that is not one word', schemeWord, () => {
    for (const scheme of ['', 'Token ', 'To ken']) {
      expect(() => hmacJwtStrategy({ secret: SECRET, scheme })).toThrow('scheme of one word');
    }
  });

  specTest('reads the token under the configured scheme word, in any case', schemeWord, async () => {
    const token = sign({ sub: 'jake', exp: inOneHour() });
    const strategy = hmacJwtStrategy({ secret: SECRET, scheme: 'Token' });
    expect((await strategy(ctxWith(`Token ${token}`)))?.sub).toBe('jake');
    expect((await strategy(ctxWith(`token ${token}`)))?.sub).toBe('jake');
    expect(await strategy(ctxWith(`Bearer ${token}`))).toBeUndefined();
  });

  specTest('defaults to the Bearer scheme', schemeWord, async () => {
    const token = sign({ sub: 'jake', exp: inOneHour() });
    const strategy = hmacJwtStrategy({ secret: SECRET });
    expect((await strategy(ctxWith(`Bearer ${token}`)))?.sub).toBe('jake');
    expect(await strategy(ctxWith(`Token ${token}`))).toBeUndefined();
    expect(await strategy(ctxWith())).toBeUndefined();
    expect(await strategy(ctxWith('Bearer'))).toBeUndefined();
  });
});
