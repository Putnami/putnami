/**
 * Router prototype: the route table, matching, the server's match-and-load and
 * the browser router's navigation, with the semantics `@putnami/web` reads from
 * React Router today. It is measured by `bench.ts` beside React Router; nothing
 * imports it outside this folder, and no test, build or CI run executes it.
 */

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

export type Params = Record<string, string | undefined>;

export interface LoaderArgs {
  request: Request;
  params: Params;
  context?: unknown;
}

export interface ShouldRevalidateArgs {
  currentUrl: URL;
  currentParams: Params;
  nextUrl: URL;
  nextParams: Params;
  formMethod?: string;
  formAction?: string;
  formData?: FormData;
  actionResult?: unknown;
  defaultShouldRevalidate: boolean;
}

export interface RouteObject {
  id?: string;
  path?: string;
  index?: boolean;
  caseSensitive?: boolean;
  children?: RouteObject[];
  loader?: (args: LoaderArgs) => unknown;
  action?: (args: LoaderArgs) => unknown;
  shouldRevalidate?: (args: ShouldRevalidateArgs) => boolean;
  lazy?: () => Promise<Partial<RouteObject>>;
  element?: unknown;
  errorElement?: unknown;
  Component?: unknown;
  ErrorBoundary?: unknown;
  handle?: unknown;
}

export interface RouteMatch {
  route: RouteObject & { id: string };
  params: Params;
  pathname: string;
  pathnameBase: string;
}

/** 0 static, 1 dynamic, 2 optional dynamic, 3 splat, 4 optional static; then whether it matches case. */
type Segment = [kind: 0 | 1 | 2 | 3 | 4, value: string, caseSensitive?: boolean];

interface Branch {
  routes: (RouteObject & { id: string })[];
  /** Index in `segments` where each route of `routes` ends. */
  ends: number[];
  segments: Segment[];
  score: number;
}

export interface RouteTable {
  routes: RouteObject[];
  branches: Branch[];
  byId: Map<string, RouteObject & { id: string }>;
}

function parseSegments(path: string, caseSensitive = false): Segment[] {
  const out: Segment[] = [];
  for (const part of path.split('/')) {
    if (!part) continue;
    const optional = part.endsWith('?');
    const name = optional ? part.slice(0, -1) : part;
    if (part === '*') out.push([3, '*']);
    else if (part[0] === ':') out.push([optional ? 2 : 1, name.slice(1)]);
    else out.push([optional ? 4 : 0, name, caseSensitive]);
  }
  return out;
}

/** Ids, branches and ranks of a route tree, computed once per tree. */
export function createRouteTable(routes: RouteObject[]): RouteTable {
  const branches: Branch[] = [];
  const byId = new Map<string, RouteObject & { id: string }>();
  /** The routes of a branch, its segments and the route each segment belongs to. */
  type Chain = { routes: (RouteObject & { id: string })[]; segments: Segment[]; owners: number[] };
  const walk = (list: RouteObject[], parentId: string, parent: Chain | undefined) => {
    list.forEach((route, i) => {
      const id = route.id ?? (parentId ? `${parentId}-${i}` : String(i));
      route.id = id;
      const withId = route as RouteObject & { id: string };
      byId.set(id, withId);
      const depth = parent?.routes.length ?? 0;
      const own = route.path ? parseSegments(route.path, route.caseSensitive) : [];
      const absolute = route.path?.startsWith('/');
      const chain: Chain = {
        routes: [...(parent?.routes ?? []), withId],
        segments: absolute ? own : [...(parent?.segments ?? []), ...own],
        owners: absolute ? own.map(() => depth) : [...(parent?.owners ?? []), ...own.map(() => depth)],
      };
      if (route.children?.length) walk(route.children, id, chain);
      if (route.path !== undefined || route.index) {
        for (const variant of explode(chain.segments, chain.owners)) {
          let score = variant.segments.length + (route.index ? 2 : 0);
          for (const [kind] of variant.segments) score += kind === 0 ? 10 : kind === 3 ? -2 : 3;
          const ends = chain.routes.map((_, r) => variant.owners.filter((owner) => owner <= r).length);
          branches.push({ routes: chain.routes, ends, segments: variant.segments, score });
        }
      }
    });
  };
  walk(routes, '', undefined);
  // Stable: equal scores keep the order of the tree, children before their parent.
  branches.sort((a, b) => b.score - a.score);
  return { routes, branches, byId };
}

/**
 * Splits optional segments into one branch with each and one without, present first, as React Router
 * ranks them: `/:lang?/about` gives `/:lang/about` and `/about`.
 */
function explode(segments: Segment[], owners: number[]): { segments: Segment[]; owners: number[] }[] {
  let variants: { segments: Segment[]; owners: number[] }[] = [{ segments: [], owners: [] }];
  segments.forEach((segment, i) => {
    const [kind, value, caseSensitive] = segment;
    const owner = owners[i] as number;
    const required: Segment = kind === 2 ? [1, value] : kind === 4 ? [0, value, caseSensitive] : segment;
    const next: { segments: Segment[]; owners: number[] }[] = [];
    for (const v of variants) {
      next.push({ segments: [...v.segments, required], owners: [...v.owners, owner] });
      if (kind === 2 || kind === 4) next.push(v);
    }
    variants = next;
  });
  return variants;
}

function safeDecode(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

/** Matches path parts from `at` against segments from `s`; fills `taken` with the parts each segment consumed. */
function matchFrom(
  segments: Segment[],
  s: number,
  parts: string[],
  at: number,
  params: Params,
  taken: number[],
): boolean {
  if (s === segments.length) return at === parts.length;
  const [kind, value, caseSensitive] = segments[s] as Segment;
  if (kind === 3) {
    params['*'] = parts.slice(at).join('/').replace(/%2F/g, '/');
    taken[s] = parts.length;
    return true;
  }
  const part = parts[at];
  if (kind === 0 || kind === 4) {
    const same = part !== undefined && (caseSensitive ? part === value : part.toLowerCase() === value.toLowerCase());
    if (same) {
      taken[s] = at + 1;
      if (matchFrom(segments, s + 1, parts, at + 1, params, taken)) return true;
    }
    if (kind === 0) return false;
    taken[s] = at;
    return matchFrom(segments, s + 1, parts, at, params, taken);
  }
  if (part !== undefined) {
    params[value] = part.replace(/%2F/g, '/');
    taken[s] = at + 1;
    if (matchFrom(segments, s + 1, parts, at + 1, params, taken)) return true;
    delete params[value];
  }
  if (kind === 1) return false;
  taken[s] = at;
  return matchFrom(segments, s + 1, parts, at, params, taken);
}

function stripBasename(pathname: string, basename: string | undefined): string | undefined {
  if (!basename || basename === '/') return pathname;
  const base = basename.endsWith('/') ? basename.slice(0, -1) : basename;
  if (!pathname.toLowerCase().startsWith(base.toLowerCase())) return undefined;
  const rest = pathname.slice(base.length);
  if (rest && rest[0] !== '/') return undefined;
  return rest || '/';
}

/** The matched routes of a pathname, root first, or undefined. */
export function matchRoutes(
  table: RouteTable | RouteObject[],
  location: string | { pathname: string },
  basename?: string,
): RouteMatch[] | undefined {
  const t = Array.isArray(table) ? tableOf(table) : table;
  const full = typeof location === 'string' ? (parsePath(location).pathname ?? '/') : location.pathname;
  const pathname = stripBasename(full, basename);
  if (pathname === undefined) return undefined;
  const parts = partsOf(pathname);
  const trailing = pathname.length > 1 && pathname.endsWith('/') ? '/' : '';
  for (const branch of t.branches) {
    const params: Params = {};
    const taken: number[] = [];
    if (!matchFrom(branch.segments, 0, parts, 0, params, taken)) continue;
    const last = branch.routes.length - 1;
    return branch.routes.map((route, i) => {
      const end = branch.ends[i] as number;
      const consumed = end === 0 ? 0 : (taken[end - 1] as number);
      const base = `/${parts.slice(0, consumed).join('/')}`;
      const splat = end > 0 && branch.segments[end - 1]?.[0] === 3;
      if (splat)
        return {
          route,
          params,
          pathname: `/${parts.join('/')}${trailing}`,
          pathnameBase: `/${parts.slice(0, taken[end - 2] ?? 0).join('/')}`,
        };
      // The leaf's pathname keeps the request's trailing slash, and an index route's ends with one,
      // as React Router writes them; the base never does.
      const slash = i === last && base !== '/' ? (route.index ? '/' : trailing) : '';
      return { route, params, pathname: base + slash, pathnameBase: base };
    });
  }
  return undefined;
}

/** Path parts, decoded once; an encoded slash stays one, as React Router reads it. */
function partsOf(pathname: string): string[] {
  return pathname
    .split('/')
    .filter(Boolean)
    .map((part) => safeDecode(part).replace(/\//g, '%2F'));
}

const tables = new WeakMap<RouteObject[], RouteTable>();
function tableOf(routes: RouteObject[]): RouteTable {
  const known = tables.get(routes);
  if (known) return known;
  const table = createRouteTable(routes);
  tables.set(routes, table);
  return table;
}

/** Whether a pattern matches a pathname, with the params it reads. */
export function matchPath(pattern: string, pathname: string): { params: Params; pathname: string } | null {
  const params: Params = {};
  return matchFrom(parseSegments(pattern), 0, partsOf(pathname), 0, params, []) ? { params, pathname } : null;
}

/** A pattern filled with params: `/w/:id` and `{ id: 'a b' }` give `/w/a%20b`; a splat goes as given. */
export function generatePath(pattern: string, params: Params = {}): string {
  const out: string[] = [];
  for (const [kind, value] of parseSegments(pattern)) {
    if (kind === 0 || kind === 4) out.push(value);
    else if (kind === 3) params['*'] !== undefined && out.push(params['*']);
    else if (params[value] !== undefined) out.push(encodeURIComponent(params[value] as string));
    else if (kind === 1) throw new Error(`Missing ":${value}" param`);
  }
  return `${pattern.startsWith('/') ? '/' : ''}${out.join('/')}`;
}

// ---------------------------------------------------------------------------
// Paths
// ---------------------------------------------------------------------------

export interface Path {
  pathname?: string;
  search?: string;
  hash?: string;
}

export interface Location {
  pathname: string;
  search: string;
  hash: string;
  state: unknown;
  key: string;
}

export function parsePath(path: string): Path {
  const out: Path = {};
  let rest = path;
  const h = rest.indexOf('#');
  if (h >= 0) {
    out.hash = rest.slice(h);
    rest = rest.slice(0, h);
  }
  const q = rest.indexOf('?');
  if (q >= 0) {
    out.search = rest.slice(q);
    rest = rest.slice(0, q);
  }
  if (rest) out.pathname = rest;
  return out;
}

export function createPath({ pathname = '/', search = '', hash = '' }: Path): string {
  return (
    pathname +
    (search && search !== '?' ? (search[0] === '?' ? search : `?${search}`) : '') +
    (hash && hash !== '#' ? (hash[0] === '#' ? hash : `#${hash}`) : '')
  );
}

/** `to` resolved against a route's pathname, as a link inside that route reads it. */
export function resolveTo(to: string | Path, from: string): Path {
  const path = typeof to === 'string' ? parsePath(to) : { ...to };
  if (path.pathname === undefined) return { ...path, pathname: from };
  if (path.pathname.startsWith('/')) return path;
  const parts = from.split('/').filter(Boolean);
  for (const part of path.pathname.split('/')) {
    if (part === '..') parts.pop();
    else if (part && part !== '.') parts.push(part);
  }
  return { ...path, pathname: `/${parts.join('/')}` };
}

function joinBasename(basename: string | undefined, pathname: string): string {
  if (!basename || basename === '/') return pathname;
  const base = basename.endsWith('/') ? basename.slice(0, -1) : basename;
  return pathname === '/' ? base : base + pathname;
}

// ---------------------------------------------------------------------------
// Responses
// ---------------------------------------------------------------------------

export class ErrorResponse {
  constructor(
    public status: number,
    public statusText = '',
    public data: unknown = undefined,
    public internal = false,
  ) {}
}

/** By shape, as React Router reads it: a response error the hydration payload carries is plain JSON. */
export function isRouteErrorResponse(value: unknown): value is ErrorResponse {
  const e = value as ErrorResponse | null;
  return (
    e != null &&
    typeof e.status === 'number' &&
    typeof e.statusText === 'string' &&
    typeof e.internal === 'boolean' &&
    'data' in e
  );
}

export class DataWithResponseInit<T> {
  type = 'DataWithResponseInit' as const;
  constructor(
    public data: T,
    public init?: ResponseInit,
  ) {}
}

export function data<T>(value: T, init?: number | ResponseInit): DataWithResponseInit<T> {
  return new DataWithResponseInit(value, typeof init === 'number' ? { status: init } : init);
}

const RELOAD_DOCUMENT = 'X-Putnami-Reload-Document';

export function redirect(url: string, init: number | ResponseInit = 302): Response {
  const responseInit = typeof init === 'number' ? { status: init } : { status: 302, ...init };
  const headers = new Headers(responseInit.headers);
  headers.set('Location', url);
  return new Response(null, { ...responseInit, headers });
}

export function redirectDocument(url: string, init: number | ResponseInit = 302): Response {
  const response = redirect(url, init);
  response.headers.set(RELOAD_DOCUMENT, 'true');
  return response;
}

function isRedirect(value: unknown): value is Response {
  return value instanceof Response && value.status >= 300 && value.status < 400 && value.headers.has('Location');
}

type Outcome =
  | { kind: 'data'; value: unknown; status?: number; headers?: Headers }
  | { kind: 'error'; value: unknown; status?: number }
  | { kind: 'redirect'; response: Response };

/** What a loader or an action answered, or threw, read as data, an error or a redirect. */
async function outcomeOf(result: PromiseSettledResult<unknown>): Promise<Outcome> {
  if (result.status === 'rejected') {
    const thrown = result.reason;
    if (isRedirect(thrown)) return { kind: 'redirect', response: thrown };
    if (thrown instanceof DataWithResponseInit) {
      const status = thrown.init?.status ?? 500;
      return { kind: 'error', value: new ErrorResponse(status, thrown.init?.statusText, thrown.data), status };
    }
    return { kind: 'error', value: thrown, status: isRouteErrorResponse(thrown) ? thrown.status : 500 };
  }
  try {
    const value = result.value;
    if (isRedirect(value)) return { kind: 'redirect', response: value };
    if (value instanceof DataWithResponseInit) {
      return { kind: 'data', value: value.data, status: value.init?.status, headers: new Headers(value.init?.headers) };
    }
    if (value instanceof Response) {
      const type = value.headers.get('Content-Type') ?? '';
      const body = type.includes('json') ? await value.json() : await value.text();
      return value.ok
        ? { kind: 'data', value: body, status: value.status }
        : { kind: 'error', value: new ErrorResponse(value.status, value.statusText, body), status: value.status };
    }
    return { kind: 'data', value };
  } catch (thrown) {
    return outcomeOf({ status: 'rejected', reason: thrown });
  }
}

async function settle(work: () => unknown): Promise<Outcome> {
  try {
    return await outcomeOf({ status: 'fulfilled', value: await work() });
  } catch (thrown) {
    return outcomeOf({ status: 'rejected', reason: thrown });
  }
}

/**
 * Loads the data of the routes a navigation or a revalidation runs, in one call: the seam where the
 * framework plugs one data request per navigation. `load` runs one route's own loader; the answer
 * holds one settled result per match, in order.
 */
export type LoadMatches = (args: {
  request: Request;
  matches: RouteMatch[];
  load: (match: RouteMatch) => Promise<unknown>;
}) => Promise<PromiseSettledResult<unknown>[]>;

/** The default: each route's loader on its own, in parallel. */
const loadEach: LoadMatches = ({ matches, load }) => Promise.allSettled(matches.map(load));

const lazyLoads = new WeakMap<RouteObject, Promise<void>>();

/**
 * Loads the lazy modules of the matched routes, once each, however many requests wait on them.
 * A module that fails to load answers the first failed match and its error, for its boundary.
 */
async function resolveLazy(matches: RouteMatch[]): Promise<{ index: number; error: unknown } | undefined> {
  const pending = matches.filter((m) => m.route.lazy);
  if (!pending.length) return undefined;
  const settled = await Promise.allSettled(
    pending.map(({ route }) => {
      let load = lazyLoads.get(route);
      if (!load) {
        const lazy = route.lazy as () => Promise<Partial<RouteObject>>;
        load = lazy().then((loaded) => {
          Object.assign(route, loaded, { lazy: undefined });
        });
        load.catch(() => lazyLoads.delete(route));
        lazyLoads.set(route, load);
      }
      return load;
    }),
  );
  const failed = settled.findIndex((result) => result.status === 'rejected');
  if (failed < 0) return undefined;
  return {
    index: matches.indexOf(pending[failed] as RouteMatch),
    error: (settled[failed] as PromiseRejectedResult).reason,
  };
}

/** Whether a step from `a` to `b` changes only the fragment, as React Router decides it. */
function isHashChangeOnly(a: Location, b: Location): boolean {
  if (a.pathname !== b.pathname || a.search !== b.search) return false;
  if (a.hash === '') return b.hash !== '';
  return a.hash === b.hash || b.hash !== '';
}

/** The matches of a URL no route matches: the root, which renders the 404. */
function notFound(table: RouteTable): { matches: RouteMatch[]; errors: Record<string, unknown> | null } {
  const root = table.routes[0] as (RouteObject & { id: string }) | undefined;
  if (!root) return { matches: [], errors: null };
  return {
    matches: [{ route: root, params: {}, pathname: '', pathnameBase: '' }],
    errors: { [root.id]: new ErrorResponse(404, 'Not Found', null, true) },
  };
}

/** The index of the route that renders an error thrown at match `index`: the nearest with an error element. */
function boundaryOf(matches: RouteMatch[], index: number): number {
  for (let i = index; i >= 0; i--) {
    const route = (matches[i] as RouteMatch).route;
    if (route.errorElement || route.ErrorBoundary) return i;
  }
  return 0;
}

export interface StaticContext {
  basename: string | undefined;
  location: Location;
  matches: RouteMatch[];
  loaderData: Record<string, unknown>;
  actionData: Record<string, unknown> | null;
  errors: Record<string, unknown> | null;
  statusCode: number;
  loaderHeaders: Record<string, Headers>;
  actionHeaders: Record<string, Headers>;
}

/** The server's match-and-load of a route tree: built once per tree and basename. */
export function createStaticHandler(routes: RouteObject[], opts: { basename?: string } = {}) {
  const table = createRouteTable(routes);
  const basename = opts.basename;
  return {
    table,
    async query(
      request: Request,
      { requestContext }: { requestContext?: unknown } = {},
    ): Promise<StaticContext | Response> {
      const url = new URL(request.url);
      const location: Location = {
        pathname: url.pathname,
        search: url.search,
        hash: url.hash,
        state: null,
        key: 'default',
      };
      const context: StaticContext = {
        basename,
        location,
        matches: [],
        loaderData: {},
        actionData: null,
        errors: null,
        statusCode: 200,
        loaderHeaders: {},
        actionHeaders: {},
      };
      const matches = matchRoutes(table, url.pathname, basename);
      if (!matches) {
        const missing = notFound(table);
        context.matches = missing.matches;
        context.errors = missing.errors;
        context.statusCode = 404;
        return context;
      }
      context.matches = matches;
      let last = matches.length - 1;
      const lazyFailure = await resolveLazy(matches);
      if (lazyFailure) {
        // The route's module did not load: its nearest loaded boundary renders the error.
        const at = boundaryOf(matches, lazyFailure.index);
        context.errors = { [(matches[at] as RouteMatch).route.id]: lazyFailure.error };
        context.statusCode = 500;
        last = at - 1;
      }
      const method = request.method.toUpperCase();
      if (!lazyFailure && method !== 'GET' && method !== 'HEAD') {
        const target = matches[last] as RouteMatch;
        const outcome = target.route.action
          ? await settle(() => target.route.action?.({ request, params: target.params, context: requestContext }))
          : ({
              kind: 'error',
              value: new ErrorResponse(405, 'Method Not Allowed', null, true),
              status: 405,
            } as Outcome);
        if (outcome.kind === 'redirect') return outcome.response;
        if (outcome.kind === 'error') {
          const at = boundaryOf(matches, last);
          context.errors = { [(matches[at] as RouteMatch).route.id]: outcome.value };
          context.statusCode = outcome.status ?? 500;
          last = at - 1;
        } else {
          context.actionData = { [target.route.id]: outcome.value };
          if (outcome.status) context.statusCode = outcome.status;
          if (outcome.headers) context.actionHeaders[target.route.id] = outcome.headers;
        }
      }
      // A page without loaders resolves without a promise per route.
      let loading: Promise<Outcome>[] | undefined;
      for (let i = 0; i <= last; i++) {
        const m = matches[i] as RouteMatch;
        if (!m.route.loader) continue;
        loading ??= [];
        loading[i] = settle(() => m.route.loader?.({ request, params: m.params, context: requestContext }));
      }
      if (!loading) return context;
      const outcomes = await Promise.all(loading);
      for (let i = 0; i < outcomes.length; i++) {
        const outcome = outcomes[i];
        if (!outcome) continue;
        const id = (matches[i] as RouteMatch).route.id;
        if (outcome.kind === 'redirect') return outcome.response;
        if (outcome.kind === 'data') {
          context.loaderData[id] = outcome.value;
          if (outcome.headers) context.loaderHeaders[id] = outcome.headers;
          if (outcome.status && context.statusCode === 200) context.statusCode = outcome.status;
          continue;
        }
        const at = boundaryOf(matches, i);
        context.errors ??= {};
        const boundaryId = (matches[at] as RouteMatch).route.id;
        if (!(boundaryId in context.errors)) context.errors[boundaryId] = outcome.value;
        if (context.statusCode < 400) context.statusCode = outcome.status ?? 500;
      }
      // Routes below an error boundary keep the data they loaded, as React Router sends it: the browser
      // finds the route that threw as the first one from the boundary down with a loader and no data.
      return context;
    },
  };
}

/** The router a server render reads: the static context, with no history and no navigation. */
export function createStaticRouter(context: StaticContext): Router {
  const state: RouterState = {
    historyAction: 'POP',
    location: context.location,
    matches: context.matches,
    loaderData: context.loaderData,
    actionData: context.actionData,
    errors: context.errors,
    navigation: { state: 'idle' },
    revalidation: 'idle',
    fetchers: new Map(),
    initialized: true,
    restoreScrollPosition: null,
    preventScrollReset: false,
  };
  const unavailable = () => {
    throw new Error('A server render cannot navigate.');
  };
  return {
    state,
    routes: [],
    basename: context.basename,
    initialize: () => unavailable(),
    dispose: () => {},
    subscribe: () => () => false,
    navigate: unavailable,
    fetch: unavailable,
    revalidate: unavailable,
    getFetcher: () => ({ state: 'idle' }),
    retainFetcher: () => {},
    deleteFetcher: () => {},
    createHref: (to: Path | string) =>
      joinBasename(context.basename, createPath(typeof to === 'string' ? parsePath(to) : to)),
    enableScrollRestoration: () => () => ({}),
    saveScroll: () => {},
  } as unknown as Router;
}

// ---------------------------------------------------------------------------
// Hydration payload
// ---------------------------------------------------------------------------

export interface HydrationData {
  loaderData?: Record<string, unknown>;
  actionData?: Record<string, unknown> | null;
  errors?: Record<string, unknown> | null;
}

/**
 * Errors as `page.renderer.ts`'s `sanitizeErrors` writes them today: a response error as its own
 * fields, an error as its message and status.
 */
export function serializeErrors(errors: Record<string, unknown> | null): Record<string, unknown> | null {
  if (!errors) return null;
  const out: Record<string, unknown> = {};
  for (const [id, error] of Object.entries(errors)) {
    out[id] =
      error instanceof Error ? { message: error.message, status: (error as { status?: number }).status } : error;
  }
  return out;
}

function deserializeErrors(errors: Record<string, unknown> | null | undefined): Record<string, unknown> | null {
  if (!errors) return null;
  const out: Record<string, unknown> = {};
  for (const [id, raw] of Object.entries(errors)) {
    // A response error stays plain JSON (`isRouteErrorResponse` reads its shape); an error comes back as one.
    const e = raw as { message?: unknown; status?: number } | null;
    if (!isRouteErrorResponse(raw) && e && typeof e.message === 'string') {
      // The stack is the server's, which the payload does not carry: none rather than the client's.
      out[id] = Object.assign(new Error(e.message), { stack: '' }, e.status === undefined ? {} : { status: e.status });
    } else out[id] = raw;
  }
  return out;
}

// ---------------------------------------------------------------------------
// Browser router
// ---------------------------------------------------------------------------

export interface Navigation {
  state: 'idle' | 'loading' | 'submitting';
  location?: Location;
  formMethod?: string;
  formAction?: string;
  formData?: FormData;
}

export interface Fetcher {
  state: 'idle' | 'loading' | 'submitting';
  data?: unknown;
  formMethod?: string;
  formAction?: string;
  formData?: FormData;
}

export interface RouterState {
  historyAction: 'POP' | 'PUSH' | 'REPLACE';
  location: Location;
  matches: RouteMatch[];
  loaderData: Record<string, unknown>;
  actionData: Record<string, unknown> | null;
  errors: Record<string, unknown> | null;
  navigation: Navigation;
  revalidation: 'idle' | 'loading';
  fetchers: Map<string, Fetcher>;
  initialized: boolean;
  /** A saved position to restore, false to leave the scroll, null to scroll to the top or the hash. */
  restoreScrollPosition: number | false | null;
  preventScrollReset: boolean;
}

export interface NavigateOptions {
  replace?: boolean;
  state?: unknown;
  preventScrollReset?: boolean;
  formMethod?: string;
  formData?: FormData;
  /**
   * Whether the loaders of routes that stay run again, after a submission or a navigation; new routes
   * always load, and a route's `shouldRevalidate` still decides.
   */
  defaultShouldRevalidate?: boolean;
}

const IDLE: Navigation = { state: 'idle' };
const IDLE_FETCHER: Fetcher = { state: 'idle' };

let keySeed = 0;
const createKey = () => (Date.now().toString(36) + (keySeed++).toString(36)).slice(-8);

export type Router = ReturnType<typeof createBrowserRouter>;

/** The browser router: one per page, reading the server's hydration payload. */
export function createBrowserRouter(
  routes: RouteObject[],
  opts: { basename?: string; hydrationData?: HydrationData; window?: Window; loadMatches?: LoadMatches } = {},
) {
  const w = opts.window ?? window;
  const { basename } = opts;
  const table = createRouteTable(routes);
  const listeners = new Set<(state: RouterState) => void>();
  const fetcherKeys = new Map<string, string>();
  const fetcherControllers = new Map<string, AbortController>();
  /** Fetchers whose component unmounted while they ran: removed once they settle. */
  const deleting = new Set<string>();
  /**
   * The route whose loader threw each error the state holds, by its boundary: a fragment step that reloads
   * some routes keeps the errors of the others. A hydrated error's origin is the first route from its
   * boundary down that has a loader and no data.
   */
  let errorOrigins: Record<string, string> = {};
  /** How many keys mount each fetcher: one unmount of a key mounted twice keeps it. */
  const fetcherMounts = new Map<string, number>();
  /**
   * Fetcher actions completed that reload the page (`mutations`), the count the page's data reflects
   * (`freshAt`), and the count the last fetcher reload that landed read behind (`landedAt`): a
   * navigation that starts or commits behind a mutation loads every loader, and an older reload never
   * overwrites a newer one.
   */
  let mutations = 0;
  let freshAt = 0;
  let landedAt = 0;
  /** Whether the navigation in flight is a revalidation: a step that interrupts it revalidates too. */
  let pendingRevalidation = false;
  const scrollPositions: Record<string, number> = {};
  let getScrollKey = (location: Location) => location.key;
  let pending: AbortController | undefined;
  let navigationId = 0;

  /** The current entry; one the browser made (a page load, an in-page `#` link) gets a key of its own. */
  const readLocation = (): Location => {
    let h = w.history.state as { usr?: unknown; key?: string } | null;
    if (!h?.key) {
      h = { usr: h?.usr ?? null, key: createKey() };
      w.history.replaceState(h, '');
    }
    return {
      pathname: w.location.pathname,
      search: w.location.search,
      hash: w.location.hash,
      state: h.usr ?? null,
      key: h.key as string,
    };
  };

  const initialLocation = readLocation();
  const hydration = opts.hydrationData;
  const initialErrors = deserializeErrors(hydration?.errors);
  const missing = notFound(table);
  const matched = matchRoutes(table, initialLocation.pathname, basename);
  const initialMatches = matched ?? missing.matches;
  // Routes from the first error boundary down render no data: only the routes above it need theirs.
  const firstError = initialErrors ? initialMatches.findIndex((m) => m.route.id in initialErrors) : -1;
  const hydrated =
    Boolean(hydration) &&
    initialMatches.every(
      (m, i) =>
        !m.route.loader ||
        (firstError >= 0 && i >= firstError) ||
        (hydration?.loaderData && m.route.id in hydration.loaderData),
    );

  let state: RouterState = {
    historyAction: 'POP',
    location: initialLocation,
    matches: initialMatches,
    loaderData: hydration?.loaderData ?? {},
    actionData: hydration?.actionData ?? null,
    errors: initialErrors ?? (matched ? null : missing.errors),
    navigation: IDLE,
    revalidation: 'idle',
    fetchers: new Map(),
    initialized: hydrated,
    restoreScrollPosition: null,
    preventScrollReset: false,
  };

  if (initialErrors) {
    initialMatches.forEach((m, i) => {
      if (!(m.route.id in initialErrors)) return;
      const origin = initialMatches
        .slice(i)
        .find((n) => n.route.loader && !(n.route.id in (hydration?.loaderData ?? {})));
      if (origin) errorOrigins[m.route.id] = origin.route.id;
    });
  }

  const update = (next: Partial<RouterState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener(state);
  };

  const setFetcher = (key: string, fetcher: Fetcher) => {
    const fetchers = new Map(state.fetchers);
    fetchers.set(key, fetcher);
    update({ fetchers });
  };

  const urlOf = (location: Path) =>
    new URL(createPath({ ...location, pathname: joinBasename(basename, location.pathname ?? '/') }), w.location.origin);

  const requestOf = (url: URL, signal: AbortSignal, method = 'GET', body?: FormData) =>
    new Request(url, { method, signal, ...(body ? { body } : {}) });

  /** Follows a redirect a loader or an action answered. */
  const followRedirect = (response: Response) => {
    const target = response.headers.get('Location') as string;
    const url = new URL(target, w.location.origin);
    if (response.headers.has(RELOAD_DOCUMENT) || url.origin !== w.location.origin) {
      w.location.assign(target);
      return;
    }
    const pathname = stripBasename(url.pathname, basename) ?? url.pathname;
    void navigate({ pathname, search: url.search, hash: url.hash }, { replace: true });
  };

  /** Which matched loaders run for a navigation from the current state. */
  const loadersToRun = (
    matches: RouteMatch[],
    nextUrl: URL,
    submission: { formMethod?: string; formAction?: string; formData?: FormData; actionResult?: unknown } | undefined,
    defaultShouldRevalidate: boolean,
    force: boolean,
  ) => {
    const currentUrl = urlOf(state.location);
    // A step to the same path and query that is not fragment-only (`/a#top` to `/a`) reloads, as in React Router.
    const searchChanged =
      currentUrl.search !== nextUrl.search ||
      currentUrl.pathname + currentUrl.search === nextUrl.pathname + nextUrl.search;
    return matches.filter((m, i) => {
      if (!m.route.loader) return false;
      const current = state.matches[i];
      const isNew = !current || current.route.id !== m.route.id || !(m.route.id in state.loaderData);
      if (isNew) return true;
      const changed =
        current.pathname !== m.pathname || (current.route.path?.endsWith('*') && current.params['*'] !== m.params['*']);
      // The call site's `defaultShouldRevalidate` wins, as in React Router; a route's `shouldRevalidate` decides last.
      const fallback = (force || Boolean(changed) || searchChanged || Boolean(submission)) && defaultShouldRevalidate;
      return m.route.shouldRevalidate
        ? m.route.shouldRevalidate({
            currentUrl,
            currentParams: current.params,
            nextUrl,
            nextParams: m.params,
            ...submission,
            defaultShouldRevalidate: fallback,
          })
        : fallback;
    });
  };

  /** Runs loaders and returns the next data, or a redirect. */
  const runLoaders = async (matches: RouteMatch[], toRun: RouteMatch[], url: URL, signal: AbortSignal) => {
    let errors: Record<string, unknown> | null = null;
    const request = requestOf(url, signal);
    const settled = toRun.length
      ? await (opts.loadMatches ?? loadEach)({
          request,
          matches: toRun,
          load: async (m) => m.route.loader?.({ request, params: m.params }),
        })
      : [];
    const outcomes = await Promise.all(settled.map(outcomeOf));
    /** The route whose loader threw each error, by the boundary that renders it. */
    const origins: Record<string, string> = {};
    // The data kept is read once the loaders answered, so a revalidation that landed meanwhile stays.
    const loaderData: Record<string, unknown> = {};
    for (const m of matches) if (m.route.id in state.loaderData) loaderData[m.route.id] = state.loaderData[m.route.id];
    for (let i = 0; i < outcomes.length; i++) {
      const outcome = outcomes[i] as Outcome;
      const m = toRun[i] as RouteMatch;
      if (outcome.kind === 'redirect') return { redirect: outcome.response };
      if (outcome.kind === 'data') loaderData[m.route.id] = outcome.value;
      else {
        const at = boundaryOf(matches, matches.indexOf(m));
        const boundary = (matches[at] as RouteMatch).route.id;
        errors ??= {};
        if (!(boundary in errors)) {
          errors[boundary] = outcome.value;
          origins[boundary] = m.route.id;
        }
      }
    }
    return { loaderData, errors, origins };
  };

  /** Reloads the loaded fetchers after a submission, as the page's own data. */
  const revalidateFetchers = (exceptKey?: string) => {
    for (const [key, href] of fetcherKeys) {
      if (key !== exceptKey && state.fetchers.get(key)?.state === 'idle') void fetch(key, href);
    }
  };

  async function navigate(to: string | Path | number, options: NavigateOptions = {}): Promise<void> {
    if (typeof to === 'number') {
      w.history.go(to);
      return;
    }
    const path = typeof to === 'string' ? parsePath(to) : to;
    const location: Location = {
      pathname: path.pathname ?? state.location.pathname,
      search: path.search ?? '',
      hash: path.hash ?? '',
      state: options.state ?? null,
      key: createKey(),
    };
    const submitting = options.formMethod && options.formMethod.toLowerCase() !== 'get';
    // A navigation to the current URL replaces its entry and, without a fragment, runs every loader again.
    const same = !submitting && createPath(location) === createPath(state.location);
    await startNavigation((options.replace ?? same) ? 'REPLACE' : 'PUSH', location, {
      ...options,
      force: same && !location.hash,
    });
  }

  async function startNavigation(
    historyAction: RouterState['historyAction'],
    location: Location,
    options: NavigateOptions & { force?: boolean; revalidating?: boolean } = {},
  ): Promise<void> {
    const inheritsRevalidation = Boolean(pending) && pendingRevalidation;
    pending?.abort();
    const controller = new AbortController();
    pending = controller;
    pendingRevalidation = Boolean(options.revalidating) || inheritsRevalidation;
    const id = ++navigationId;
    const seenMutations = mutations;
    const force = Boolean(options.force) || inheritsRevalidation || seenMutations > freshAt;
    const submitting =
      options.formMethod && options.formMethod.toLowerCase() !== 'get' ? options.formMethod.toUpperCase() : undefined;
    const url = urlOf(location);
    const commitHistory = () => {
      // The entry left keeps its position, whichever way the step goes.
      if (!options.revalidating) saveScroll();
      if (historyAction === 'POP') return;
      const entry = { usr: location.state, key: location.key };
      const href = url.pathname + url.search + url.hash;
      historyAction === 'PUSH' ? w.history.pushState(entry, '', href) : w.history.replaceState(entry, '', href);
    };
    const restoreScrollPosition = options.revalidating
      ? false
      : historyAction === 'POP'
        ? (scrollPositions[getScrollKey(location)] ?? null)
        : null;

    // A back or forward step that changes, adds or drops only the fragment keeps the loaded data: no loader
    // runs unless a route's `shouldRevalidate` returns true (spec `fragment-history-steps`), a rule stricter
    // than React Router's `isHashChangeOnly`, which reloads a step that drops the fragment.
    // A fetcher's action does not force a fragment step: its own revalidation lands on the matches it keeps.
    const fragmentCandidate =
      historyAction === 'POP' &&
      !options.force &&
      !inheritsRevalidation &&
      state.location.pathname === location.pathname &&
      state.location.search === location.search &&
      state.location.hash !== location.hash;
    // The routes a fragment step reloads: only those whose `shouldRevalidate` asks for it. A route that
    // failed keeps its error: the step runs no loader that no route asked for.
    const fragmentReload = fragmentCandidate
      ? state.matches.filter(
          (m) =>
            m.route.loader &&
            m.route.shouldRevalidate?.({
              currentUrl: urlOf(state.location),
              currentParams: m.params,
              nextUrl: url,
              nextParams: m.params,
              defaultShouldRevalidate: false,
            }),
        )
      : [];
    // A step that reloads some routes behind a mutation the page has not seen reloads them all, as React
    // Router's `isRevalidationRequired` does: a partial reload would drop the fetcher's pending revalidation.
    const fragmentStep = fragmentCandidate && !(fragmentReload.length > 0 && seenMutations > freshAt);
    // A link that adds or changes only the fragment keeps the data and the scroll of its entry, without
    // asking `shouldRevalidate`, as React Router does; so does a fragment step no route asks to reload, which
    // keeps the matches, so a fetcher's reload in flight still lands.
    const keepsData = fragmentStep ? fragmentReload.length === 0 : isHashChangeOnly(state.location, location);
    if (!submitting && (fragmentStep || !force) && keepsData) {
      commitHistory();
      pending = undefined;
      pendingRevalidation = false;
      update({
        historyAction,
        location,
        navigation: IDLE,
        restoreScrollPosition: historyAction === 'POP' ? (restoreScrollPosition ?? false) : null,
        preventScrollReset: Boolean(options.preventScrollReset),
      });
      return;
    }

    const matches = matchRoutes(table, location.pathname, basename);
    if (!matches) {
      commitHistory();
      // A 404 shows no data: nothing on it predates a mutation.
      pending = undefined;
      pendingRevalidation = false;
      freshAt = Math.max(freshAt, seenMutations);
      update({
        historyAction,
        location,
        ...notFound(table),
        loaderData: {},
        actionData: null,
        navigation: IDLE,
        revalidation: 'idle',
        restoreScrollPosition,
        preventScrollReset: false,
      });
      return;
    }

    const lazyFailure = await resolveLazy(matches);
    if (id !== navigationId) return;
    // A route module that did not load: its nearest loaded boundary renders the error, and the routes above it load.
    const lazyBoundary = lazyFailure ? boundaryOf(matches, lazyFailure.index) : matches.length;
    const lazyError = lazyFailure ? { [(matches[lazyBoundary] as RouteMatch).route.id]: lazyFailure.error } : null;

    let actionData: Record<string, unknown> | null = null;
    let actionError: Record<string, unknown> | null = null;
    let submission:
      | { formMethod?: string; formAction?: string; formData?: FormData; actionResult?: unknown }
      | undefined;
    if (submitting && !lazyError) {
      const target = matches[matches.length - 1] as RouteMatch;
      update({
        navigation: {
          state: 'submitting',
          location,
          formMethod: submitting,
          formAction: location.pathname,
          formData: options.formData,
        },
      });
      const outcome = target.route.action
        ? await settle(() =>
            target.route.action?.({
              request: requestOf(url, controller.signal, submitting, options.formData),
              params: target.params,
            }),
          )
        : ({ kind: 'error', value: new ErrorResponse(405, 'Method Not Allowed', null, true) } as Outcome);
      if (id !== navigationId) return;
      if (outcome.kind === 'redirect') {
        update({ navigation: IDLE });
        revalidateFetchers();
        followRedirect(outcome.response);
        return;
      }
      if (outcome.kind === 'error')
        actionError = { [(matches[boundaryOf(matches, matches.length - 1)] as RouteMatch).route.id]: outcome.value };
      else actionData = { [target.route.id]: outcome.value };
      submission = {
        formMethod: submitting,
        formAction: location.pathname,
        formData: options.formData,
        actionResult: outcome.kind === 'data' ? outcome.value : undefined,
      };
    }

    // A fragment step reloads the routes that asked for it, and asks each route once.
    const toRun = actionError
      ? []
      : fragmentStep
        ? matches.filter((m) => fragmentReload.some((r) => r.route.id === m.route.id))
        : loadersToRun(matches.slice(0, lazyBoundary), url, submission, options.defaultShouldRevalidate ?? true, force);
    // A revalidation keeps the navigation idle: `useRevalidator().state` tells it.
    if (toRun.length && !options.revalidating) update({ navigation: { state: 'loading', location, ...submission } });
    const result = await runLoaders(matches, toRun, url, controller.signal);
    if (id !== navigationId) return;
    if ('redirect' in result) {
      update({ navigation: IDLE });
      followRedirect(result.redirect as Response);
      return;
    }
    commitHistory();
    pending = undefined;
    pendingRevalidation = false;
    if (force) freshAt = Math.max(freshAt, seenMutations);
    let errors = lazyError ? { ...result.errors, ...lazyError } : (actionError ?? result.errors);
    if (fragmentStep) {
      // An error stays unless the route recorded as its origin for its boundary reloads; that route's
      // error answers anew. An error whose boundary has no recorded origin (an action's, a fetcher's on a
      // fresh boundary) stays on every fragment step; a fetcher's error written over a boundary that has
      // one takes that origin, and goes when that route reloads.
      const reloaded = new Set(toRun.map((m) => m.route.id));
      const kept = Object.entries(state.errors ?? {}).filter(([boundary]) => {
        const origin = errorOrigins[boundary];
        return origin === undefined || !reloaded.has(origin);
      });
      errors = kept.length || errors ? { ...Object.fromEntries(kept), ...errors } : null;
      errorOrigins = {
        ...Object.fromEntries(Object.entries(errorOrigins).filter(([b]) => kept.some(([k]) => k === b))),
        ...result.origins,
      };
    } else {
      errorOrigins = { ...result.origins };
      if (lazyFailure)
        errorOrigins[(matches[lazyBoundary] as RouteMatch).route.id] = (
          matches[lazyFailure.index] as RouteMatch
        ).route.id;
    }
    update({
      historyAction,
      location,
      matches,
      loaderData: result.loaderData,
      actionData,
      errors,
      navigation: IDLE,
      revalidation: 'idle',
      initialized: true,
      restoreScrollPosition,
      preventScrollReset: Boolean(options.preventScrollReset),
    });
    if (submission && (options.defaultShouldRevalidate ?? true)) revalidateFetchers();
    // A fetcher action finished while these loaders ran: what they read may predate it.
    if (mutations > seenMutations) void reloadPage();
  }

  /** A revalidation the router starts itself: `useRevalidator().state` stays idle, as in React Router. */
  function reloadPage(): Promise<void> {
    return startNavigation('REPLACE', state.location, { force: true, revalidating: true });
  }

  function revalidate(): Promise<void> {
    update({ revalidation: 'loading' });
    return startNavigation('REPLACE', state.location, { force: true, revalidating: true });
  }

  /** Records an error a fetcher met at the deepest boundary of the current page. */
  const fetcherError = (value: unknown) => {
    const at = boundaryOf(state.matches, state.matches.length - 1);
    update({ errors: { ...state.errors, [(state.matches[at] as RouteMatch).route.id]: value } });
  };

  /** Loads (GET) or submits to (otherwise) the route of `href` for a fetcher; a newer call on the key aborts it. */
  async function fetch(key: string, href: string, options: NavigateOptions = {}): Promise<void> {
    fetcherControllers.get(key)?.abort();
    const controller = new AbortController();
    fetcherControllers.set(key, controller);
    try {
      await runFetch(key, href, options, controller);
    } finally {
      if (fetcherControllers.get(key) === controller) {
        fetcherControllers.delete(key);
        if (deleting.delete(key)) removeFetcher(key);
      }
    }
  }

  const removeFetcher = (key: string) => {
    fetcherKeys.delete(key);
    const fetchers = new Map(state.fetchers);
    fetchers.delete(key);
    state = { ...state, fetchers };
  };

  async function runFetch(key: string, href: string, options: NavigateOptions, controller: AbortController) {
    const stale = () => controller.signal.aborted;
    deleting.delete(key);
    const path = parsePath(href);
    const url = urlOf(path);
    const matches = matchRoutes(table, path.pathname ?? state.location.pathname, basename);
    const previous = state.fetchers.get(key);
    const method = (options.formMethod ?? 'GET').toUpperCase();
    if (!matches) {
      setFetcher(key, { state: 'idle', data: undefined });
      return;
    }
    const lazyFailure = await resolveLazy(matches);
    if (stale()) return;
    if (lazyFailure) {
      setFetcher(key, { state: 'idle', data: previous?.data });
      return fetcherError(lazyFailure.error);
    }
    const target = matches[matches.length - 1] as RouteMatch;
    if (method === 'GET') {
      if (!deleting.has(key)) fetcherKeys.set(key, href);
      setFetcher(key, { state: 'loading', data: previous?.data });
      const outcome = await settle(() =>
        target.route.loader?.({ request: requestOf(url, controller.signal), params: target.params }),
      );
      if (stale()) return;
      if (outcome.kind === 'redirect') return followRedirect(outcome.response);
      setFetcher(key, { state: 'idle', data: outcome.kind === 'data' ? outcome.value : previous?.data });
      if (outcome.kind === 'error') fetcherError(outcome.value);
      return;
    }
    const submission = { formMethod: method, formAction: path.pathname, formData: options.formData };
    setFetcher(key, { state: 'submitting', data: previous?.data, ...submission });
    const outcome = await settle(() =>
      target.route.action?.({
        request: requestOf(url, controller.signal, method, options.formData),
        params: target.params,
      }),
    );
    if (stale()) return;
    if (outcome.kind === 'redirect') {
      setFetcher(key, { state: 'idle', data: previous?.data });
      return followRedirect(outcome.response);
    }
    const answer = outcome.kind === 'data' ? outcome.value : previous?.data;
    if (outcome.kind === 'error') fetcherError(outcome.value);
    // The page's data reads again behind the answer, unless the submission said it changed nothing the page shows.
    const matchesAt = state.matches;
    const current = urlOf(state.location);
    const toRun = loadersToRun(
      matchesAt,
      current,
      { ...submission, actionResult: answer },
      options.defaultShouldRevalidate ?? true,
      false,
    );
    // A navigation in flight commits data it read before this action: the mutation makes it reload when it
    // commits, even when the page the action came from has nothing to reload.
    if (!toRun.length && pending && (options.defaultShouldRevalidate ?? true)) ++mutations;
    if (toRun.length) {
      // Only a submission that reloads the page counts: one that skips its reload changes nothing the page shows.
      const startedAt = ++mutations;
      setFetcher(key, { state: 'loading', data: answer, ...submission });
      // The page's revalidation belongs to the page, not to this key: a newer call on the key does not abort it.
      const result = await runLoaders(matchesAt, toRun, current, new AbortController().signal);
      if (state.matches === matchesAt) {
        // The page it read is still the one shown (a fragment step keeps it): its data lands, unless a reload
        // that read behind a later mutation landed first.
        if (startedAt >= landedAt) {
          if ('redirect' in result) return followRedirect(result.redirect as Response);
          landedAt = startedAt;
          freshAt = Math.max(freshAt, startedAt);
          if (result.errors) errorOrigins = { ...result.origins };
          update({ loaderData: result.loaderData, errors: result.errors ?? state.errors });
          revalidateFetchers(key);
        }
      } else if (!pending && freshAt < startedAt) {
        // A navigation moved to other matches and committed with data that may predate the action: read it again.
        // A navigation still in flight reloads when it commits.
        void reloadPage();
      }
    }
    if (stale()) return;
    setFetcher(key, { state: 'idle', data: answer });
  }

  const saveScroll = () => {
    scrollPositions[getScrollKey(state.location)] = w.scrollY;
  };

  const onPop = () => void startNavigation('POP', readLocation());

  return {
    get state() {
      return state;
    },
    routes,
    basename,
    initialize() {
      w.addEventListener('popstate', onPop);
      if (!state.initialized) void startNavigation('REPLACE', state.location, { force: true });
      return this;
    },
    dispose() {
      w.removeEventListener('popstate', onPop);
      pending?.abort();
      for (const controller of fetcherControllers.values()) controller.abort();
      listeners.clear();
    },
    subscribe(listener: (state: RouterState) => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    navigate,
    fetch,
    revalidate,
    /** Counts a component that uses the fetcher's key; a key remounted under the same name keeps its state. */
    retainFetcher(key: string) {
      fetcherMounts.set(key, (fetcherMounts.get(key) ?? 0) + 1);
      deleting.delete(key);
    },
    getFetcher: (key: string) => state.fetchers.get(key) ?? IDLE_FETCHER,
    /** Forgets a fetcher whose component unmounted; one still running finishes its submission first. */
    deleteFetcher(key: string) {
      const mounts = (fetcherMounts.get(key) ?? 1) - 1;
      if (mounts > 0) {
        fetcherMounts.set(key, mounts);
        return;
      }
      fetcherMounts.delete(key);
      if (fetcherControllers.has(key)) deleting.add(key);
      else removeFetcher(key);
    },
    createHref: (to: Path | string) => joinBasename(basename, createPath(typeof to === 'string' ? parsePath(to) : to)),
    enableScrollRestoration(positions: Record<string, number>, getKey?: (location: Location) => string) {
      Object.assign(scrollPositions, positions);
      if (getKey) getScrollKey = getKey;
      return () => Object.assign(positions, scrollPositions);
    },
    saveScroll,
  };
}
