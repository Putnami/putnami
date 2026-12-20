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
  /**
   * The name of a cookie that carries the token, for server-rendered pages that
   * keep it in an httpOnly cookie. The `Authorization` header wins when it
   * carries a token under the scheme; the cookie is read only without one.
   */
  cookie?: string;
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

/**
 * The HMAC keys of `secret`, in order. Throws when there is none, or one is
 * empty, since anyone can sign under an empty HMAC key.
 */
function hmacSecrets(caller: string, secret: string | string[]): Buffer[] {
  const secrets = (Array.isArray(secret) ? secret : [secret]).map((key) => Buffer.from(key ?? '', 'utf8'));
  if (secrets.length === 0 || secrets.some((key) => key.length === 0)) {
    throw new Error(`${caller}() requires a non-empty secret`);
  }
  return secrets;
}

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
 * `Authorization: Token <jwt>`. With {@link HmacJwtStrategyOptions.cookie}, a
 * request whose header carries no token under the scheme is read from that
 * cookie instead, as server-rendered pages keep it.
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
 * would let anyone sign a valid token; when the scheme or the cookie name is
 * not one word; and when the clock tolerance is not a finite number of seconds, 0 or more.
 *
 * @example
 * ```ts
 * authenticate({ anyOf: [hmacJwtStrategy({ secret: process.env.JWT_SECRET!, scheme: 'Token' })] })
 * ```
 */
export const hmacJwtStrategy = (options: HmacJwtStrategyOptions): AuthStrategy => {
  const secrets = hmacSecrets('hmacJwtStrategy', options.secret);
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
  if (options.cookie !== undefined && !/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(options.cookie)) {
    throw new Error('hmacJwtStrategy() requires a cookie name of one token, such as session');
  }
  const verify = hmacVerifier(secrets, options, tolerance);

  return (ctx) => {
    const token =
      extractAuthorizationToken(ctx, scheme) ??
      (options.cookie === undefined ? undefined : readCookie(ctx.req.headers.get('Cookie'), options.cookie));
    if (!token) {
      return undefined;
    }
    const claims = verify(token);
    return claims ? ({ kind: PrincipalKind.User, ...claims } as Principal) : undefined;
  };
};

/** Configures {@link verifyHmacJwt}: the verification options of {@link hmacJwtStrategy}. */
export type VerifyHmacJwtOptions = Omit<HmacJwtStrategyOptions, 'scheme' | 'cookie'>;

/**
 * Verifies an HS256 JWT given as a string, as {@link hmacJwtStrategy} verifies
 * it, and returns its claims, or `undefined` when it does not verify: a token
 * read from anywhere else than a request, such as a WebSocket message.
 *
 * Throws when no key, or an empty key, is configured, and when the clock
 * tolerance is not a finite number of seconds, 0 or more.
 *
 * @example
 * ```ts
 * const claims = verifyHmacJwt(token, { secret: process.env.JWT_SECRET ?? '' });
 * ```
 */
export function verifyHmacJwt(token: string, options: VerifyHmacJwtOptions): Claims | undefined {
  const tolerance = options.clockToleranceSeconds ?? 0;
  if (!Number.isFinite(tolerance) || tolerance < 0) {
    throw new Error('verifyHmacJwt() requires clockToleranceSeconds to be a finite number of seconds, 0 or more');
  }
  return hmacVerifier(hmacSecrets('verifyHmacJwt', options.secret), options, tolerance)(token);
}

/** The value of the cookie `name` in a `Cookie` header, or `undefined`, parsed as the framework's other cookie readers parse it. */
function readCookie(header: string | null, name: string): string | undefined {
  return header ? new Bun.CookieMap(header).get(name) || undefined : undefined;
}

/** The claims of a token that verifies under `secrets` and `options`, or `undefined`. */
function hmacVerifier(
  secrets: Buffer[],
  options: VerifyHmacJwtOptions,
  tolerance: number,
): (token: string) => Claims | undefined {
  return (token) => {
    const parts = token.split('.');
    if (parts.length !== 3) {
      return undefined;
    }
    const [headerB64, payloadB64, signatureB64] = parts as [string, string, string];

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
    return claims;
  };
}

/** Configures {@link signHmacJwt}. */
export interface SignHmacJwtOptions {
  /**
   * The HMAC-SHA256 key, or the keys of a rotation as {@link hmacJwtStrategy}
   * takes them: the token is signed with the first, so passing the strategy's
   * own `secret` keeps the two in step.
   */
  secret: HmacJwtStrategyOptions['secret'];
  /** The claims of the token, such as `sub`. `exp` and `iat` are always set, `iss` and `aud` when the options give them. */
  claims?: Record<string, unknown>;
  /** Seconds from now until the token expires: its `exp` claim. A finite number, 1 or more. */
  expiresIn: number;
  /** The `iss` claim, which the strategy's `issuer` checks. */
  issuer?: string;
  /** The `aud` claim, which the strategy's `audience` checks. */
  audience?: string | string[];
}

const HS256_HEADER = Buffer.from(JSON.stringify({ alg: 'HS256', typ: 'JWT' })).toString('base64url');

/**
 * Signs the HS256 JWT that {@link hmacJwtStrategy} verifies: an application
 * that verifies its own tokens issues them with the same `secret`, `issuer`
 * and `audience`. The token carries `iat` and an `exp` of `expiresIn` seconds
 * from now, and is signed with the first secret during a rotation.
 *
 * Throws when no key, or an empty key, is given, and when `expiresIn` is not a
 * finite number of seconds, 1 or more.
 *
 * @example
 * ```ts
 * const token = signHmacJwt({ secret: process.env.JWT_SECRET ?? '', claims: { sub: user.id }, expiresIn: 3600 });
 * ```
 */
export function signHmacJwt(options: SignHmacJwtOptions): string {
  const [secret] = hmacSecrets('signHmacJwt', options.secret);
  if (!Number.isFinite(options.expiresIn) || options.expiresIn < 1) {
    throw new Error('signHmacJwt() requires expiresIn to be a finite number of seconds, 1 or more');
  }
  const now = Math.floor(Date.now() / 1000);
  const claims: Record<string, unknown> = { ...options.claims, iat: now, exp: now + Math.floor(options.expiresIn) };
  if (options.issuer !== undefined) claims['iss'] = options.issuer;
  if (options.audience !== undefined) claims['aud'] = options.audience;
  const payload = Buffer.from(JSON.stringify(claims)).toString('base64url');
  const signature = createHmac('sha256', secret as Buffer)
    .update(`${HS256_HEADER}.${payload}`)
    .digest('base64url');
  return `${HS256_HEADER}.${payload}.${signature}`;
}
