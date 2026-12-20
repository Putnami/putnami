import { afterEach, describe, expect, it, setSystemTime } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import type { HttpRequestContext } from '../../../src/http/http-context.type';
import { hmacJwtStrategy, signHmacJwt, verifyHmacJwt } from '../../../src/security/strategies/hmac-jwt.strategy';

const feature = 'typescript/authentication-authorization';
const requirement = 'hmac-token-issuance';

function ctxWith(token: string, scheme = 'Bearer'): HttpRequestContext {
  return {
    req: new Request('http://localhost/api/user', { headers: { Authorization: `${scheme} ${token}` } }),
  } as HttpRequestContext;
}

afterEach(() => {
  setSystemTime();
});

describe('signHmacJwt', () => {
  specTest(
    'signs a token the strategy accepts under the same secret, issuer and audience',
    { feature, requirement, check: 'a-signed-token-verifies-under-the-same-options' },
    async () => {
      const options = { secret: 'realworld-secret', issuer: 'conduit', audience: 'web' };
      const token = signHmacJwt({ ...options, claims: { sub: 'jake', email: 'jake@jake.jake' }, expiresIn: 3600 });

      const principal = await hmacJwtStrategy({ ...options, scheme: 'Token' })(ctxWith(token, 'Token'));
      expect(principal).toMatchObject({
        kind: 'user',
        sub: 'jake',
        email: 'jake@jake.jake',
        iss: 'conduit',
        aud: 'web',
      });
      const now = Math.floor(Date.now() / 1000);
      expect(principal?.['iat']).toBeGreaterThanOrEqual(now - 1);
      expect(principal?.['exp']).toBe((principal?.['iat'] as number) + 3600);

      // Another secret, issuer or audience refuses it.
      expect(await hmacJwtStrategy({ ...options, secret: 'another-secret' })(ctxWith(token))).toBeUndefined();
      expect(await hmacJwtStrategy({ ...options, issuer: 'other' })(ctxWith(token))).toBeUndefined();
      expect(await hmacJwtStrategy({ ...options, audience: 'other' })(ctxWith(token))).toBeUndefined();
    },
  );

  specTest(
    'a token past its expiry is refused',
    { feature, requirement, check: 'an-expired-signed-token-is-refused' },
    async () => {
      const token = signHmacJwt({ secret: 'realworld-secret', claims: { sub: 'jake' }, expiresIn: 60 });
      const strategy = hmacJwtStrategy({ secret: 'realworld-secret' });
      expect(await strategy(ctxWith(token))).toBeDefined();

      setSystemTime(new Date(Date.now() + 61_000));
      expect(await strategy(ctxWith(token))).toBeUndefined();
    },
  );

  specTest(
    'during a rotation it signs with the first secret',
    { feature, requirement, check: 'a-rotation-signs-with-the-first-secret' },
    async () => {
      const secret = ['new-secret', 'old-secret'];
      const token = signHmacJwt({ secret, claims: { sub: 'jake' }, expiresIn: 60 });

      expect(await hmacJwtStrategy({ secret })(ctxWith(token))).toMatchObject({ sub: 'jake' });
      expect(await hmacJwtStrategy({ secret: 'new-secret' })(ctxWith(token))).toMatchObject({ sub: 'jake' });
      expect(await hmacJwtStrategy({ secret: 'old-secret' })(ctxWith(token))).toBeUndefined();
    },
  );

  specTest(
    'reads the token from the named cookie when the header carries none',
    { feature, requirement, check: 'a-token-in-the-named-cookie-verifies' },
    async () => {
      const secret = 'realworld-secret';
      const token = signHmacJwt({ secret, claims: { sub: 'jake' }, expiresIn: 60 });
      const withCookie = (cookie: string, authorization?: string): HttpRequestContext =>
        ({
          req: new Request('http://localhost/', {
            headers: { Cookie: cookie, ...(authorization ? { Authorization: authorization } : {}) },
          }),
        }) as HttpRequestContext;
      const strategy = hmacJwtStrategy({ secret, cookie: 'session' });

      expect(await strategy(withCookie(`theme=dark; session=${token}`))).toMatchObject({ kind: 'user', sub: 'jake' });
      // Another cookie, a tampered token or no cookie option resolves nothing.
      expect(await strategy(withCookie(`other=${token}`))).toBeUndefined();
      expect(await strategy(withCookie(`session=${token}x`))).toBeUndefined();
      expect(await hmacJwtStrategy({ secret })(withCookie(`session=${token}`))).toBeUndefined();
      // The header wins: a token under the scheme is the one verified.
      expect(await strategy(withCookie(`session=${token}`, 'Bearer not.a.token'))).toBeUndefined();
      // A header under another scheme carries no token for it: the cookie is read.
      expect(await strategy(withCookie(`session=${token}`, 'Basic dXNlcjpwYXNz'))).toMatchObject({ sub: 'jake' });
      expect(() => hmacJwtStrategy({ secret, cookie: 'a b' })).toThrow('cookie name');
    },
  );

  specTest(
    'verifyHmacJwt returns the claims of a valid token, and nothing for any other',
    { feature, requirement, check: 'verify-hmac-jwt-returns-the-claims-of-a-valid-token-only' },
    () => {
      const options = { secret: 'realworld-secret', issuer: 'conduit' };
      const token = signHmacJwt({ ...options, claims: { sub: 'jake' }, expiresIn: 60 });

      expect(verifyHmacJwt(token, options)).toMatchObject({ sub: 'jake', iss: 'conduit' });
      expect(verifyHmacJwt(token, { ...options, secret: 'another-secret' })).toBeUndefined();
      expect(verifyHmacJwt(token, { ...options, issuer: 'other' })).toBeUndefined();
      expect(verifyHmacJwt('not.a.token', options)).toBeUndefined();
      setSystemTime(new Date(Date.now() + 61_000));
      expect(verifyHmacJwt(token, options)).toBeUndefined();
      expect(() => verifyHmacJwt(token, { secret: '' })).toThrow('requires a non-empty secret');
    },
  );

  it('refuses an empty secret and an expiry under one second', () => {
    expect(() => signHmacJwt({ secret: '', expiresIn: 60 })).toThrow('requires a non-empty secret');
    expect(() => signHmacJwt({ secret: [], expiresIn: 60 })).toThrow('requires a non-empty secret');
    for (const expiresIn of [0, 0.5, -1, Number.NaN, Number.POSITIVE_INFINITY]) {
      expect(() => signHmacJwt({ secret: 's', expiresIn })).toThrow('expiresIn');
    }
  });

  it('sets exp and iat over the claims, and iss or aud only when the options give them', async () => {
    const token = signHmacJwt({
      secret: 's',
      claims: { sub: 'jake', exp: 1, iat: 1, iss: 'forged', aud: 'forged' },
      expiresIn: 60,
      issuer: 'conduit',
    });
    const principal = await hmacJwtStrategy({ secret: 's', issuer: 'conduit' })(ctxWith(token));
    expect(principal).toMatchObject({ sub: 'jake', iss: 'conduit', aud: 'forged' });
    expect(principal?.['exp']).toBeGreaterThan(Math.floor(Date.now() / 1000));
  });
});
