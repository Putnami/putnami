import { computeETag, type HttpCacheOptions, HttpResponse, type RouteHandler } from '@putnami/application';

/** The documents whose ETag a static route keeps, at most. */
const MAX_REMEMBERED_DOCUMENTS = 128;

/** The ETag option a page declares with `.cache()`, resolved at the first request. */
export type StaticEtagSource = () => Promise<HttpCacheOptions['etag']> | HttpCacheOptions['etag'];

/**
 * Stamp the ETag of a static page's document once per document.
 *
 * `CacheMiddleware` hashes the body of every response it sees; a static page
 * serves the same document again and again, so this wrapper computes the ETag
 * once per served document and sets it on the response. The page's
 * `CacheMiddleware`, which runs around this handler, then keeps that ETag and
 * answers a matching `If-None-Match` with 304. Nothing is stamped when the page
 * asks for no ETag.
 *
 * The ETag of each request path is remembered with the document it hashed:
 * the next response for that path reuses it when its body is the same string,
 * which a cached ISR page returns as the same object, and hashes it again
 * otherwise. Each route keeps the documents of its most recently served
 * paths, {@link MAX_REMEMBERED_DOCUMENTS} at most; a path past that bound is
 * hashed again when it is served next.
 */
export function withStaticEtag(handler: RouteHandler, etagOption: StaticEtagSource): RouteHandler {
  const remembered = new Map<string, { html: string; etag: string }>();
  let option: { value: HttpCacheOptions['etag'] } | undefined;

  return async (ctx) => {
    const result = await handler(ctx);
    option ??= { value: await etagOption() };
    const etagOf = option.value;
    if (!etagOf || !(result instanceof HttpResponse) || result.status !== 200) return result;
    if (result.getHeader('ETag')) return result;
    const html = result.getBodyInit();
    if (typeof html !== 'string') return result;

    let path: string;
    try {
      path = new URL(ctx.url).pathname;
    } catch {
      path = '/';
    }
    let entry = remembered.get(path);
    if (entry?.html !== html) {
      entry = { html, etag: typeof etagOf === 'function' ? etagOf(html) : computeETag(html) };
    }
    // Least recently used first: a served path moves to the end.
    remembered.delete(path);
    remembered.set(path, entry);
    if (remembered.size > MAX_REMEMBERED_DOCUMENTS) {
      const oldest = remembered.keys().next().value;
      if (oldest !== undefined) remembered.delete(oldest);
    }
    return result.setHeader('ETag', entry.etag);
  };
}
