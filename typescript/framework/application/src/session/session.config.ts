import { Config, Default, Int, OneOf, Optional, Sensitive } from '@putnami/runtime';

/**
 * Session store type options.
 * - `'cookie'` - Encrypted cookie-based storage (default)
 * - `'memory'` - Server-side in-memory storage with TTL
 * - `'database'` - PostgreSQL storage (requires @putnami/database)
 */
export type SessionStoreType = 'cookie' | 'memory' | 'database';

/**
 * Session configuration.
 *
 * @example YAML configuration
 * ```yaml
 * session:
 *   store: 'cookie'
 *   cookieName: 'session'
 *   cookieSecret: '...' # a 64-character hex key, or any secret of 32+ characters
 *   ttl: 604800         # 1 week in seconds
 * ```
 */
export const SessionConfig = Config('session', {
  store: Default(String, 'cookie'),
  cookieName: Default(String, 'session'),
  sameSite: Default(OneOf('lax', 'strict', 'none'), 'lax'),
  secure: Default(Boolean, true),
  algorithm: Default(String, 'aes-256-gcm'),
  /**
   * Secret that encrypts the session cookies: a hex key of the cipher's length, used as is,
   * or any random secret of at least 32 characters, from which HKDF-SHA256 derives the key. Optional in the schema so an app
   * that never touches a session starts without it; the first cookie access
   * fails when it is missing.
   */
  cookieSecret: Optional(Sensitive(String)),
  ttl: Default(Int, 60 * 60 * 24 * 7),
  /** Maximum number of in-memory sessions before oldest are evicted. Only applies to memory store. */
  maxSessions: Default(Int, 10_000),
});
