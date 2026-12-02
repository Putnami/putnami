import type { HttpMethod } from './http-method.type';
import type { HandlerResult } from './router';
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
 * http().get('/legacy/[id]', servedByFetch((ctx) => ({ id: ctx.params?.['id'] })));
 * ```
 */
export function servedByFetch<H extends RouteHandler>(handler: H): H {
  (handler as H & { [SERVED_BY_FETCH]?: true })[SERVED_BY_FETCH] = true;
  return handler;
}

function isServedByFetch(handler: RouteHandler): boolean {
  return (handler as RouteHandler & { [SERVED_BY_FETCH]?: true })[SERVED_BY_FETCH] === true;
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
}

const CODE_HASH = 35;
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

/** The segments of a pattern, `null` for a param, or `undefined` when the pattern uses any other syntax. */
function segmentsOf(route: string): (string | null)[] | undefined {
  if (route === '/') return [];
  if (route.length < 2 || route[0] !== '/') return undefined;
  const segments: (string | null)[] = [];
  for (const segment of route.slice(1).split('/')) {
    if (STATIC_SEGMENT.test(segment)) segments.push(segment);
    else if (PARAM_SEGMENT.test(segment)) segments.push(null);
    else return undefined;
  }
  return segments;
}

/** Whether a path can match both patterns. */
function overlaps(a: readonly (string | null)[], b: readonly (string | null)[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== null && b[i] !== null && a[i] !== b[i]) return false;
  }
  return true;
}

/**
 * Whether two route patterns, in Putnami (`[id]`) or Bun (`:id`, `*`)
 * syntax, may match a common path. Conservative: any syntax beyond static
 * segments and whole-segment params counts as matching anything.
 */
export function patternsMayOverlap(a: string, b: string): boolean {
  const left = looseSegmentsOf(routerRoute(a));
  const right = looseSegmentsOf(routerRoute(b));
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

const REST = Symbol('rest');

/**
 * Segments of a pattern: a static string, `null` for a param (`[id]` or
 * `:id`), {@link REST} for a final `*` or `[...rest]`; `undefined` for any
 * other syntax.
 */
function looseSegmentsOf(route: string): (string | null | typeof REST)[] | undefined {
  if (route === '/') return [];
  const parts = route.slice(1).split('/');
  const segments: (string | null | typeof REST)[] = [];
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i];
    const last = i === parts.length - 1;
    if (STATIC_SEGMENT.test(part)) segments.push(part);
    else if (PARAM_SEGMENT.test(part) || /^:[A-Za-z_$][\w$]*$/.test(part)) segments.push(null);
    else if (last && (part === '*' || /^\[\.\.\.[A-Za-z_$][\w$]*\]$/.test(part))) segments.push(REST);
    else return undefined;
  }
  return segments;
}

/** The pattern as the JS router records it: a leading slash, trimmed. */
function routerRoute(path: string): string {
  const route = path === '' ? '/' : path[0] === '/' ? path : `/${path}`;
  return route.trim();
}

/**
 * The routes Bun's native router can match with the same answer as the JS
 * router: a route of a method Bun serves by name ({@link NATIVE_METHODS}),
 * not marked {@link servedByFetch}, alone at its pattern for its method, whose pattern uses only static and whole-segment param
 * segments and overlaps no other pattern of its method. A method with any
 * pattern of another syntax (a wildcard, an optional or suffixed param) maps
 * none of its routes.
 */
export function nativeEndpoints(routes: readonly RegisteredRoute[]): NativeEndpoint[] {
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
    const patterns = new Map<string, { segments: (string | null)[]; registered: RegisteredRoute[] }>();
    let simple = true;
    for (const registered of list) {
      const route = routerRoute(registered.path);
      const segments = segmentsOf(route);
      if (segments === undefined) {
        simple = false;
        break;
      }
      const pattern = patterns.get(route);
      if (pattern === undefined) patterns.set(route, { segments, registered: [registered] });
      else pattern.registered.push(registered);
    }
    if (!simple) continue;

    for (const [route, { segments, registered }] of patterns) {
      if (registered.length !== 1 || isServedByFetch(registered[0].handler)) continue;
      let alone = true;
      for (const [other, pattern] of patterns) {
        if (other !== route && overlaps(segments, pattern.segments)) {
          alone = false;
          break;
        }
      }
      if (!alone) continue;
      const { handler, options } = registered[0];
      endpoints.push({
        method,
        route,
        bunPath: route.replace(/\[([^\]]+)\]/g, ':$1'),
        hasParams: segments.includes(null),
        slashes: segments.length === 0 ? 1 : segments.length,
        paramNames: route
          .slice(1)
          .split('/')
          .flatMap((segment) => PARAM_SEGMENT.exec(segment)?.[1] ?? []),
        match: {
          route,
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
