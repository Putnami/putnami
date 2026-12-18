import {
  buildCacheControl,
  cache,
  computeETag,
  CSP_NONCE_CONTEXT_KEY,
  CSRF_TOKEN_CONTEXT_KEY,
  evictCache,
  type HttpRequestContext,
  HttpResponse,
  PRIVATE_RESPONSE_CONTEXT_KEY,
  type RouteHandler,
} from '@putnami/application';
import { escapeHtml } from '@putnami/utils';
import { contextSlots, setContextSlot } from '../shared/context-slots';
import type { EvictPattern } from './action';
import { generateCspNonce } from './csp';
import { renderedCsrfToken, requestCsrfToken, setCsrfRenderMarker } from './csrf-token';
import type { LoaderCacheOptions } from './loader';
import type { PageCacheOptions } from './page';

export function normalizeRoute(route: string): string {
  if (!route.startsWith('/')) return `/${route}`;
  return route;
}

/**
 * Serialize route params into a stable cache key component.
 */
export function serializeParams(params: Record<string, string> | undefined): string {
  if (!params) return '';
  return Object.entries(params)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${v}`)
    .join('&');
}

/**
 * Build a JSON response with HTTP cache headers (ETag, Cache-Control).
 * Returns early with 304 Not Modified if ETag matches.
 */
export function buildJsonResponseWithCache(
  data: unknown,
  ctx: HttpRequestContext,
  cacheOpts?: LoaderCacheOptions,
): HttpResponse {
  let response = HttpResponse.json(data, { status: 200 });

  // HTTP cache handling (ETag, Cache-Control)
  if (cacheOpts?.etag) {
    const body = JSON.stringify(data);
    const etag = typeof cacheOpts.etag === 'function' ? cacheOpts.etag(body) : computeETag(body);
    response = response.setHeader('ETag', etag);

    if (ctx.headers.get('If-None-Match') === etag) {
      return new HttpResponse(undefined, { status: 304, headers: { ETag: etag } });
    }
  }

  if (cacheOpts) {
    const cacheControl = buildCacheControl(cacheOpts);
    if (cacheControl) {
      response = response.setHeader('Cache-Control', cacheControl);
    }
  }

  return response;
}

/** The route a loader serves: its HTTP route and the id of the route node that owns the loader. */
export interface LoaderOwner {
  /** HTTP route the loader answers, such as `/docs`. */
  readonly route: string;
  /** Id of the route node that owns the loader, such as `root-docs-layout`. */
  readonly id: string;
}

/**
 * Execute a loader with optional server-side caching.
 *
 * The default cache key is the route, its params, its query string and the
 * id of the route that owns the loader: a loader that reads `?page=2`
 * caches apart from `?page=3`, and a layout's loader apart from the loader of
 * its index page, which answers the same URL. A custom `key` is used as given.
 */
export async function executeLoaderWithCache(
  loader: (ctx: HttpRequestContext) => unknown,
  ctx: HttpRequestContext,
  owner: LoaderOwner,
  cacheOpts?: LoaderCacheOptions,
): Promise<unknown> {
  if (cacheOpts?.ttl) {
    const cacheKey = cacheOpts.key
      ? cacheOpts.key(ctx)
      : `${owner.route}:${serializeParams(ctx.params)}:${serializeParams(ctx.queryParams())}:${owner.id}`;
    return cache('loader')
      .ttl(cacheOpts.ttl)
      .for(cacheKey)
      .fetch(() => loader(ctx));
  }
  return loader(ctx);
}

/**
 * Evict cache patterns after action execution.
 */
export async function evictPatterns(patterns: readonly EvictPattern[] | undefined): Promise<void> {
  if (!patterns || patterns.length === 0) return;
  await Promise.all(
    patterns.map((pattern) => {
      const key = typeof pattern === 'function' ? pattern() : pattern;
      return evictCache(key);
    }),
  );
}

/**
 * Tells whether a value an action returned or threw is a failing response.
 *
 * Same rule as the action outcome: a status of 400 or above failed, and a
 * redirect is a success.
 */
function isFailingResponse(value: unknown): boolean {
  if (value instanceof HttpResponse) {
    return (value.status ?? 200) >= 400;
  }
  return value instanceof Response && value.status >= 400;
}

/**
 * Runs an action, then evicts its cache patterns when the action succeeded.
 *
 * `redirect()` throws its response, so a throw is not always a failure: the
 * eviction also runs when the action throws a response below 400, before that
 * response leaves. An action that throws anything else, or that returns or
 * throws a response of 400 or above, evicts nothing.
 *
 * @param run - Runs the action handler.
 * @param patterns - The cache patterns the action declares.
 * @returns What the action handler returned.
 */
export async function runAndEvict<T>(
  run: () => T | Promise<T>,
  patterns: readonly EvictPattern[] | undefined,
): Promise<T> {
  let result: T;
  try {
    result = await run();
  } catch (thrown) {
    if ((thrown instanceof HttpResponse || thrown instanceof Response) && !isFailingResponse(thrown)) {
      await evictPatterns(patterns);
    }
    throw thrown;
  }
  if (!isFailingResponse(result)) {
    await evictPatterns(patterns);
  }
  return result;
}

/**
 * Cached page data structure for SSR caching.
 */
interface CachedPageData {
  readonly html: string;
  readonly status: number;
  /** The CSP nonce the render stamped on the HTML's scripts, if it had one. */
  readonly nonce?: string;
  /** The marker the HTML carries where the page renders the visitor's CSRF token, if it renders one. */
  readonly csrfMarker?: string;
}

/** The CSP nonce the renderer published on the request context, if any. */
function publishedNonce(ctx: HttpRequestContext): string | undefined {
  const nonce = contextSlots(ctx)[CSP_NONCE_CONTEXT_KEY];
  return typeof nonce === 'string' && nonce.length > 0 ? nonce : undefined;
}

/**
 * Renders a page for the page cache.
 *
 * A CSRF token belongs to one visitor, so the cache never stores one. The
 * render writes a random marker where the page renders the request's token,
 * and each response puts its own visitor's token in its place. The marker is
 * generated for this render: it occurs in the HTML only where the render
 * wrote it, whatever the page reflects from its request.
 */
async function renderForCache(renderer: RouteHandler, ctx: HttpRequestContext): Promise<CachedPageData> {
  // The render reads the marker wherever it reads the token: from the
  // middleware's slot, which a loader or a handler can read too, and as the
  // value the page renderer renders.
  const published = contextSlots(ctx)[CSRF_TOKEN_CONTEXT_KEY];
  const marker = requestCsrfToken(ctx) ? `putnami-csrf-${crypto.randomUUID()}` : undefined;
  if (marker) {
    setContextSlot(ctx, CSRF_TOKEN_CONTEXT_KEY, marker);
    setCsrfRenderMarker(ctx, marker);
  }
  try {
    const responseHelper = (await renderer(ctx)) as HttpResponse;

    // Redirect responses must not be cached — they carry a Location header
    // that would be lost when we reconstruct the response from cached HTML.
    if (responseHelper.redirected) {
      throw responseHelper;
    }

    const status = responseHelper.status || 200;
    // Convert to Response and read the stream body into a string for caching
    const html = await responseHelper.get().text();
    const csrfMarker = marker && html.includes(marker) ? marker : undefined;
    // Frozen, and holding strings and a number only, the entry is deeply
    // frozen: no reader can change it, so the in-memory layer keeps it as it is
    // and serves each hit without a copy. A page read back from disk after a
    // restart is not frozen, and is copied on each hit until its TTL elapses.
    return Object.freeze({ html, status, nonce: publishedNonce(ctx), ...(csrfMarker ? { csrfMarker } : {}) });
  } finally {
    if (marker) {
      setContextSlot(ctx, CSRF_TOKEN_CONTEXT_KEY, published);
      setCsrfRenderMarker(ctx, undefined);
    }
  }
}

/**
 * The cached HTML as this request may send it.
 *
 * A CSP nonce is good for one response. The request that rendered the page
 * already published its nonce; any other request, a cache hit or one that
 * waited on another request's render, gets a fresh nonce in place of the
 * recorded one, published on its context so the security headers allow
 * exactly the nonce its HTML carries. The nonce is 16 random bytes in
 * base64: it occurs in the HTML only where the render wrote it.
 *
 * Every request, the one that rendered the page included, gets its own CSRF
 * token in place of the marker, masked anew for this response, and escaped as
 * the render escapes it: a token can come from the request's cookie, which its
 * client chooses. Its response is
 * then marked private, so no shared cache stores that token.
 */
function htmlForRequest(ctx: HttpRequestContext, cached: CachedPageData): string {
  let html = cached.html;
  const recorded = cached.nonce;
  if (recorded && publishedNonce(ctx) !== recorded) {
    const nonce = generateCspNonce();
    setContextSlot(ctx, CSP_NONCE_CONTEXT_KEY, nonce);
    html = html.replaceAll(recorded, nonce);
  }
  if (cached.csrfMarker) {
    const token = renderedCsrfToken(ctx) ?? '';
    html = html.replaceAll(cached.csrfMarker, escapeHtml(token));
    if (token) setContextSlot(ctx, PRIVATE_RESPONSE_CONTEXT_KEY, true);
  }
  return html;
}

/**
 * Per-identity component for the default page cache key.
 *
 * Cached SSR HTML embeds per-user data (`window.__securityContext` roles/scopes
 * and loader data), so a default key that ignored identity would serve one
 * user's rendered HTML to another (cross-user disclosure). Authenticated
 * requests are namespaced by a fingerprint of the resolved user; anonymous
 * requests share a single entry. Pages that need different sharing can supply
 * an explicit `key`.
 *
 * A page rendered for a user stays in memory only, whatever its key (see
 * `wrapPageWithCache`).
 */
function pageIdentityKey(user: HttpRequestContext['user']): string {
  return user ? computeETag(stableSerialize(user)) : 'anon';
}

function pageQueryKey(ctx: HttpRequestContext): string {
  return serializeParams(ctx.queryParams());
}

function stableSerialize(value: unknown, seen = new WeakSet<object>()): string {
  if (value === null) return 'null';

  switch (typeof value) {
    case 'string':
    case 'number':
    case 'boolean':
      return JSON.stringify(value);
    case 'bigint':
      return JSON.stringify(value.toString());
    case 'undefined':
    case 'function':
    case 'symbol':
      return 'null';
  }

  if (value instanceof Date) {
    return JSON.stringify(value.toISOString());
  }

  if (seen.has(value)) {
    return JSON.stringify('[Circular]');
  }

  seen.add(value);
  if (Array.isArray(value)) {
    const serialized = `[${value.map((item) => stableSerialize(item, seen)).join(',')}]`;
    seen.delete(value);
    return serialized;
  }

  const record = value as Record<string, unknown>;
  const serialized = `{${Object.keys(record)
    .sort((a, b) => a.localeCompare(b))
    .map((key) => `${JSON.stringify(key)}:${stableSerialize(record[key], seen)}`)
    .join(',')}}`;
  seen.delete(value);
  return serialized;
}

/**
 * Wrap a page renderer with server-side caching when ttl is set.
 * SSR responses use ReadableStream which can only be consumed once,
 * so we need to read the HTML into a string for caching. `variant` names
 * what else the HTML depends on, such as the origin a localized page is
 * served at; it extends every key, a custom one included.
 */
export function wrapPageWithCache(
  renderer: RouteHandler,
  route: string,
  cacheOpts: PageCacheOptions | undefined,
  variant?: (ctx: HttpRequestContext) => string | undefined,
): RouteHandler {
  const ttl = cacheOpts?.ttl;
  if (!ttl) {
    return renderer;
  }

  const keyFn = cacheOpts.key;
  return async (ctx) => {
    const user = ctx.user;
    const baseKey = keyFn
      ? keyFn(ctx)
      : `${route}:${serializeParams(ctx.params)}:${pageQueryKey(ctx)}:${pageIdentityKey(user)}`;
    const extra = variant?.(ctx);
    const cacheKey = extra ? `${baseKey}:${extra}` : baseKey;

    try {
      let builder = cache('page').ttl(ttl).for(cacheKey);
      // A page rendered for a user holds that user's data, such as the roles
      // and scopes of its security context, whatever its key: it stays in the
      // memory layer of a layered storage, not on disk, for its TTL. A page
      // rendered for no user keeps the disk layer and survives a restart.
      if (user) {
        builder = builder.memoryOnly();
      }
      const cachedData = await builder.fetch<CachedPageData>(() => renderForCache(renderer, ctx));

      // Return a new response with the cached HTML, under this request's nonce and CSRF token
      return new HttpResponse(htmlForRequest(ctx, cachedData), {
        status: cachedData.status,
        headers: { 'content-type': 'text/html;charset=utf-8' },
      });
    } catch (e) {
      // Redirect responses thrown from the cache factory — pass through uncached
      if (e instanceof HttpResponse) {
        return e;
      }
      throw e;
    }
  };
}
