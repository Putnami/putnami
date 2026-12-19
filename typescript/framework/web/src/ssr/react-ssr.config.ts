import { ArrayOf, Config, Default, Int, MapOf, Optional, shouldExposeErrorStack } from '@putnami/runtime';
import type { ReactElement, ReactNode } from 'react';
import { DEFAULT_CRAWLER_USER_AGENTS } from './crawlers';

export const PutnamiReactConfig = Config('putnami.react', {
  /**
   * The pages folder, relative to the project root (default: `src/app`). The
   * generate step and the server read it from the configuration files alone.
   */
  scanPath: Optional(String),
  /** Several pages folders, each under its route prefix; read like `scanPath`. */
  scanRoots: Optional(
    ArrayOf({
      path: String,
      routePrefix: Optional(String),
    }),
  ),
  ssrTimeout: Default(Int, 3000),
  /**
   * Pattern of the user agents whose SSR response waits for every Suspense
   * boundary before the head, case-insensitive: search crawlers and
   * link-preview agents, which read the head without running JavaScript. Every
   * other request receives the head and the shell as soon as the shell is
   * ready. An empty string streams every request.
   */
  crawlerUserAgents: Default(String, DEFAULT_CRAWLER_USER_AGENTS),
  /** Timeout (ms) for client-side loader/action data fetches. */
  clientFetchTimeout: Default(Int, 30_000),
  /** Maximum entries in the SSR module and page-data LRU caches before eviction. */
  moduleCacheSize: Default(Int, 500),
  /**
   * Whether `handleRenderError` may put the raw error into the 500 page.
   *
   * The default is read at module load through {@link shouldExposeErrorStack},
   * not written as `process.env.NODE_ENV !== 'production'`: the bundler folds
   * that expression to `true` when this package is published, so the
   * consumer's `NODE_ENV` would never reach the default.
   */
  isDevelopment: Default(Boolean, shouldExposeErrorStack()),
  /**
   * Emit secure-by-default response headers (Content-Security-Policy with the
   * per-request hydration nonce, X-Content-Type-Options: nosniff,
   * Referrer-Policy, etc.) on SSR responses. Set to `false` to opt out, e.g.
   * when you register your own `securityHeaders()` plugin or a reverse proxy
   * adds them. `react()` also takes the options of `http({ securityHeaders })`,
   * such as `contentSecurityPolicy`. Default: `true`.
   */
  securityHeaders: Default(Boolean, true),
  /**
   * Validate CSRF tokens on `action()` POST endpoints (double-submit cookie
   * via CsrfMiddleware). Page GETs issue the `_csrf` cookie; unsafe requests
   * must echo it back via the `X-CSRF-Token` header (done automatically by the
   * client action handler) or a `_csrf` form field (`<CsrfInput />`), or they
   * are rejected with 403. Set to `false` to opt out, e.g. when a reverse
   * proxy or your own CsrfMiddleware handles CSRF. Default: `true`.
   */
  csrf: Default(Boolean, true),
  /**
   * Compress page HTML for a request whose Accept-Encoding accepts it: Brotli
   * first, then gzip. A rendered page compresses as it streams; a pre-rendered
   * page, once per document. Every page answer varies on Accept-Encoding. Set
   * to `false` to send pages plain, e.g. when a reverse proxy compresses them.
   * Default: `true`.
   */
  compression: Default(Boolean, true),
  /**
   * Build React into one client file of its own, `react.<hash>.js`, named by a
   * hash of its bytes, which the hydration and islands bundles import and the
   * pages preload. A deploy that leaves React unchanged keeps its URL, so a
   * returning visitor downloads only the application code. A first visit with
   * an empty cache pays about 4.4 KB gzip and one request more. Set to `false`
   * to keep React in each bundle. The generate step reads it; `react()`
   * does not take it. Default: `true`.
   */
  vendorChunk: Default(Boolean, true),
  /**
   * The public settings: values client code reads as `process.env.<name>`, at
   * module scope too. The production client build inlines each one, the
   * development server sets it before any client module, and the server
   * render reads the same value. A value is the build's: a new value needs a
   * new build. No variable the block does not list reaches the bundle. The
   * generate step reads it; `react()` does not take it.
   */
  public: Optional(MapOf(String, String)),
});

const PAGES_FOLDER_SETTING =
  'the generate step and the server read the pages folder from scanPath or scanRoots under putnami.react: ' +
  'in a configuration file';

/**
 * The options earlier docs showed that no reader applies, with what happens
 * instead. The generation configuration warns about each one it is given, and
 * the server about `scanFolder` and `autoScan` under `putnami.react:`.
 */
export const RETIRED_REACT_OPTIONS = {
  minify: 'the production client build is always minified',
  sourcemap: 'the production client build writes no source maps',
  splitting: 'the production client build always splits its chunks',
  buildEnable: 'the generate step always builds the client',
  scriptsFolder: 'the client scripts are written under react/ in .gen/<publicFolder>/',
  scanFolder: PAGES_FOLDER_SETTING,
  autoScan: PAGES_FOLDER_SETTING,
} as const;

/** The warning for a retired option, named as the place that gave it. */
export function retiredOptionWarning(place: string, key: keyof typeof RETIRED_REACT_OPTIONS): string {
  return `${place} has no effect: ${RETIRED_REACT_OPTIONS[key]}. Remove the option.`;
}

/**
 * The warning for a `putnami:` setting given where nothing reads it, named as
 * the place that gave it: the generate step, the client build and the server
 * read these settings from the configuration files alone.
 */
export function configurationFileWarning(place: string, key: string): string {
  return (
    `${place} has no effect: set ${key} under putnami: in a configuration file (conf/.env.yaml), ` +
    'which the generate step, the client build and the server read.'
  );
}

/** The settings that name the pages folder, which only the configuration files set. */
export const PAGES_FOLDER_KEYS = ['scanPath', 'scanRoots'] as const;

/**
 * The warning for a pages folder setting given where nothing reads it, named
 * as the place that gave it: the generate step and the server read the pages
 * folder from the configuration files alone, so both name the same folder.
 */
export function pagesFolderWarning(place: string, key: (typeof PAGES_FOLDER_KEYS)[number]): string {
  return (
    `${place} has no effect: set ${key} under putnami.react: in a configuration file (conf/.env.yaml), ` +
    'which the generate step and the server read.'
  );
}

export interface PutnamiReactConfigExtras {
  page?: ({ children }: { children?: ReactNode }) => ReactElement;
  notFound?: ({ children }: { children?: ReactNode }) => ReactElement;
  /**
   * Pre-loaded module to use instead of dynamic import in warmup.
   * Pass the already-imported generated `.react-application.gen.tsx` module
   * to enable bundled builds where dynamic imports cannot be resolved.
   *
   * @example
   * ```typescript
   * import * as reactModule from './.gen/src/app/.react-application.gen.tsx';
   * app.use(react({ preloadedModule: reactModule }));
   * ```
   */
  preloadedModule?: Record<string, unknown>;
}
