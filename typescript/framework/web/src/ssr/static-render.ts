import { HttpResponse } from '@putnami/application';
import { runInContext } from '@putnami/runtime';
import React from 'react';
import { renderToReadableStream } from 'react-dom/server';
import { StaticRouterProvider } from '../client/bindings/provider';
import { createStaticRouter } from '../client/bindings/static-router';
import { createStaticHandler, type StaticContext } from '../shared/router/static-handler';
import type { RouteObject } from '../shared/router.types';
import type { StaticHandlerCache } from './static-handlers';
import { DocumentMetaContext } from '../client/document/document-context';
import { SsrDocumentHelper } from '../client/document/document-ssr.helper';
import { type RouteStylesheets, withStylesheetLinks } from './route-stylesheets';
import { escapeHtml } from '../client/document/tag.utils';
import { scriptHashSource } from './static-script-hashes';
import { IslandModeContext } from '../client/island/island';
import { ISLAND_TAG } from '../client/island/island-types';
import { CsrfTokenContext } from '../shared/csrf-context';
import { I18nProvider } from '../shared/i18n/messages';
import { localeRoutes } from '../shared/i18n/route-aliases';
import { type LocaleServing, localePrefix } from '../shared/i18n/locale';
import {
  applyLocaleHead,
  createI18nState,
  htmlAttributes,
  type I18nRuntimeOptions,
  i18nPayloadScript,
  localeBasename,
  seedDocumentLocale,
} from './i18n/runtime';
import { answerLoaderExceptions } from './loader-exceptions';
import { createStaticRenderContext, isStaticRenderViolation, type StaticPathParams } from './static';
import { ensureDocumentMeta } from '../shared/context-slots';

export interface StaticRenderResult {
  /** The complete pre-rendered HTML document. */
  html: string;
  /** The HTTP status the route resolved to (200, or e.g. 404/redirect status). */
  status: number;
  /** Set when the route resolved to a redirect rather than HTML. */
  redirectLocation?: string;
  /**
   * The CSP hash source of each inline script of the document head: the page
   * carries no nonce, so its policy allows these scripts by their hashes.
   */
  scriptHashes?: string[];
}

interface StaticRenderOptions {
  /** The composed route tree (layouts + pages). */
  routes: RouteObject[];
  /** The route pattern being rendered (for diagnostics), e.g. `/tasks/:id`. */
  route: string;
  /** The concrete pathname to render, e.g. `/tasks/7`. */
  pathname: string;
  /** Concrete params for the pathname (passed to the build-time context). */
  params?: StaticPathParams;
  /** React-Router basename, when the app is mounted under a path prefix. */
  basename?: string;
  /** Build-time render timeout in milliseconds. */
  timeoutMs?: number;
  /** Extra HTML injected just before `</head>` (e.g. island stylesheet links). */
  headExtra?: string;
  /** The stylesheets of the application's routes: the page links those of the routes it matches. */
  stylesheets?: RouteStylesheets;
  /** Extra HTML injected just before `</body>` (e.g. island hydration scripts). */
  bodyExtra?: string;
  /**
   * URL of the islands hydration entry. When the rendered page contains island
   * markers this script is injected so the islands hydrate; otherwise the page
   * stays zero-JavaScript.
   */
  islandsScript?: string;
  /**
   * URL of the React file the islands entry imports, when React is a file of
   * its own: a page that loads the islands entry preloads it.
   */
  reactVendorScript?: string;
  /** The application's locales and catalogs, when it is localized. */
  i18n?: I18nRuntimeOptions;
  /**
   * Where the page is served. By default, as in production: a locale with a
   * domain at its domain, every other one on the site.
   */
  served?: LocaleServing;
  /**
   * The application's static handlers, built once per route tree, locale and
   * basename. Without it, each render builds its handler.
   */
  staticHandlers?: StaticHandlerCache;
}

/**
 * A static render left a Suspense boundary out of the page: its content could
 * not be inlined, so the page would show the boundary's fallback. The build
 * fails on it, as on a {@link StaticRenderViolation}.
 */
export class DeferredBoundaryError extends Error {
  constructor(
    readonly boundaryId: string,
    readonly page?: { route: string; pathname: string },
  ) {
    super(
      `static render${page ? ` of ${page.route} at ${page.pathname}` : ''}: the Suspense boundary B:${boundaryId} ` +
        'could not be inlined into the page. React writes a boundary apart from the page, to reveal it with a script, ' +
        'when it holds content that must load before it shows, such as an image inside a <ViewTransition>; the ' +
        "boundary's content was not found in the render, or the boundary contains itself.",
    );
    this.name = 'DeferredBoundaryError';
  }
}

/** Whether `err` is a {@link DeferredBoundaryError}. */
export function isDeferredBoundaryError(err: unknown): err is DeferredBoundaryError {
  return err instanceof DeferredBoundaryError;
}

/**
 * Text the splice never reads as markup, skipped whole: an element a browser
 * parses as raw text (script, style, and noscript, iframe, noembed, noframes
 * and xmp with scripting on), a CDATA section, a comment. A tag name ends at a
 * space, a `/` or a `>`, so `<script-runner>` is an element like any other,
 * and the match ignores case, as HTML does.
 */
const RAW_TEXT_ELEMENTS = 'script|style|noscript|iframe|noembed|noframes|xmp';
const RAW_TEXT = String.raw`<(${RAW_TEXT_ELEMENTS})(?=[\s/>])[^>]*>[\s\S]*?<\/\1(?=[\s/>])[^>]*>|<!\[CDATA\[[\s\S]*?\]\]>|<!--[\s\S]*?-->`;
const RAW_TEXT_START = new RegExp(`^<(?:${RAW_TEXT_ELEMENTS}|!)`, 'i');

/**
 * What reads the end of a hidden segment, by its container's tag: raw text, to
 * skip it, and the open and close tags of that name, so the segment's other
 * tags are passed over.
 */
const TAG_TOKEN_RES = new Map<string, RegExp>();
function tagTokens(tag: string): RegExp {
  let re = TAG_TOKEN_RES.get(tag);
  if (!re) {
    re = new RegExp(`${RAW_TEXT}|<(\\/?)${tag}(?=[\\s/>])[^>]*>`, 'gi');
    TAG_TOKEN_RES.set(tag, re);
  }
  return re;
}

/** The raw text alone: React's boundary markers are among its comments. */
const MARKER_TOKEN_RE = new RegExp(RAW_TEXT, 'gi');

/**
 * What a scan of the page stops at: raw text, to skip it, and the start of a
 * hidden segment. A pending boundary starts with one of the comments.
 */
const SCAN_RE = new RegExp(
  `${RAW_TEXT}|<(?:div hidden id="S:|(?:svg|math) aria-hidden="true" style="display:none" id="S:|table hidden[ >])`,
  'gi',
);

/** React's boundary markers: an opener (`<!--$-->`, `<!--$?-->`, `<!--$!-->`, `<!--$~-->`) or `<!--/$-->`. */
const BOUNDARY_MARKER = /^<!--(\/)?\$[?!~]?-->$/;

/** A pending boundary's placeholder, from its opening marker to the end of its template. */
const PLACEHOLDER_RE = /<!--\$\?--><template id="B:(\w+)"[^>]*><\/template>/y;

/**
 * The containers React's server renderer writes an outlined segment in, by
 * the element it sits in: `<div hidden>`, `<svg>` and `<math>` hidden by
 * style, `<table hidden>`, and a `<tbody>`, `<tr>` or `<colgroup>` in a
 * `<table hidden>`. The groups give the inner element and the segment id.
 */
const SEGMENT_OPEN_RE =
  /<(div) hidden id="S:(\w+)">|<(svg|math) aria-hidden="true" style="display:none" id="S:(\w+)">|<(table) hidden id="S:(\w+)">|<table hidden><(tbody|tr|colgroup) id="S:(\w+)">/y;

const PENDING_BOUNDARY = '<!--$?--><template id="B:';

/** The end of the element `tag` whose open tag ended at `from`, honouring nested elements of that name. */
function closingTagEnd(html: string, tag: string, from: number): { contentEnd: number; end: number } | undefined {
  const tokens = tagTokens(tag);
  tokens.lastIndex = from;
  let depth = 1;
  for (let m = tokens.exec(html); m !== null; m = tokens.exec(html)) {
    if (m[2] === undefined) continue;
    depth += m[2] ? -1 : 1;
    if (depth === 0) return { contentEnd: m.index, end: tokens.lastIndex };
  }
  return undefined;
}

/** The hidden segment that opens at `at`: its id, its content and where it ends. */
function segmentAt(html: string, at: number): { id: string; content: string; end: number } | undefined {
  SEGMENT_OPEN_RE.lastIndex = at;
  const open = SEGMENT_OPEN_RE.exec(html);
  if (!open) return undefined;
  const contentStart = SEGMENT_OPEN_RE.lastIndex;
  const tag = (open[1] ?? open[3] ?? open[5] ?? open[7]) as string;
  const inner = closingTagEnd(html, tag, contentStart);
  if (!inner) return undefined;
  let end = inner.end;
  // A table row group, row or column group is wrapped in its own hidden table.
  if (open[7] !== undefined) {
    if (!html.startsWith('</table>', end)) return undefined;
    end += '</table>'.length;
  }
  return {
    id: (open[2] ?? open[4] ?? open[6] ?? open[8]) as string,
    content: html.slice(contentStart, inner.contentEnd),
    end,
  };
}

/** Where the pending boundary that opens at `start` ends: after the `<!--/$-->` that closes it, past its fallback. */
function boundaryEnd(html: string, start: number): number | undefined {
  MARKER_TOKEN_RE.lastIndex = start;
  let depth = 0;
  for (let m = MARKER_TOKEN_RE.exec(html); m !== null; m = MARKER_TOKEN_RE.exec(html)) {
    const marker = BOUNDARY_MARKER.exec(m[0]);
    if (!marker) continue;
    depth += marker[1] ? -1 : 1;
    if (depth === 0) return MARKER_TOKEN_RE.lastIndex;
  }
  return undefined;
}

/** A piece of markup read token by token: its pending boundaries and hidden segments located, the rest kept. */
interface Scanned {
  /** The markup with every hidden segment and reveal script taken out, as pieces to join. */
  pieces: (string | { boundary: string })[];
}

/**
 * Reads `html` once, forward: copies its markup, takes out each hidden segment
 * into `segments` and each of React's reveal scripts, and replaces each pending
 * boundary, fallback included, with a reference to the segment that holds its
 * content. It stops only at raw text and at the starts of segments; a tag is
 * read in full only inside a segment or a fallback.
 *
 * @throws DeferredBoundaryError when a pending boundary's markers do not
 *   balance: its fallback cannot be told from the page.
 */
function scan(html: string, segments: Map<string, string>): Scanned {
  const pieces: Scanned['pieces'] = [];
  let copied = 0;
  SCAN_RE.lastIndex = 0;
  for (let m = SCAN_RE.exec(html); m !== null; m = SCAN_RE.exec(html)) {
    const at = m.index;
    const token = m[0];
    if (token.startsWith('<!--$?-->')) {
      PLACEHOLDER_RE.lastIndex = at;
      const placeholder = PLACEHOLDER_RE.exec(html);
      if (!placeholder) continue;
      const id = placeholder[1] as string;
      const end = boundaryEnd(html, at);
      if (end === undefined) throw new DeferredBoundaryError(id);
      pieces.push(html.slice(copied, at), { boundary: id });
      copied = end;
      SCAN_RE.lastIndex = end;
    } else if (token.startsWith('<script>') && /\$R[A-Z]/.test(token)) {
      // React's inline reveal script: a static page runs none.
      pieces.push(html.slice(copied, at));
      copied = SCAN_RE.lastIndex;
    } else if (!RAW_TEXT_START.test(token)) {
      const segment = segmentAt(html, at);
      if (!segment) continue;
      segments.set(segment.id, segment.content);
      pieces.push(html.slice(copied, at));
      copied = segment.end;
      SCAN_RE.lastIndex = segment.end;
    }
  }
  pieces.push(html.slice(copied));
  return { pieces };
}

/** The id of a pending boundary `html` still holds outside its raw text, if any. */
function pendingBoundary(html: string): string | undefined {
  MARKER_TOKEN_RE.lastIndex = 0;
  for (let m = MARKER_TOKEN_RE.exec(html); m !== null; m = MARKER_TOKEN_RE.exec(html)) {
    if (!m[0].startsWith('<!--$?-->')) continue;
    PLACEHOLDER_RE.lastIndex = m.index;
    const placeholder = PLACEHOLDER_RE.exec(html);
    if (placeholder) return placeholder[1];
  }
  return undefined;
}

/**
 * Inline React's out-of-order Suspense boundaries into a complete, in-order
 * fragment.
 *
 * The streaming renderer emits an outlined boundary as a
 * `<!--$?--><template id="B:n"></template>fallback<!--/$-->` placeholder, with
 * the real content appended later in a hidden segment, such as
 * `<div hidden id="S:n">…</div>` or, inside a table body,
 * `<table hidden><tbody id="S:n">…</tbody></table>`, and an inline reveal
 * script that splices them together on the client. Static pages have no client
 * runtime (and the site CSP forbids inline scripts), so this performs the same
 * splice at build time: every placeholder and its fallback are replaced by the
 * content, then the hidden segments and reveal scripts are dropped. The
 * document is read once, forward; each inlined content is read once too, and
 * the pieces are joined once.
 *
 * @throws DeferredBoundaryError when a boundary's content is missing or
 *   contains the boundary itself, when a boundary's markers do not balance,
 *   or when a placeholder is left after the splice: the page would show its
 *   fallback.
 */
export function inlineDeferredBoundaries(html: string): string {
  if (!html.includes(PENDING_BOUNDARY)) {
    return html;
  }
  const segments = new Map<string, string>();
  const page = scan(html, segments);
  if (!page.pieces.some((piece) => typeof piece !== 'string')) {
    return html;
  }
  // Segments are read before they are inlined: a segment may hold the content of a boundary written before it.
  const scanned = new Map<string, Scanned>();
  const out: string[] = [];
  const write = (pieces: Scanned['pieces'], open: Set<string>) => {
    for (const piece of pieces) {
      if (typeof piece === 'string') {
        out.push(piece);
        continue;
      }
      const id = piece.boundary;
      const content = segments.get(id);
      if (content === undefined || open.has(id)) throw new DeferredBoundaryError(id);
      let inner = scanned.get(id);
      if (!inner) {
        inner = scan(content, segments);
        scanned.set(id, inner);
      }
      open.add(id);
      out.push('<!--$-->');
      write(inner.pieces, open);
      out.push('<!--/$-->');
      open.delete(id);
    }
  };
  write(page.pieces, new Set());
  const inlined = out.join('');
  const left = inlined.includes(PENDING_BOUNDARY) ? pendingBoundary(inlined) : undefined;
  if (left !== undefined) throw new DeferredBoundaryError(left);
  return inlined;
}

/**
 * {@link inlineDeferredBoundaries} for the body of `page`: a boundary left out
 * names the route and the pathname that rendered it.
 */
export function inlineStaticBody(html: string, page: { route: string; pathname: string }): string {
  try {
    return inlineDeferredBoundaries(html);
  } catch (error) {
    if (isDeferredBoundaryError(error)) throw new DeferredBoundaryError(error.boundaryId, page);
    throw error;
  }
}

/**
 * The stream options of a static render. The document is read whole once every
 * boundary resolved: an infinite chunk size keeps React from outlining a
 * completed boundary for its size, so the body comes out in order.
 */
export const STATIC_STREAM_OPTIONS = Object.freeze({ progressiveChunkSize: Number.POSITIVE_INFINITY });

/**
 * Render a route to a complete, **zero-JavaScript** HTML document at build time.
 *
 * This is the SSG/ISR render path. Unlike the per-request SSR renderer it
 * carries no security context, no CSP nonce, no client hydration bootstrap and
 * no request data — a static page may not depend on the request (determinism
 * rule #1). Loaders run inside a frozen build-time context that throws
 * {@link StaticRenderViolation} on any request-scoped access. In place of a
 * nonce, the result lists the hashes of the inline scripts of its head.
 */
export async function renderStaticDocument(options: StaticRenderOptions): Promise<StaticRenderResult> {
  const { route, pathname, params = {}, timeoutMs = 10_000 } = options;
  const routes = options.routes;
  // The pathname carries the locale prefix; the router basename takes it off,
  // and a page served at its locale's domain is requested without it.
  const i18nState = options.i18n
    ? createI18nState(options.i18n, pathname, true, options.served ?? 'domain')
    : undefined;
  const basename = i18nState ? localeBasename(i18nState, options.basename) : options.basename;

  const localeTree = i18nState ? localeRoutes(routes, i18nState.settings, i18nState.locale) : routes;
  const staticHandler = options.staticHandlers
    ? options.staticHandlers.handler(
        routes,
        `${i18nState?.locale ?? ''}\u0000${basename ?? ''}`,
        () => localeTree,
        basename,
      )
    : createStaticHandler(localeTree, basename ? { basename } : undefined);
  const prefix = i18nState?.served === 'domain' ? localePrefix(i18nState.settings, i18nState.locale) : '';
  const url = new URL(pathname.slice(prefix.length) || '/', 'http://localhost');
  const request = new Request(url.toString(), { method: 'GET' });

  const ctx = createStaticRenderContext(route, params) as unknown as Record<string, unknown>;

  let queryResult: StaticContext | Response;
  try {
    queryResult = (await runInContext(ctx as never, () => staticHandler.query(request))) as StaticContext | Response;
  } catch (error) {
    // Re-throw determinism violations untouched so the build fails loudly.
    if (isStaticRenderViolation(error)) {
      throw error;
    }
    throw error;
  }

  // A loader threw a Response (redirect / error). Static pages should not
  // redirect, but surface it so the caller can decide (skip + warn).
  if (queryResult instanceof Response) {
    const location = queryResult.headers.get('Location') ?? undefined;
    return { html: '', status: queryResult.status, redirectLocation: location };
  }

  const context = queryResult as StaticContext;
  if (context.errors) {
    for (const err of Object.values(context.errors)) {
      if (isStaticRenderViolation(err)) {
        throw err;
      }
    }
  }
  // A loader `HttpException` renders the not-found or error boundary with its
  // own status, as live SSR does, instead of a 500, and an unexpected error
  // renders the generic 500 whatever the build's mode: no message is prebuilt.
  await answerLoaderExceptions(context, { exposeErrors: false });

  const router = createStaticRouter(localeTree, context);
  const documentMeta = ensureDocumentMeta(ctx);
  if (i18nState) seedDocumentLocale(documentMeta, i18nState);

  const pageTree = React.createElement(
    IslandModeContext.Provider,
    { value: 'static' as const },
    React.createElement(
      CsrfTokenContext.Provider,
      { value: undefined },
      React.createElement(
        DocumentMetaContext.Provider,
        { value: documentMeta },
        React.createElement(StaticRouterProvider, { router }),
      ),
    ),
  );
  const tree = i18nState ? React.createElement(I18nProvider, { value: i18nState }, pageTree) : pageTree;

  const controller = new AbortController();
  const timeoutId = setTimeout(() => controller.abort(), timeoutMs);
  let bodyHtml: string;
  try {
    // Render inside the request-free context so AsyncLocalStorage-backed document
    // helpers (Style/Favicon/HeaderLink/Meta) resolve the same `documentMeta`
    // that `headHtml` reads below; otherwise their <head> contributions (fonts,
    // favicon, inline CSS) are silently dropped from the static output. The
    // context is the determinism proxy, so any request-scoped access during
    // render still throws StaticRenderViolation.
    bodyHtml = await runInContext(ctx as never, async () => {
      const stream = await renderToReadableStream(tree, {
        ...STATIC_STREAM_OPTIONS,
        signal: controller.signal,
        onError: (err) => {
          if (isStaticRenderViolation(err)) throw err;
        },
      });
      await stream.allReady;
      return new Response(stream).text();
    });
  } finally {
    clearTimeout(timeoutId);
  }

  // With STATIC_STREAM_OPTIONS the body comes out in order, and the splice
  // returns after one `includes`. React still outlines a boundary that holds
  // suspensey content, such as an image inside a view transition: a
  // `<template id="B:n">` placeholder plus a trailing `<div hidden id="S:n">`,
  // spliced on the client by inline reveal scripts. A static page ships no
  // React runtime and the site CSP forbids inline scripts, so the splice is
  // kept as a guard: it inlines such a boundary at build time, so the document
  // stays complete, in order and zero-JavaScript.
  bodyHtml = inlineStaticBody(bodyHtml, { route, pathname });

  if (i18nState) applyLocaleHead(documentMeta, i18nState);
  // Only ship island JS when the page actually contains island markers — a
  // static page with no islands stays zero-JavaScript.
  const hasIslands = bodyHtml.includes(`<${ISLAND_TAG}`);
  const islandScriptTag =
    hasIslands && options.islandsScript
      ? `<script type="module" src="${escapeHtml(options.islandsScript)}"></script>`
      : '';
  // The islands entry imports the React file: the head starts its download.
  const reactPreload =
    islandScriptTag && options.reactVendorScript
      ? `<link rel="modulepreload" href="${escapeHtml(options.reactVendorScript)}">`
      : '';

  const docHelper = new SsrDocumentHelper(documentMeta);
  const headHtml = docHelper.headHtml || '<head></head>';
  const headLinks = reactPreload + (options.stylesheets?.links(context.matches.map((m) => m.route.id)) ?? '');
  const headWithStyles = headLinks ? withStylesheetLinks(headHtml, headLinks) : headHtml;
  const headWithExtra = options.headExtra
    ? headWithStyles.replace('</head>', `${options.headExtra}</head>`)
    : headWithStyles;
  // Islands read their locale from a data block, which a strict CSP allows:
  // the browser never runs it. A page without islands ships none.
  const i18nScript = hasIslands && options.i18n && i18nState ? i18nPayloadScript(options.i18n, i18nState, false) : '';
  const bodyExtra = `${options.bodyExtra ?? ''}${i18nScript}${islandScriptTag}`;

  const html =
    `<!DOCTYPE html><html ${htmlAttributes(docHelper.lang, i18nState)}>${headWithExtra}` +
    `<body><div id="root">${bodyHtml}</div>${bodyExtra}</body></html>`;

  const status = context.statusCode && context.statusCode !== 200 ? context.statusCode : 200;
  return { html, status, scriptHashes: [...new Set(docHelper.inlineScripts.map(scriptHashSource))] };
}

/**
 * Build an {@link HttpResponse} from a pre-rendered static HTML string.
 */
export function staticHtmlResponse(html: string, status = 200): HttpResponse {
  return new HttpResponse(html, {
    status,
    headers: { 'content-type': 'text/html;charset=utf-8' },
  });
}

/**
 * Build a redirect {@link HttpResponse}. Used when a static route's loader
 * resolves to a redirect during a live (non-prebuilt) render — e.g. legacy URL
 * redirects on an otherwise pre-rendered catch-all route.
 */
export function staticRedirectResponse(location: string, status = 301): HttpResponse {
  return new HttpResponse('', {
    status,
    headers: { location },
  });
}
