import { createHmac, timingSafeEqual } from 'node:crypto';
import { PrincipalKind } from '../identity.constants';
import type { Principal } from '../security.types';
import { type Claims, claimMatchesAudience, claimMatchesIssuer } from '../security.utils';
import { type AuthStrategy, extractAuthorizationToken } from './auth-strategy';

/** Configures the {@link hmacJwtStrategy}. */
export interface HmacJwtStrategyOptions {
  /**
   * The HMAC-SHA256 key, or several keys during a rotation: a token signed with
   * any one of them verifies. Each key must be non-empty, since anyone can sign
   * under an empty HMAC key.
   */
  secret: string | string[];
  /**
   * The authentication scheme word that precedes the token in the
   * `Authorization` header, compared case-insensitively. Defaults to `Bearer`;
   * an API that sends `Authorization: Token <jwt>` sets `Token`.
   */
  scheme?: string;
  /** When set, a token whose `iss` claim is not one of these is rejected. */
  issuer?: string | string[];
  /** When set, a token whose `aud` claim contains none of these is rejected. */
  audience?: string | string[];
  /**
   * Accepts a token without an `exp` claim. By default such a token is
   * rejected, so a leaked token cannot be replayed forever.
   */
  allowMissingExpiration?: boolean;
  /** Seconds of clock skew tolerated on `exp` and `nbf`. Defaults to 0. */
  clockToleranceSeconds?: number;
}

const TEXT_DECODER = new TextDecoder();

function decodeSegment(segment: string): Buffer | undefined {
  if (!/^[A-Za-z0-9_-]*$/.test(segment)) {
    return undefined;
  }
  return Buffer.from(segment, 'base64url');
}

function decodeJson(segment: string): Record<string, unknown> | undefined {
  const bytes = decodeSegment(segment);
  if (!bytes) {
    return undefined;
  }
  try {
    const value: unknown = JSON.parse(TEXT_DECODER.decode(bytes));
    return value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : undefined;
  } catch {
    return undefined;
  }
}

/**
 * Authenticates a request by an HS256 (HMAC-SHA256) JWT sent in the
 * `Authorization` header under a configurable scheme word. TypeScript twin of
 * `security.JWT` in `go/framework/security/jwt.go`, for applications that sign
 * their own tokens with a shared secret, such as an existing API that sends
 * `Authorization: Token <jwt>`.
 *
 * The token verifies only when its header names `HS256`, its signature matches
 * one of the keys in constant time, it carries an `exp` claim that has not
 * passed (unless {@link HmacJwtStrategyOptions.allowMissingExpiration}), its
 * `nbf` has passed, and its `iss` and `aud` match when configured. Any other
 * token, or a request without the scheme, resolves nothing. The verified claims
 * become a principal of kind {@link PrincipalKind.User}, unless the token
 * carries its own `kind` claim.
 *
 * Throws when no key, or an empty key, is configured, since an empty HMAC key
 * would let anyone sign a valid token; when the scheme is not one word; and
 * when the clock tolerance is not a finite number of seconds, 0 or more.
 *
 * @example
 * ```ts
 * authenticate({ anyOf: [hmacJwtStrategy({ secret: process.env.JWT_SECRET!, scheme: 'Token' })] })
 * ```
 */
export const hmacJwtStrategy = (options: HmacJwtStrategyOptions): AuthStrategy => {
  const secrets = (Array.isArray(options.secret) ? options.secret : [options.secret]).map((secret) =>
    Buffer.from(secret ?? '', 'utf8'),
  );
  if (secrets.length === 0 || secrets.some((secret) => secret.length === 0)) {
    throw new Error('hmacJwtStrategy() requires a non-empty secret');
  }
  const scheme = options.scheme ?? 'Bearer';
  if (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(scheme)) {
    throw new Error('hmacJwtStrategy() requires a scheme of one word, such as Bearer or Token');
  }
  // A tolerance that is not a finite, non-negative number would turn every
  // exp and nbf comparison false, and so accept expired tokens: refuse it.
  const tolerance = options.clockToleranceSeconds ?? 0;
  if (!Number.isFinite(tolerance) || tolerance < 0) {
    throw new Error('hmacJwtStrategy() requires clockToleranceSeconds to be a finite number of seconds, 0 or more');
  }

  return (ctx) => {
    const token = extractAuthorizationToken(ctx, scheme);
    if (!token) {
      return undefined;
    }
    const parts = token.split('.');
    if (parts.length !== 3) {
      return undefined;
    }
    const [headerB64, payloadB64, signatureB64] = parts;

    const header = decodeJson(headerB64);
    if (header?.['alg'] !== 'HS256') {
      return undefined;
    }
    const signature = decodeSegment(signatureB64);
    if (!signature) {
      return undefined;
    }
    // Compare against every key without short-circuiting, so the timing does
    // not reveal which key matched.
    let verified = false;
    for (const secret of secrets) {
      const expected = createHmac('sha256', secret).update(`${headerB64}.${payloadB64}`).digest();
      if (expected.length === signature.length && timingSafeEqual(expected, signature)) {
        verified = true;
      }
    }
    if (!verified) {
      return undefined;
    }

    const claims = decodeJson(payloadB64) as Claims | undefined;
    if (!claims) {
      return undefined;
    }
    const now = Math.floor(Date.now() / 1000);
    const exp = claims['exp'];
    if (exp === undefined) {
      if (!options.allowMissingExpiration) {
        return undefined;
      }
    } else if (typeof exp !== 'number' || now > exp + tolerance) {
      return undefined;
    }
    const nbf = claims['nbf'];
    if (nbf !== undefined && (typeof nbf !== 'number' || now + tolerance < nbf)) {
      return undefined;
    }
    if (options.issuer !== undefined && !claimMatchesIssuer(claims, options.issuer)) {
      return undefined;
    }
    if (options.audience !== undefined && !claimMatchesAudience(claims, options.audience)) {
      return undefined;
    }
    return { kind: PrincipalKind.User, ...claims } as Principal;
  };
};
