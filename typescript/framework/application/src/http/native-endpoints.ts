import type { HttpMethod } from './http-method.type';
import type { HandlerResult } from './router';
import { decodeParam } from './router';
import type { RouteHandler, RouteOptions } from './route.type';

/**
 * The key a route handler carries when it must stay on the fetch path.
 * `Symbol.for` keeps the mark readable across two copies of the framework.
 */
const SERVED_BY_FETCH = Symbol.for('putnami.http.servedByFetch');

/**
 * Keeps a route on the server's `fetch` path, matched by the framework's
 * router instead of Bun's routes table. The framework marks its own pages,
 * stream and WebSocket routes and gRPC/Connect calls with it. Any other route
 * of a method Bun serves by name may be matched by Bun; the request then runs
 * the same pipeline. Returns the handler.
 *
 * @example
 * ```ts
 * http().get('/legacy/[id]', servedByFetch((ctx) => ({ id: ctx.params['id'] })));
 * ```
 */
export function servedByFetch<H extends RouteHandler>(handler: H): H {
  (handler as H & { [SERVED_BY_FETCH]?: true })[SERVED_BY_FETCH] = true;
  return handler;
}

function isServedByFetch(handler: RouteHandler): boolean {
  return (handler as RouteHandler & { [SERVED_BY_FETCH]?: true })[SERVED_BY_FETCH] === true;
}

/**
 * The key a route handler carries the names of the path parameters its own
 * validation refuses whenever they hold a value Bun and the JS router read
 * apart ({@link paramsAgree}). `Symbol.for` keeps the mark readable across
 * two copies of the framework.
 */
const SEGMENT_SAFE_PARAMS = Symbol.for('putnami.http.segmentSafeParams');

type SegmentSafeHandler = RouteHandler & { [SEGMENT_SAFE_PARAMS]?: readonly string[] };

/**
 * Records on `handler` the path parameters its validation refuses when they
 * hold `.`, `..`, `#`, `\` or U+FFFD: a request Bun matches skips the check of
 * those parameters, and such a value answers the handler's own refusal. An
 * endpoint marks the parameters its schema types as a UUID, a number or a
 * boolean. Returns the handler.
 */
export function withSegmentSafeParams<H extends RouteHandler>(handler: H, names: readonly string[]): H {
  if (names.length > 0) (handler as SegmentSafeHandler)[SEGMENT_SAFE_PARAMS] = names;
  return handler;
}

function segmentSafeParams(handler: RouteHandler): readonly string[] {
  return (handler as SegmentSafeHandler)[SEGMENT_SAFE_PARAMS] ?? [];
}

/** The HTTP methods Bun's routes table serves by name; HEAD and OPTIONS stay on fetch. */
const NATIVE_METHODS: ReadonlySet<string> = new Set(['GET', 'POST', 'PUT', 'PATCH', 'DELETE']);

/** A registered route, as the HTTP plugin records it. */
export interface RegisteredRoute {
  readonly method: HttpMethod;
  readonly path: string;
  readonly handler: RouteHandler;
  readonly options?: RouteOptions;
}

/** A route Bun's native router matches in place of the JS router. */
export interface NativeEndpoint {
  readonly method: HttpMethod;
  /** The route pattern, as the JS router records it (`/users/[id]`). */
  readonly route: string;
  /** The same pattern in Bun's syntax (`/users/:id`). */
  readonly bunPath: string;
  readonly hasParams: boolean;
  /** The match the JS router would give, less its params and score. */
  readonly match: Omit<HandlerResult<RouteHandler>, 'params' | 'score'>;
  /** Slash count of the route: the JS router's score is `slashes * 10 * accept score`. */
  readonly slashes: number;
  /**
   * The names of the route's params, in order. Bun matches the raw request
   * target and decodes each param; the JS router reads the normalized URL.
   * Bun's params stand when both read them the same way ({@link paramsAgree}).
   */
  readonly paramNames: readonly string[];
  /**
   * The params {@link paramsAgree} checks: every param but those the route's
   * own validation refuses with a value Bun and the JS router read apart.
   */
  readonly checkedParams: readonly string[];
  /**
   * Whether another route may match a path Bun hands this one, so that the
   * JS router's match could differ: `true` for every such path, a test of
   * Bun's params for some, `undefined` for none. A wildcard route tests its
   * path itself ({@link rest}).
   */
  readonly shadowed: true | ((params: Record<string, string>) => boolean) | undefined;
  /**
   * For a wildcard route (`/files/*`): the params the JS router gives the
   * request at `pathname`, its URL path, the rest of the path as `*`; or
   * `undefined` when the JS router could match it otherwise.
   */
  readonly rest: ((pathname: string) => Record<string, string> | undefined) | undefined;
}

const CODE_HASH = 35;
const CODE_SLASH = 47;
const CODE_BACKSLASH = 92;
/** U+FFFD: what Bun makes of an escape that does not decode. */
const CODE_REPLACEMENT = 0xff_fd;

/**
 * Whether Bun's params are the ones the JS router gives the same request.
 * Both decode a param, but Bun matches the raw target and the JS router the
 * normalized URL: a `.` or `..` param is a dot segment of the URL, a
 * backslash a slash, a `#` the start of a fragment, and U+FFFD may be an
 * escape that does not decode, which the JS router keeps as written. A
 * request with such a param goes to the JS router. Bun sends every other
 * spelling of the path to fetch (bun-router.test.ts).
 */
export function paramsAgree(params: Record<string, string>, names: readonly string[]): boolean {
  for (let i = 0; i < names.length; i++) {
    const value = params[names[i] as string];
    if (value === undefined || value === '.' || value === '..') return false;
    for (let c = 0; c < value.length; c++) {
      const code = value.charCodeAt(c);
      if (code === CODE_BACKSLASH || code === CODE_HASH || code === CODE_REPLACEMENT) return false;
    }
  }
  return true;
}

/** A static segment both routers read the same way, or a whole-segment `[param]`. */
const STATIC_SEGMENT = /^[A-Za-z0-9._~!$&'+,;=@-]+$/;
const PARAM_SEGMENT = /^\[([A-Za-z_$][\w$]*)\]$/;

/** A final `*` segment: the rest of the path, one segment or more. */
const REST = Symbol('rest');

/** A segment of a pattern: a static string, `null` for a param, {@link REST} for a final `*`. */
type Segment = string | null | typeof REST;

/**
 * The segments of a pattern the native table maps, or `undefined` for any
 * other syntax (an optional, a suffixed or a catch-all param, a `*` that is not
 * a final segment, a trailing slash).
 */
function segmentsOf(route: string): Segment[] | undefined {
  if (route === '/') return [];
  if (route.length < 2 || route[0] !== '/') return undefined;
  const parts = route.slice(1).split('/');
  const segments: Segment[] = [];
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i] as string;
    if (STATIC_SEGMENT.test(part)) segments.push(part);
    else if (PARAM_SEGMENT.test(part)) segments.push(null);
    else if (part === '*' && i === parts.length - 1) segments.push(REST);
    else return undefined;
  }
  return segments;
}

/**
 * Whether a path can match both patterns. A `*` holds one segment or more;
 * as the JS router reads it, the root `/*` also matches `/`, and a `*` after a
 * param also matches the path that ends with the param.
 */
function overlaps(a: readonly Segment[], b: readonly Segment[]): boolean {
  if ((a.length === 0 && b[0] === REST) || (b.length === 0 && a[0] === REST)) return true;
  for (let i = 0; ; i++) {
    const l = a[i];
    const r = b[i];
    if (l === REST) return r !== undefined || a[i - 1] === null;
    if (r === REST) return l !== undefined || b[i - 1] === null;
    if (l === undefined || r === undefined) return l === r;
    if (l !== null && r !== null && l !== r) return false;
  }
}

/** The rank of a segment in Bun's router: a static segment, then a param, then a `*`. */
function bunRank(segment: Segment | undefined): number {
  if (segment === undefined) return 3;
  if (segment === REST) return 2;
  return segment === null ? 1 : 0;
}

/**
 * Whether Bun's router picks pattern `a` over pattern `b` for a path both
 * match: it compares them segment by segment, from the first, and the first
 * segment where they differ decides, a static segment before a param before
 * a `*` (bun-router.test.ts proves it on Bun's own router). Two patterns of
 * the same shape have no order.
 */
export function bunPicksFirst(a: string, b: string): boolean {
  const left = segmentsOf(routerRoute(a));
  const right = segmentsOf(routerRoute(b));
  if (left === undefined || right === undefined) return false;
  return picksFirst(left, right);
}

function picksFirst(a: readonly Segment[], b: readonly Segment[]): boolean {
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    const l = bunRank(a[i]);
    const r = bunRank(b[i]);
    if (l !== r) return l < r;
  }
  return false;
}

/**
 * Whether two route patterns, in Putnami (`[id]`) or Bun (`:id`, `*`)
 * syntax, may match a common path. Conservative: any syntax beyond static
 * segments and whole-segment params counts as matching anything.
 */
export function patternsMayOverlap(a: string, b: string): boolean {
  return segmentsMayOverlap(looseSegmentsOf(routerRoute(a)), looseSegmentsOf(routerRoute(b)));
}

/** {@link patternsMayOverlap} of two patterns' {@link looseSegmentsOf segments}. */
function segmentsMayOverlap(
  left: readonly (string | null | typeof REST)[] | undefined,
  right: readonly (string | null | typeof REST)[] | undefined,
): boolean {
  if (left === undefined || right === undefined) return true;
  const n = Math.max(left.length, right.length);
  for (let i = 0; i < n; i++) {
    const l = left[i];
    const r = right[i];
    // A rest segment matches whatever follows it.
    if (l === REST || r === REST) return true;
    if (l === undefined || r === undefined) return false;
    if (l !== null && r !== null && l !== r) return false;
  }
  return true;
}

/**
 * Segments of a pattern: a static string, `null` for a param (`[id]` or
 * `:id`), {@link REST} for a final `*` or `[...rest]`; `undefined` for any
 * other syntax.
 */
function looseSegmentsOf(route: string): Segment[] | undefined {
  if (route === '/') return [];
  const parts = route.slice(1).split('/');
  const segments: Segment[] = [];
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i] as string;
    const last = i === parts.length - 1;
    if (STATIC_SEGMENT.test(part)) segments.push(part);
    else if (PARAM_SEGMENT.test(part) || /^:[A-Za-z_$][\w$]*$/.test(part)) segments.push(null);
    else if (last && (part === '*' || /^\[\.\.\.[A-Za-z_$][\w$]*\]$/.test(part))) segments.push(REST);
    else return undefined;
  }
  return segments;
}

/** The pattern as the JS router records it: a leading slash, trimmed. */
export function routerRoute(path: string): string {
  const route = path === '' ? '/' : path[0] === '/' ? path : `/${path}`;
  return route.trim();
}

/** A pattern of one method, with the routes registered at it. */
interface Pattern {
  readonly route: string;
  /** The segments the JS router matches the pattern with. */
  segments: readonly Segment[];
  /**
   * The param name of each segment, as the JS router names it, `undefined` for
   * a static segment or a `*`; Bun's table names the params the same way.
   */
  names: readonly (string | undefined)[];
  readonly registered: RegisteredRoute[];
  /** Whether Bun's table holds the pattern. */
  native: boolean;
}

/**
 * The patterns of `routes`, as the JS router records them, that use only
 * static and whole-segment param segments and may match no path another
 * pattern of any method matches: the methods routed at each path they match,
 * and so its `Allow`, are those of the pattern alone.
 */
export function alonePatterns(routes: readonly RegisteredRoute[]): Set<string> {
  const patterns = new Map<string, Segment[] | undefined>();
  for (const { path } of routes) {
    const route = routerRoute(path);
    if (!patterns.has(route)) patterns.set(route, looseSegmentsOf(route));
  }
  // The JS router reads `/` as a param route when a pattern starts with a
  // param, and answers a one-segment path with it (see nativeEndpoints).
  const root = patterns.get('/');
  if (root !== undefined && [...patterns.values()].some((segments) => segments?.[0] === null)) {
    patterns.set('/', [null]);
  }
  const alone = new Set<string>();
  for (const [route, segments] of patterns) {
    if (segments === undefined || segments.includes(REST) || segmentsOf(route) === undefined) continue;
    let overlapping = false;
    for (const [other, otherSegments] of patterns) {
      if (other !== route && segmentsMayOverlap(segments, otherSegments)) {
        overlapping = true;
        break;
      }
    }
    if (!overlapping) alone.add(route);
  }
  return alone;
}

/**
 * Whether pattern `other` matches the path of segments `path`, read as the
 * JS router reads them: each static segment as written, a param any segment,
 * a `*` one segment or more, or none after a param.
 */
function matchesPath(other: readonly Segment[], path: readonly string[]): boolean {
  for (let i = 0; i < other.length; i++) {
    const segment = other[i];
    if (segment === REST) return path.length > i || (other[i - 1] === null && path.length === i);
    if (i >= path.length) return false;
    if (segment !== null && segment !== path[i]) return false;
  }
  return other.length === path.length;
}

/**
 * The test of Bun's params that tells whether `other` may match a path Bun
 * hands `pattern`, a param route: each static segment of `other` where
 * `pattern` has a param must equal that param, decoded. A decoded param that
 * spells it as an escape counts as a match: the JS router then decides.
 * `true` when `other` matches every such path.
 */
function shadowTest(pattern: Pattern, other: Pattern): readonly (readonly [string, string])[] | true {
  const checks: (readonly [string, string])[] = [];
  for (let i = 0; i < other.segments.length; i++) {
    const segment = other.segments[i];
    if (segment === REST) break;
    if (segment !== null && pattern.segments[i] === null) checks.push([pattern.names[i] as string, segment]);
  }
  return checks.length === 0 ? true : checks;
}

/**
 * The routes Bun's native router matches, each with what makes its answer
 * the JS router's: a route of a method Bun serves by name
 * ({@link NATIVE_METHODS}), not marked {@link servedByFetch}, alone at its
 * pattern for its method, whose pattern uses only static segments,
 * whole-segment params and a final `*`, and that no native route in
 * `reserved` may share a path with. A method with any pattern of another
 * syntax (an optional or a suffixed param, a `*` before the end) maps none of
 * its routes.
 *
 * Overlapping patterns all join the table: Bun picks, among the patterns
 * that match a path, the one {@link bunPicksFirst} ranks first, and each
 * route knows the other routes of its method that may still match a path Bun
 * hands it ({@link NativeEndpoint.shadowed}): the routes off the table, and
 * those Bun ranks after it. A request one of them matches goes to the JS
 * router, so the JS router's order and its fallthrough stand.
 */
export function nativeEndpoints(
  routes: readonly RegisteredRoute[],
  reserved: readonly string[] = [],
  paramNames?: ParamNamesOf,
): NativeEndpoint[] {
  const byMethod = new Map<HttpMethod, RegisteredRoute[]>();
  for (const route of routes) {
    let list = byMethod.get(route.method);
    if (list === undefined) {
      list = [];
      byMethod.set(route.method, list);
    }
    list.push(route);
  }

  const endpoints: NativeEndpoint[] = [];
  for (const [method, list] of byMethod) {
    if (!NATIVE_METHODS.has(method)) continue;
    const patterns = new Map<string, Pattern>();
    let simple = true;
    for (const registered of list) {
      const route = routerRoute(registered.path);
      const segments = segmentsOf(route);
      if (segments === undefined) {
        simple = false;
        break;
      }
      const pattern = patterns.get(route);
      if (pattern !== undefined) {
        pattern.registered.push(registered);
        continue;
      }
      const names = route
        .slice(1)
        .split('/')
        .map((segment) => PARAM_SEGMENT.exec(segment)?.[1]);
      patterns.set(route, { route, segments, names, registered: [registered], native: true });
    }
    if (!simple) continue;

    const all = [...patterns.values()];
    // The JS router reads `/` as a param route when a pattern starts with a
    // param: it never matches `/`, and answers a one-segment path with it.
    const rootParam = all.some((pattern) => pattern.segments[0] === null);
    for (const pattern of all) {
      const root = rootParam && pattern.segments.length === 0;
      if (root) {
        pattern.segments = [null];
        pattern.names = [undefined];
      }
      const named = root || namedAsTheJsRouterNamesThem(pattern, paramNames);
      pattern.native =
        !root &&
        named &&
        pattern.registered.length === 1 &&
        !isServedByFetch((pattern.registered[0] as RegisteredRoute).handler) &&
        !reserved.some((path) => patternsMayOverlap(pattern.route, path)) &&
        !wildcardSharesAParamNode(pattern, all);
    }

    for (const pattern of all) {
      if (!pattern.native) continue;
      const { segments } = pattern;
      const rest = segments[segments.length - 1] === REST;
      // The other patterns that may match a path Bun hands this one. Bun
      // picks a native pattern it ranks first whenever it matches: such a
      // pattern does not match a path Bun hands this one. A `*` pattern
      // matches paths in the JS router that Bun does not hand it (one that
      // ends with the param before the `*`), and a wildcard route reads the URL
      // path the JS router reads, which may not be the target Bun matched:
      // every such pattern counts.
      const others = all.filter(
        (other) =>
          other !== pattern &&
          overlaps(segments, other.segments) &&
          (rest ||
            !other.native ||
            other.segments[other.segments.length - 1] === REST ||
            !picksFirst(other.segments, segments)),
      );
      const registered = pattern.registered[0] as RegisteredRoute;
      const { handler, options } = registered;
      const paramNames = pattern.names.filter((name): name is string => name !== undefined);
      const safe = segmentSafeParams(handler);
      endpoints.push({
        method,
        route: pattern.route,
        bunPath: `/${segments.map((segment, i) => (segment === REST ? '*' : segment === null ? `:${pattern.names[i]}` : segment)).join('/')}`,
        hasParams: paramNames.length > 0,
        slashes: segments.length === 0 ? 1 : segments.length,
        paramNames,
        // A wildcard route reads its params from the URL path, as the JS router does.
        checkedParams: rest ? [] : paramNames.filter((name) => !safe.includes(name)),
        shadowed: rest ? undefined : shadowOf(pattern, others),
        rest: rest ? restOf(pattern, others) : undefined,
        match: {
          route: pattern.route,
          handler,
          accept: new Set(options?.accept ?? []),
          statusCode: options?.statusCode || 200,
          headMeta: options?.headMeta,
          csrfExempt: options?.csrfExempt,
          minimal: options?.minimal,
          securityHeaders: options?.securityHeaders,
          firstPartyErrors: options?.firstPartyErrors,
          maxBodySizeBytes: options?.maxBodySizeBytes,
        },
      });
    }
  }
  return endpoints;
}

/**
 * The names the JS router gives the params of `route` on `witness`, a path
 * only `route`'s pattern spells, in the order of its segments, or `undefined`
 * when it does not match `route` there. The JS router keeps one name per node
 * of its tree: two patterns that name the param of one node apart both read
 * the name it kept.
 */
export type ParamNamesOf = (route: RegisteredRoute, witness: string) => readonly string[] | undefined;

/**
 * Names the params of `pattern` as the JS router names them, read through
 * `paramNames` on a path the pattern spells; `false` when its params cannot
 * take the same names in Bun's table: the JS router gives two of them one
 * name, or a name Bun refuses to repeat in one pattern.
 */
function namedAsTheJsRouterNamesThem(pattern: Pattern, paramNames: ParamNamesOf | undefined): boolean {
  const count = pattern.names.filter((name) => name !== undefined).length;
  if (count === 0) return true;
  let names: readonly string[] = pattern.names.filter((name): name is string => name !== undefined);
  if (paramNames !== undefined) {
    const witness = `/${pattern.segments.map((segment) => (typeof segment === 'string' ? segment : '0')).join('/')}`;
    const read = paramNames(pattern.registered[0] as RegisteredRoute, witness);
    if (read === undefined) return false;
    names = read;
  }
  if (names.length !== count || new Set(names).size !== count) return false;
  let next = 0;
  pattern.names = pattern.names.map((name) => (name === undefined ? undefined : names[next++]));
  return true;
}

/**
 * Whether `pattern` is a `*` route whose prefix is also the prefix of a
 * param of another pattern. The JS router then holds the `*` route's handler
 * at that param's node too, and answers a path of one segment past the prefix
 * with it, out of the order of every other match: the route stays off the
 * table, and the routes it overlaps hand such a path to the JS router.
 */
function wildcardSharesAParamNode(pattern: Pattern, all: readonly Pattern[]): boolean {
  const { segments } = pattern;
  const at = segments.length - 1;
  if (segments[at] !== REST) return false;
  return all.some((other) => {
    if (other === pattern || other.segments[at] !== null) return false;
    for (let i = 0; i < at; i++) {
      const left = segments[i];
      const right = other.segments[i];
      if (left !== right) return false;
    }
    return true;
  });
}

/** {@link NativeEndpoint.shadowed} of a static or param route, given the other patterns that may match its paths. */
function shadowOf(pattern: Pattern, others: readonly Pattern[]): NativeEndpoint['shadowed'] {
  if (others.length === 0) return undefined;
  const tests: (readonly (readonly [string, string])[])[] = [];
  for (const other of others) {
    const test = shadowTest(pattern, other);
    // A static route's path is its own: any overlapping pattern matches it.
    if (test === true) return true;
    tests.push(test);
  }
  return (params) => {
    for (let t = 0; t < tests.length; t++) {
      const checks = tests[t] as readonly (readonly [string, string])[];
      let matches = true;
      for (let c = 0; c < checks.length; c++) {
        const [name, value] = checks[c] as readonly [string, string];
        if (params[name] !== value) {
          matches = false;
          break;
        }
      }
      if (matches) return true;
    }
    return false;
  };
}

/** {@link NativeEndpoint.rest} of a wildcard route, given the other patterns that may match its paths. */
function restOf(pattern: Pattern, others: readonly Pattern[]): NonNullable<NativeEndpoint['rest']> {
  const { segments, names } = pattern;
  const at = segments.length - 1;
  return (pathname) => {
    // The path the JS router matches: one leading slash, no trailing one.
    let start = 1;
    if (pathname.length > 1 && pathname.charCodeAt(1) === CODE_SLASH) start = 2;
    let end = pathname.length;
    while (end > start && pathname.charCodeAt(end - 1) === CODE_SLASH) end--;
    const path = end > start ? pathname.slice(start, end).split('/') : [];
    // An empty segment or no rest: the JS router reads such a path apart.
    if (path.length <= at || path.includes('')) return undefined;
    for (let i = 0; i < at; i++) {
      const segment = segments[i];
      if (segment !== null && segment !== path[i]) return undefined;
    }
    for (const other of others) if (matchesPath(other.segments, path)) return undefined;
    const params: Record<string, string> = {};
    for (let i = 0; i < at; i++) {
      const name = names[i];
      if (name !== undefined) params[name] = decodeParam(path[i] as string);
    }
    params['*'] = path.slice(at).join('/');
    return params;
  };
}
