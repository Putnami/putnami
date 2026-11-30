import { ArrayOf, Config, Optional, Sensitive, useConfig } from '@putnami/runtime';
import { timingSafeEqualBytes } from '../security/security.utils';

/**
 * Signing secrets of the cookies an endpoint declares as signed.
 *
 * The list is ordered: the first secret signs every cookie written, and each
 * secret verifies a cookie read, so a secret rotated to second place keeps the
 * cookies it signed valid until it is removed.
 *
 * @example YAML configuration
 * ```yaml
 * cookies:
 *   secrets:
 *     - '...' # the new secret, which signs
 *     - '...' # the previous one, which still verifies
 * ```
 */
export const CookiesConfig = Config('cookies', {
  /** Ordered signing secrets, each at least 32 characters; the first signs. */
  secrets: Optional(Sensitive(ArrayOf(String))),
});

/** The fewest characters a signing secret holds: 32 bytes of entropy encoded as text, or more. */
const MIN_SECRET_CHARS = 32;
/** An HMAC-SHA256 tag in base64url without padding. */
const SIGNATURE_CHARS = 43;
const HMAC = { name: 'HMAC', hash: 'SHA-256' } as const;
const ENCODER = new TextEncoder();

let cachedKeys: { secrets: readonly string[]; keys: Promise<CryptoKey[]> } | undefined;

/**
 * Refuses a missing or short signing secret. An application that declares a
 * signed cookie runs it at start, so the mistake stops the start rather than
 * the first request.
 */
export function assertCookieSecrets(): readonly string[] {
  const secrets = useConfig(CookiesConfig).secrets;
  if (!secrets || secrets.length === 0) {
    throw new Error(
      'cookies.secrets is not set: a signed cookie needs at least one secret to sign and verify it. ' +
        "Generate one with: crypto.randomBytes(32).toString('base64url')",
    );
  }
  for (const [index, secret] of secrets.entries()) {
    if (secret.length < MIN_SECRET_CHARS) {
      throw new Error(
        `cookies.secrets[${index}] holds ${secret.length} characters; a signing secret needs at least ${MIN_SECRET_CHARS}. ` +
          "Generate one with: crypto.randomBytes(32).toString('base64url')",
      );
    }
  }
  return secrets;
}

/** The HMAC keys of the configured secrets, imported once per secret list. */
function signingKeys(): Promise<CryptoKey[]> {
  const configured = useConfig(CookiesConfig).secrets;
  if (cachedKeys && sameSecrets(cachedKeys.secrets, configured)) return cachedKeys.keys;
  const secrets = assertCookieSecrets();
  const keys = Promise.all(
    secrets.map((secret) => crypto.subtle.importKey('raw', ENCODER.encode(secret), HMAC, false, ['sign'])),
  );
  cachedKeys = { secrets: [...secrets], keys };
  return keys;
}

function sameSecrets(cached: readonly string[], current: readonly string[] | undefined): boolean {
  if (cached === current) return true;
  if (!current || current.length !== cached.length) return false;
  return cached.every((secret, index) => secret === current[index]);
}

/** The bytes a signature covers: the cookie's name and value, so a value signed for one cookie never verifies as another. */
function signedBytes(name: string, value: string): Uint8Array<ArrayBuffer> {
  return ENCODER.encode(`${name}=${value}`);
}

/** `<value>.<HMAC-SHA256 of name=value, base64url>`, signed with the first configured secret. */
export async function signCookieValue(name: string, value: string): Promise<string> {
  const [key] = await signingKeys();
  const tag = new Uint8Array(await crypto.subtle.sign(HMAC, key, signedBytes(name, value)));
  return `${value}.${Buffer.from(tag).toString('base64url')}`;
}

/**
 * The value of a signed cookie, or undefined when it carries no signature or
 * its signature verifies under none of the configured secrets. Each candidate
 * tag is compared in constant time.
 */
export async function verifyCookieValue(name: string, signed: string): Promise<string | undefined> {
  const dot = signed.length - SIGNATURE_CHARS - 1;
  if (dot < 0 || signed[dot] !== '.') return undefined;
  const tag = signed.slice(dot + 1);
  const presented = Buffer.from(tag, 'base64url');
  // Only the canonical encoding verifies: one tag has one spelling.
  if (presented.toString('base64url') !== tag) return undefined;
  const value = signed.slice(0, dot);
  const bytes = signedBytes(name, value);
  for (const key of await signingKeys()) {
    // biome-ignore lint/performance/noAwaitInLoops: the first secret verifies the cookies written since the last rotation
    const expected = new Uint8Array(await crypto.subtle.sign(HMAC, key, bytes));
    if (timingSafeEqualBytes(expected, presented)) return value;
  }
  return undefined;
}
