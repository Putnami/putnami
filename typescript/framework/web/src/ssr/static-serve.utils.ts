import { realpathSync } from 'node:fs';
import { relative as relativePath, sep } from 'node:path';
import { file } from 'bun';
import {
  CSP_SCRIPT_HASHES_CONTEXT_KEY,
  cache,
  evictCache,
  type HttpRequestContext,
  type RouteHandler,
} from '@putnami/application';
import { joinPath } from '@putnami/utils';
import { useLogger } from '@putnami/runtime';
import type { StaticConfig, StaticPathParams } from './static';
import { staticHtmlPath } from './static';
import { readStaticBuildVersion, restampBuildVersion } from './static-build-version';
import { readStaticScriptHashes, type StaticScriptHashes } from './static-script-hashes';
import { PRERENDERED_PATH_CONTEXT_KEY, setContextSlot } from '../shared/context-slots';
import { type StaticRenderResult, staticHtmlResponse, staticRedirectResponse } from './static-render';
import { HTML_DOCUMENT_ENCODINGS_CONTEXT_KEY, type DocumentEncodings } from './html-compression';

const CACHE_NAME = 'web-static';

// ---------------------------------------------------------------------------
// ISR tag registry — maps a revalidation tag to the cache keys that carry it,
// so `revalidateTag('posts')` invalidates exactly the pages built from `posts`.
// ---------------------------------------------------------------------------

const tagRegistry = new Map<string, Set<string>>();

// Cache keys whose build output has already been served once. After the first
// serve, an ISR refresh renders fresh HTML rather than re-reading the (now
// stale) build output.
const seeded = new Set<string>();

// Tags revalidated at least once in this process. A tag is recorded here even
// when it currently has no registered cache keys, so a revalidation that
// happens BEFORE a page is first requested — e.g. a content-overlay swap on a
// cold, scaled-from-zero instance — still forces that page to render live on
// its first serve instead of caching now-stale build output for a full TTL.
const revalidatedTags = new Set<string>();

function registerTags(tags: readonly string[] | undefined, cacheKey: string): void {
  if (!tags) return;
  for (const tag of tags) {
    let set = tagRegistry.get(tag);
    if (!set) {
      set = new Set<string>();
      tagRegistry.set(tag, set);
    }
    set.add(cacheKey);
  }
}

/**
 * Revalidate every ISR page associated with `tag`, dropping its cached HTML so
 * the next request re-renders it. Mirrors Next's `revalidateTag` and reuses the
 * framework's existing tag/eviction cache.
 *
 * @returns the number of cached pages evicted.
 */
export async function revalidateTag(tag: string): Promise<number> {
  // Mark the tag stale first — before the early return — so a revalidation
  // with no cached pages yet still suppresses build output on later cold serves.
  revalidatedTags.add(tag);
  const keys = tagRegistry.get(tag);
  if (!keys || keys.size === 0) return 0;
  let evicted = 0;
  for (const key of keys) {
    evicted += await evictCache(`${CACHE_NAME}:${key}`);
  }
  return evicted;
}

/** Test helper: clear the in-memory tag registry and seed tracking. */
export function clearTagRegistry(): void {
  tagRegistry.clear();
  seeded.clear();
  revalidatedTags.clear();
}

/**
 * Whether any of `tags` has been revalidated in this process. Once a tag is
 * revalidated its pages must render live rather than serve build output — even
 * on a first serve — because the build artifact is stale relative to the
 * revalidated content (e.g. an active runtime content overlay).
 */
function tagsRevalidated(tags: readonly string[] | undefined): boolean {
  return tags?.some((tag) => revalidatedTags.has(tag)) ?? false;
}

/** Test helper: read the cache keys registered under a tag. */
export function tagsFor(tag: string): readonly string[] {
  return [...(tagRegistry.get(tag) ?? [])];
}

// ---------------------------------------------------------------------------
// Static serve handler
// ---------------------------------------------------------------------------

/** A resolved page to serve: HTML (with status), or a loader-driven redirect. */
interface ServedPage {
  html: string;
  status: number;
  /** Set when the route resolved to a redirect (e.g. a legacy-URL redirect). */
  redirect?: string;
  /** The CSP hash sources of the inline scripts of the page head. */
  scriptHashes?: readonly string[];
  /**
   * The compressed bytes of `html`, by coding, for a pre-rendered SSG file
   * this handler keeps. Absent on a page rendered for one request.
   */
  encodings?: DocumentEncodings;
}

/**
 * A served page, frozen with its hashes: the in-memory cache keeps a frozen
 * value as it is, where it would copy the whole document on each write and
 * each hit.
 */
function servedPage(page: ServedPage): ServedPage {
  const scriptHashes = page.scriptHashes ? Object.freeze([...page.scriptHashes]) : undefined;
  return Object.freeze({ ...page, scriptHashes });
}

/**
 * The cached ISR and live documents of one route whose compressed bytes the
 * route keeps, at most: the first ones it serves. A cached document of
 * another key is compressed for each request, at the per-request levels.
 */
const MAX_KEPT_CACHED_DOCUMENTS = 1024;

/** The page a static render resolved to. */
function renderedPage(result: StaticRenderResult): ServedPage {
  return servedPage({
    html: result.html,
    status: result.status,
    redirect: result.redirectLocation,
    scriptHashes: result.scriptHashes,
  });
}

interface StaticServeOptions {
  /** The React-Router route pattern (e.g. `/tasks/:id`) for diagnostics + render. */
  route: string;
  staticConfig: StaticConfig;
  /** Absolute directory holding the pre-rendered HTML files. */
  staticDir: string;
  /** App basename, when mounted under a path prefix. */
  basename?: string;
  /** Live (re-)render used for ISR refresh and for paths missing from the build. */
  render: (pathname: string, params: StaticPathParams) => Promise<StaticRenderResult>;
  /**
   * The live render of a request the build output does not apply to, such as
   * a localized page on a preview host; `undefined` when the output applies.
   */
  renderLive?: (
    ctx: HttpRequestContext,
  ) => ((pathname: string, params: StaticPathParams) => Promise<StaticRenderResult>) | undefined;
  /**
   * Version of the running build. A pre-rendered page is served with the
   * version it was rendered with replaced by this one; without it, the page is
   * served as rendered.
   */
  currentVersion?: () => string | undefined;
}

function pathnameFromContext(ctx: HttpRequestContext, basename?: string): string {
  let pathname: string;
  try {
    // The routed URL: on a locale's domain, the page's path with its prefix.
    pathname = new URL(ctx.url).pathname;
  } catch {
    pathname = '/';
  }
  if (basename && basename !== '/' && pathname.startsWith(basename)) {
    pathname = pathname.slice(basename.length) || '/';
    if (!pathname.startsWith('/')) pathname = `/${pathname}`;
  }
  return pathname;
}

/**
 * The path a page file of the static directory was pre-rendered for, the
 * inverse of {@link staticHtmlPath}: `index.html` is `/`, `blog/hello.html` is
 * `/blog/hello`.
 */
function pagePathOf(relative: string): string {
  const page = relative.slice(0, -'.html'.length);
  return page === 'index' ? '/' : `/${page}`;
}

/** `path` under the application's basename, as the request carries it. */
function withBasename(basename: string | undefined, path: string): string {
  if (!basename || basename === '/') return path;
  const base = basename.endsWith('/') ? basename.slice(0, -1) : basename;
  return path === '/' ? base || '/' : `${base}${path}`;
}

/**
 * Read a pre-rendered page and restamp the build version it was rendered with
 * to the running build's version: a cache restore or a container can serve
 * pages rendered at another commit.
 */
async function readPrebuilt(filePath: string, restamp: (html: string) => string): Promise<string | undefined> {
  const handle = file(filePath);
  if (!(await handle.exists())) return undefined;
  return restamp(await handle.text());
}

/** A live render the cache does not keep, answered as it is. */
class UncachedPage {
  constructor(readonly page: ServedPage) {}
}

/**
 * Build the runtime handler for a `.static()` route.
 *
 * - **SSG**: serves the pre-rendered HTML file, read and restamped once per
 *   page, then from memory. If the requested path was not enumerated at
 *   build, it is rendered live (and not cached).
 * - **ISR (`seconds`)**: serves the pre-rendered HTML, treated as a cache entry
 *   with a TTL; once stale, the next request re-renders and replaces it.
 * - **ISR (`tags`)**: the entry is registered under its tags so
 *   {@link revalidateTag} can evict it on demand.
 *
 * Static output is always zero-JavaScript (the same render path as the build).
 */
export function staticServeHandler(options: StaticServeOptions): RouteHandler {
  const { route, staticConfig, staticDir, basename, render, renderLive, currentVersion } = options;
  const isIsr = staticConfig.mode === 'isr';
  const ttlMs = staticConfig.revalidate?.seconds ? staticConfig.revalidate.seconds * 1000 : undefined;
  const tags = staticConfig.revalidate?.tags;
  // The record is read on the first pre-rendered serve: the build output may
  // not exist yet when the handler is created.
  let renderedVersion: { value: string | undefined } | undefined;
  const restamp = (html: string) => {
    renderedVersion ??= { value: readStaticBuildVersion(staticDir) };
    return restampBuildVersion(html, renderedVersion.value, currentVersion?.());
  };

  // A pre-rendered SSG page never changes while the process runs: its file is
  // read and restamped once, then served from memory. Pages are kept by file,
  // and only under the name the build wrote: a file that does not exist, or a
  // name that reaches it another way (another letter case on a
  // case-insensitive file system, a link), is served but not kept. Memory is
  // therefore bounded by the pages the build wrote for this route, whatever
  // pathnames clients send; a path missing from the build is looked up again
  // on each request and renders live. Concurrent first requests share one read.
  const prebuiltPages = new Map<string, Promise<{ html: string; encodings: DocumentEncodings } | undefined>>();
  let canonicalStaticDir: string | undefined;
  const isCanonical = (filePath: string, relative: string): boolean => {
    try {
      canonicalStaticDir ??= realpathSync.native(staticDir);
      return realpathSync.native(filePath) === joinPath(canonicalStaticDir, relative);
    } catch {
      return false;
    }
  };
  /** The name the build wrote a page file under, relative to the static directory. */
  const writtenName = (filePath: string): string | undefined => {
    try {
      canonicalStaticDir ??= realpathSync.native(staticDir);
      return relativePath(canonicalStaticDir, realpathSync.native(filePath)).split(sep).join('/');
    } catch {
      return undefined;
    }
  };
  // Read with the first pre-rendered page, as the version record. A page read
  // under another name, such as another letter case on a case-insensitive
  // file system, is looked up under the name the build wrote it.
  let recordedHashes: StaticScriptHashes | undefined;
  const prebuiltServed = (pathname: string, html: string): ServedPage => {
    recordedHashes ??= readStaticScriptHashes(staticDir);
    const relative = staticHtmlPath(pathname);
    const written = recordedHashes[relative] ? relative : writtenName(joinPath(staticDir, relative));
    return servedPage({ html, status: 200, scriptHashes: written === undefined ? undefined : recordedHashes[written] });
  };
  const prebuiltPage = (pathname: string): Promise<{ html: string; encodings: DocumentEncodings } | undefined> => {
    const relative = staticHtmlPath(pathname);
    const filePath = joinPath(staticDir, relative);
    let page = prebuiltPages.get(filePath);
    if (!page) {
      // The page's compressed bytes are kept with it, as long as it is kept.
      page = readPrebuilt(filePath, restamp).then((html) => (html === undefined ? undefined : { html, encodings: {} }));
      prebuiltPages.set(filePath, page);
      page.then(
        (html) => {
          if (html === undefined || !isCanonical(filePath, relative)) prebuiltPages.delete(filePath);
        },
        () => prebuiltPages.delete(filePath),
      );
    }
    return page;
  };
  const readBuildOutput = (pathname: string) => readPrebuilt(joinPath(staticDir, staticHtmlPath(pathname)), restamp);

  // The path each page file the build wrote was pre-rendered for, by file. A
  // request names a page only when its file name, leading and trailing slashes
  // aside, is the very name the build wrote: `/docs//guide` reaches
  // `docs/guide.html` but names nothing. The map, and the values a request can be told, are
  // therefore bounded by the pages of the build.
  const prerenderedPaths = new Map<string, string>();
  const prerenderedPathOf = (pathname: string): string | undefined => {
    const relative = staticHtmlPath(pathname);
    const known = prerenderedPaths.get(relative);
    if (known !== undefined) return known;
    if (writtenName(joinPath(staticDir, relative)) !== relative) return undefined;
    const path = withBasename(basename, pagePathOf(relative));
    prerenderedPaths.set(relative, path);
    return path;
  };

  // The compressed bytes of the documents the cache serves, by cache key, kept
  // while the cache serves the same document: an entry another process filled,
  // or one read back after a restart, is kept at its first serve here.
  const cachedEncodings = new Map<string, { html: string; encodings: DocumentEncodings }>();
  const keptEncodings = (key: string, page: ServedPage): DocumentEncodings | undefined => {
    if (page.status !== 200 || page.redirect !== undefined) return undefined;
    let entry = cachedEncodings.get(key);
    if (!entry && cachedEncodings.size >= MAX_KEPT_CACHED_DOCUMENTS) return undefined;
    if (entry?.html !== page.html) {
      entry = { html: page.html, encodings: {} };
      cachedEncodings.set(key, entry);
    }
    return entry.encodings;
  };

  // The page carries no nonce: the security headers allow its head scripts
  // by the hashes published on the request context.
  const toResponse = (ctx: HttpRequestContext, served: ServedPage, cacheKey?: string, pathname?: string) => {
    if (served.redirect !== undefined) return staticRedirectResponse(served.redirect, served.status);
    if (pathname !== undefined && served.status === 200) {
      const path = prerenderedPathOf(pathname);
      if (path !== undefined) setContextSlot(ctx, PRERENDERED_PATH_CONTEXT_KEY, path);
    }
    if (served.scriptHashes && served.scriptHashes.length > 0) {
      setContextSlot(ctx, CSP_SCRIPT_HASHES_CONTEXT_KEY, served.scriptHashes);
    }
    const encodings = served.encodings ?? (cacheKey === undefined ? undefined : keptEncodings(cacheKey, served));
    if (encodings) setContextSlot(ctx, HTML_DOCUMENT_ENCODINGS_CONTEXT_KEY, { html: served.html, encodings });
    return staticHtmlResponse(served.html, served.status);
  };

  return async (ctx) => {
    const pathname = pathnameFromContext(ctx, basename);
    const params = (ctx.params ?? {}) as StaticPathParams;

    // A request the build output does not apply to is rendered once and kept
    // apart from the build output, with the same lifetime and tags. Only a
    // page is kept: a path that answers anything else would let a client
    // fill the cache with the paths it picks.
    const live = renderLive?.(ctx);
    if (live) {
      const liveKey = `live:${route}:${pathname}`;
      let liveBuilder = cache(CACHE_NAME).for(liveKey);
      if (ttlMs) liveBuilder = liveBuilder.ttl(ttlMs);
      try {
        const served = await liveBuilder.fetch<ServedPage>(async () => {
          const page = renderedPage(await live(pathname, params));
          if (page.status !== 200 || page.redirect !== undefined) throw new UncachedPage(page);
          registerTags(tags, liveKey);
          return page;
        });
        return toResponse(ctx, served, liveKey);
      } catch (error) {
        if (error instanceof UncachedPage) return toResponse(ctx, error.page);
        throw error;
      }
    }

    const produce = async (): Promise<ServedPage> => {
      // ISR keeps its served HTML in the `web-static` cache and reads the build
      // output only on its first serve or after a failed refresh.
      if (isIsr) {
        const prebuilt = await readBuildOutput(pathname);
        if (prebuilt !== undefined) return prebuiltServed(pathname, prebuilt);
      } else {
        const prebuilt = await prebuiltPage(pathname);
        if (prebuilt !== undefined)
          return { ...prebuiltServed(pathname, prebuilt.html), encodings: prebuilt.encodings };
      }
      // Not pre-rendered (e.g. a legacy URL the loader redirects, or a path
      // missing from `paths()`): render live and honour any loader redirect.
      return renderedPage(await render(pathname, params));
    };

    if (!isIsr) {
      return toResponse(ctx, await produce(), undefined, pathname);
    }

    // ISR: cache the served HTML and re-render it once the TTL lapses or a tag
    // is revalidated. On a TTL refresh we re-render live so the page stays fresh.
    const cacheKey = `${route}:${pathname}`;
    registerTags(tags, cacheKey);

    const refresh = async (): Promise<ServedPage> => {
      try {
        return renderedPage(await render(pathname, params));
      } catch (error) {
        useLogger('@putnami/web').warn(`ISR re-render failed for ${pathname}; serving build output`, error);
        return produce();
      }
    };

    const fill = async (): Promise<ServedPage> => {
      // First serve: use the build output, but only while the page's tags are
      // still fresh. Every later cache miss (TTL lapse or tag revalidation), and
      // any first serve after one of the page's tags was already revalidated,
      // renders fresh so stale build HTML is never (re-)served.
      if (!seeded.has(cacheKey) && !tagsRevalidated(tags)) {
        const prebuilt = await readBuildOutput(pathname);
        if (prebuilt !== undefined) {
          seeded.add(cacheKey);
          return prebuiltServed(pathname, prebuilt);
        }
      }
      seeded.add(cacheKey);
      return refresh();
    };

    let builder = cache(CACHE_NAME).for(cacheKey);
    if (ttlMs) builder = builder.ttl(ttlMs);
    const served = await builder.fetch<ServedPage>(fill);
    return toResponse(ctx, served, cacheKey, pathname);
  };
}
