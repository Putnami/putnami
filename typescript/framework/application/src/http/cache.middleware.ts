import { createHash } from 'node:crypto';
import type { HttpMiddleware } from './http-middleware.type';
import { HttpResponse } from './http-response';

export interface HttpCacheOptions {
  /** Raw Cache-Control directive string. Overrides all shorthands when provided. */
  cacheControl?: string;
  /** Sets `public, max-age=<value>` */
  maxAge?: number;
  /** Sets `private, max-age=<value>` */
  privateMaxAge?: number;
  /** Appends `s-maxage=<value>` to the Cache-Control header */
  sMaxAge?: number;
  /** Appends `stale-while-revalidate=<value>` to the Cache-Control header */
  staleWhileRevalidate?: number;
  /** Enable ETag generation. `true` uses MD5 hash; a function receives the serialized body and returns a custom ETag string. */
  etag?: boolean | ((body: string) => string);
}

export function buildCacheControl(options: HttpCacheOptions): string {
  if (options.cacheControl) return options.cacheControl;

  const directives: string[] = [];
  if (options.privateMaxAge !== undefined) {
    directives.push('private', `max-age=${options.privateMaxAge}`);
  } else if (options.maxAge !== undefined) {
    directives.push('public', `max-age=${options.maxAge}`);
  }
  if (options.sMaxAge !== undefined) {
    directives.push(`s-maxage=${options.sMaxAge}`);
  }
  if (options.staleWhileRevalidate !== undefined) {
    directives.push(`stale-while-revalidate=${options.staleWhileRevalidate}`);
  }
  return directives.join(', ');
}

/**
 * Request slot `CacheMiddleware` sets before the handler runs when the
 * response it caches is storable by a shared cache, such as a CDN that serves
 * one copy to every caller. A handler that varies its output by caller, such as
 * a streaming page renderer, reads it to send the one output every caller can
 * share.
 */
export const SHARED_CACHE_CONTEXT_KEY = 'sharedCache';

/**
 * Whether a shared cache may store a response with this Cache-Control value:
 * `public`, `s-maxage` or `max-age`, unless `private` or `no-store` says no.
 */
export function isSharedCacheControl(cacheControl: string): boolean {
  const directives = cacheControl.toLowerCase();
  if (/\b(private|no-store)\b/.test(directives)) return false;
  return /\b(public|s-maxage|max-age)\b/.test(directives);
}

/**
 * Request slot a handler sets when its response carries data of its caller,
 * such as a page that renders the caller's CSRF token. `CacheMiddleware` then
 * sends the response with a Cache-Control no shared cache stores, whatever its
 * options say: a CDN would serve that data to every other caller.
 */
export const PRIVATE_RESPONSE_CONTEXT_KEY = 'privateResponse';

/**
 * The Cache-Control value a response that carries data of its caller is sent
 * with: `public`, `s-maxage` and `proxy-revalidate` are dropped and `private`
 * is added, so a browser may still keep it and no shared cache stores it.
 * With no `max-age` left, `no-cache` is added: the browser revalidates.
 */
export function privateCacheControl(cacheControl: string): string {
  const kept = cacheControl
    .split(',')
    .map((directive) => directive.trim())
    .filter((directive) => directive.length > 0)
    .filter((directive) => !/^(public|private|proxy-revalidate|s-maxage\s*=.*)$/i.test(directive));
  const directives = ['private', ...kept];
  if (!kept.some((directive) => /^(max-age\s*=|no-cache\b|no-store\b)/i.test(directive))) {
    directives.push('no-cache');
  }
  return directives.join(', ');
}

export function computeETag(body: string): string {
  const hash = createHash('md5').update(body).digest('hex').substring(0, 16);
  return `"${hash}"`;
}

export const CacheMiddleware =
  (options: HttpCacheOptions = {}): HttpMiddleware =>
  async (ctx, next) => {
    const cacheControl = buildCacheControl(options);
    const slots = ctx as unknown as Record<string, unknown>;
    const shared = isSharedCacheControl(cacheControl);
    if (shared) {
      slots[SHARED_CACHE_CONTEXT_KEY] = true;
    }
    let res = await next();
    if (!res) return res;

    if (cacheControl) {
      // Read once the handler has returned: a page renderer sets the slot
      // when its HTML carries the caller's CSRF token.
      const sent =
        shared && slots[PRIVATE_RESPONSE_CONTEXT_KEY] === true ? privateCacheControl(cacheControl) : cacheControl;
      res = res.setHeader('Cache-Control', sent);
    }

    if (options.etag) {
      let etag = res.getHeader('ETag');

      // Auto-generate ETag from response body when not already set
      if (!etag) {
        const body = res.getBodyInit();
        if (typeof body === 'string') {
          etag = typeof options.etag === 'function' ? options.etag(body) : computeETag(body);
          res = res.setHeader('ETag', etag);
        }
      }

      if (etag && ctx.headers.get('If-None-Match') === etag) {
        const body = res.getBodyInit();
        if (body instanceof ReadableStream) await body.cancel().catch(() => {});
        return new HttpResponse(undefined, { status: 304, headers: { ETag: etag } });
      }
    }

    return res;
  };
