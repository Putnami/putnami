/** Set-Cookie serialization shared by the session cookies and the typed cookies an endpoint declares. */

export type SerializeOptions = {
  path?: string;
  domain?: string;
  secure?: boolean;
  httpOnly?: boolean;
  maxAge?: number;
  priority?: 'low' | 'medium' | 'high';
  sameSite?: 'lax' | 'strict' | 'none';
};

/** The bytes a browser keeps of one Set-Cookie line before it drops the cookie (RFC 6265bis). */
const MAX_SET_COOKIE_BYTES = 4096;

/** RFC 6265 path-value and a domain: no control character, no `;` that would start another attribute. */
function isAttributeValue(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || code === 0x3b) return false;
  }
  return true;
}

/**
 * Refuses attributes a browser would misread or ignore: a path or domain that
 * would inject another attribute, and `SameSite=None` without `Secure`, which
 * browsers reject.
 */
export function assertCookieAttributes(name: string, opts: SerializeOptions): void {
  for (const attribute of ['path', 'domain'] as const) {
    const value = opts[attribute];
    if (value !== undefined && !isAttributeValue(value)) {
      throw new Error(`cookie ${JSON.stringify(name)}: the ${attribute} holds a control character or ';'`);
    }
  }
  if (opts.sameSite === 'none' && !opts.secure) {
    throw new Error(`cookie ${JSON.stringify(name)}: SameSite=None needs Secure, or browsers reject the cookie`);
  }
}

/** A serialized Set-Cookie line, refused when a browser would drop it silently for its size. */
export function serializeBoundedCookie(name: string, value: string, opts: SerializeOptions): string {
  const line = serializeCookie(name, value, opts);
  const bytes = Buffer.byteLength(line);
  if (bytes > MAX_SET_COOKIE_BYTES) {
    throw new Error(
      `cookie ${JSON.stringify(name)}: the Set-Cookie line holds ${bytes} bytes, over the ${MAX_SET_COOKIE_BYTES} a browser keeps`,
    );
  }
  return line;
}

const SAME_SITE_LABELS = { lax: 'Lax', strict: 'Strict', none: 'None' } as const;
const PRIORITY_LABELS = { low: 'Low', medium: 'Medium', high: 'High' } as const;

// Serialization stays hand-rolled: Bun.Cookie silently drops the `Priority`
// attribute (retested on Bun 1.4.0), which we set to `high` for session
// cookies. Parsing is delegated to Bun.CookieMap (see cookies() in ./cookies).
export function serializeCookie(name: string, value: string, opts: SerializeOptions): string {
  let str = `${name}=${encodeURIComponent(value)}`;
  if (opts.maxAge !== undefined && Number.isFinite(opts.maxAge)) {
    str += `; Max-Age=${Math.floor(opts.maxAge)}`;
  }
  if (opts.domain) str += `; Domain=${opts.domain}`;
  if (opts.path) str += `; Path=${opts.path}`;
  if (opts.httpOnly) str += '; HttpOnly';
  if (opts.secure) str += '; Secure';
  if (opts.priority) str += `; Priority=${PRIORITY_LABELS[opts.priority]}`;
  if (opts.sameSite) str += `; SameSite=${SAME_SITE_LABELS[opts.sameSite]}`;
  return str;
}
