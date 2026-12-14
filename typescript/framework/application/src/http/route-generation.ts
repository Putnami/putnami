import type { Server as BunServer } from 'bun';
import { createHash } from 'node:crypto';
import type { BuiltCheck } from '@putnami/runtime';
import type { HttpRequestContext } from './http-context.type';
import type { HttpResponse } from './http-response';

/**
 * Route generation: each endpoint Bun matches is served by one plain
 * TypeScript function, emitted for the shape of the server that serves it.
 *
 * The server describes its shape at start ({@link ServerRouteShape}): the
 * structural options that change the request path, and for each compiled
 * route its method, pattern, parameters and the forms of the middlewares that
 * act on it. {@link emitRoutes} writes the module of that shape: a
 * `createRoutes(rt)` factory that returns the routes of Bun's table, and the
 * {@link routeShapeFingerprint fingerprint} of the shape. Each line that runs
 * a feature carries a comment naming the option that switched it on; a
 * feature switched off runs no line. A server given a module of another shape keeps its
 * compiled routes and logs why: correctness never depends on generation.
 */

/** What a generated route answers Bun with. */
export type RouteAnswer = Response | Promise<Response>;

/**
 * What a generated route's middleware forms and handler answer, before the
 * server makes its `Response`: an `HttpResponse`, the native `Response` of a
 * JSON value no form reads after the handler, or nothing.
 */
export type RouteResponse = HttpResponse | Response | undefined;

/** A {@link RouteResponse}, at once or through a promise. */
export type RouteResult = RouteResponse | Promise<RouteResponse>;

/** A request Bun matched to a route of its table, with the route's path parameters. */
export type RouteRequest = Request & { readonly params: Record<string, string> };

/** The server Bun hands each route, as the generated routes pass it on. */
export type RouteServer = BunServer<unknown>;

/** The context of a request a generated route serves: opaque to the generated code. */
export type RouteContext = HttpRequestContext;

/** Builds the one context of a request of a route, written in one pass with the route's constants. */
export type RouteContextOf = (
  req: Request,
  server: RouteServer,
  params: Record<string, string> | undefined,
) => RouteContext;

/** A route the server compiled at start, as its generated function reads it. */
export interface GeneratedRoute {
  /** The route's handler: for an endpoint, its input validation then its handler. */
  readonly handler: (ctx: RouteContext) => unknown;
}

/**
 * The synchronous form of a middleware acting on a generated route, as its
 * generated function calls it. The function calls only the hooks the route's
 * shape lists for the form ({@link GeneratedFormShape.hooks}), in the order a
 * compiled route runs them: `passes`, `answer` and `enter` outermost first,
 * then the handler, then `leave` innermost first; `fail` sees an error that
 * escaped the forms inside it.
 */
export interface GeneratedForm {
  passes(ctx: RouteContext): boolean;
  answer(ctx: RouteContext): HttpResponse | Promise<HttpResponse | undefined> | undefined;
  enter(ctx: RouteContext): unknown;
  leave(ctx: RouteContext, response: HttpResponse | undefined, state: unknown): HttpResponse | undefined;
  /** A form that reads only the answer's status leaves the native answer as it is (see {@link GeneratedFormShape.readsNativeAnswer}). */
  leave(ctx: RouteContext, response: Response, state: unknown): Response;
  fail(ctx: RouteContext, error: unknown, state: unknown): void;
}

/**
 * What a generated route calls on the server that serves it: everything that
 * depends on the server's configuration at start, as constants.
 */
export interface RouteRuntime {
  /** The route the server compiled for `method` and `route`; throws when it has none. */
  route(method: string, route: string): GeneratedRoute;
  /**
   * Installs on `route` the input checks the module holds, compiled at build,
   * so its handler validates its inputs with them and builds no function from source.
   */
  checks(route: GeneratedRoute, checks: Readonly<Record<string, BuiltCheck>>): void;
  /** The form `index` of the middlewares acting on `route`, outermost first; throws when it has none. */
  form(route: GeneratedRoute, index: number): GeneratedForm;
  /** Serves `req` through the whole pipeline, as an unmatched request. */
  serve(req: Request, server: RouteServer): RouteAnswer;
  /**
   * Serves a request Bun handed `route`'s function with another method than
   * its own (a HEAD at a GET route) as the route compiled at start serves it:
   * its compiled HEAD, the GET route with its answer stripped of its body,
   * when it has one, and the whole pipeline otherwise.
   */
  otherMethod(req: Request, server: RouteServer, route: GeneratedRoute): RouteAnswer;
  /** Whether Bun's decoded `params` are the ones the JS router reads, for the params the route's validation leaves open. */
  paramsAgree(params: Record<string, string>, route: GeneratedRoute): boolean;
  /** Whether another route may match the path Bun handed `route` with `params`: the JS router then picks. */
  shadowed(params: Record<string, string>, route: GeneratedRoute): boolean;
  /**
   * The params of a wildcard `route`, read from the URL path as the JS router
   * reads it, the rest of the path as `*`; `undefined` when the JS router could
   * match the request otherwise.
   */
  rest(req: Request, route: GeneratedRoute): Record<string, string> | undefined;
  /** Whether a rewrite of the server routes `req` elsewhere. */
  rewritten(req: Request): boolean;
  /** Serves `req` on its compiled route once its Accept is matched. */
  negotiated(
    req: Request,
    server: RouteServer,
    route: GeneratedRoute,
    params: Record<string, string> | undefined,
  ): RouteAnswer;
  /**
   * The factory of the contexts of `route`'s requests, built at start: each
   * gives the one context of a request, written in one pass with the route's
   * constants, in the shape of the generated routes' contexts.
   */
  contextOf(route: GeneratedRoute): RouteContextOf;
  /**
   * The answer of a route whose handler answers a literal, built at start:
   * the native Response its handler's value gives, its JSON written once,
   * with the headers the forms acting on the route add to it, when nothing
   * reads the request to answer it but its scheme and its Accept (the
   * handler it serves answers a literal, a JSON object, array, number or
   * boolean, and forms whose effect on it is known at start); `undefined`
   * otherwise, and the route answers as any other. The answer it gives is
   * `undefined` for a request it does not answer (an Accept that may take
   * another type than JSON, a log record written at debug): the route then
   * answers it as any other.
   */
  literal(route: GeneratedRoute): ((req: RouteRequest) => Response | undefined) | undefined;
  /** Bounds every read of the request's body at its route's limit, before any form or handler reads it. */
  bound(ctx: RouteContext): void;
  /** The 413 of a request whose body is over its limit, which answers in place of the handler; `undefined` otherwise. */
  refusal(ctx: RouteContext): unknown;
  /** Runs `action` with `ctx` as the current async context; `action` reads it with {@link taken}. */
  inContext<T>(ctx: RouteContext, action: () => T): T;
  /** The context {@link inContext} runs its action on, taken. */
  taken(): RouteContext;
  /**
   * The current async context: in a continuation a route attached inside
   * {@link inContext}, the context it ran with, so the continuation captures
   * nothing and is built once per route.
   */
  current(): RouteContext;
  /**
   * Attaches `answered` and `failed` to `value` as `Promise.resolve(value).then`
   * does, with `ctx` carried for them: they read it with {@link carried}, so,
   * without the async context, they capture nothing and are built once per
   * route. The application's async context does not see it: `useContext()`
   * reads nothing more than without it.
   */
  carry<T>(
    ctx: RouteContext,
    value: PromiseLike<unknown>,
    answered: (settled: unknown) => T,
    failed: (error: unknown) => T,
  ): Promise<Awaited<T>>;
  /** In a continuation {@link carry} attached, the context it carried. */
  carried(): RouteContext;
  /** Whether `value` is a promise or a thenable. */
  isThenable(value: unknown): value is PromiseLike<unknown>;
  /** The Response of the handler's `value`: a JSON value through `Response.json`. */
  answer(ctx: RouteContext, route: GeneratedRoute, value: unknown): RouteAnswer;
  /** The Response of the handler's error. */
  failed(ctx: RouteContext, error: unknown): RouteAnswer;
  /** The request failed outside its handler's answer: its scope closes, then the error goes on. */
  unanswered(ctx: RouteContext, error: unknown): RouteAnswer;
  /**
   * The answer of the handler's `value`, for the forms to leave: a JSON value
   * no form reads after the handler as its native `Response`. An error past
   * the dispatcher's own answer rejects.
   */
  respond(ctx: RouteContext, route: GeneratedRoute, value: unknown): RouteResult;
  /** The dispatcher's answer to the handler's error, for the forms to leave. An error past it rejects. */
  failure(ctx: RouteContext, error: unknown): Promise<RouteResponse>;
  /** The answer of an error that escaped the forms: the request's answer, as the middleware chain gives it. */
  answerError(ctx: RouteContext, error: unknown): HttpResponse | Promise<HttpResponse>;
  /** The Response of the forms' `answer`, once the request's scope is closed. */
  finish(ctx: RouteContext, answer: RouteResult): RouteAnswer;
  /**
   * The Response of the forms' `answer`, held to the request's deadline,
   * counted from the request's arrival, which its context recorded: an
   * answer that waits past it answers 408. An answer {@link hold} gave is
   * already held.
   */
  held(ctx: RouteContext, answer: RouteResult): RouteAnswer;
  /**
   * Holds the request to its deadline before its answer is known: the
   * promise answers with what {@link settled} hands it, or with the 408 past
   * the deadline.
   */
  hold(ctx: RouteContext): RouteAnswer;
  /** Answers the request {@link hold} held with the forms' `answer`, unless its deadline answered first. */
  settled(ctx: RouteContext, answer: RouteResult): void;
}

/** The routes of Bun's table a generated module serves, by path then method. */
export type GeneratedRouteTable = Record<
  string,
  Record<string, (req: RouteRequest, server: RouteServer) => RouteAnswer>
>;

/** The routes of one server shape: its fingerprint, and the factory of its routes. */
export interface GeneratedShapeRoutes {
  /** The fingerprint of the server shape the routes were generated for. */
  readonly fingerprint: string;
  createRoutes(rt: RouteRuntime): GeneratedRouteTable;
}

/** A generated `routes.gen.ts` module, as `http({ routes })` takes it. */
export interface GeneratedRoutes extends GeneratedShapeRoutes {
  /**
   * The routes of the same server once the environment switches telemetry on
   * at start (`OTEL_EXPORTER_OTLP_ENDPOINT`, without `telemetry()` in the
   * source): its routes run `telemetry()`'s form outermost. A server of that
   * shape serves them.
   */
  readonly withEnvironmentTelemetry?: GeneratedShapeRoutes;
}

/** Where `putnami build` and `putnami generate` write a project's generated routes module, under its root. */
export const BUILD_ROUTES_MODULE = '.gen/src/http/routes.gen.ts';

/** The key a packaged build registers the generated routes module under, as it registers the other generated modules. */
export const ROUTES_LOADER_KEY = 'routes-loader';

/** Bumped when the emitted code changes for the same shape: a module of an older generator is another shape. */
const GENERATOR_VERSION = 10;

/** One form acting on a generated route, outermost first. */
export interface GeneratedFormShape {
  /** The option that put the form on the server, such as `http({ securityHeaders })`. */
  readonly option: string;
  /** The hooks the form runs: `passes`, `answer`, `enter`, `leave`, `fail`. */
  readonly hooks: readonly string[];
  /**
   * Its `enter` keeps what its `leave` and `fail` read on the request: the
   * route keeps no state of its own for it, and they get `undefined`.
   */
  readonly keepsNoState?: true;
  /**
   * Its `leave` reads only the answer's status, and the route answers a JSON
   * value natively with the headers of the forms' effects: the route runs
   * its `leave` on that native `Response`, and no other form's. At most one
   * form of a route carries it.
   */
  readonly readsNativeAnswer?: true;
}

/** One route of Bun's table a server compiled, as generation reads it. */
export interface GeneratedRouteShape {
  readonly method: string;
  /** The framework pattern, such as `users/[id]`. */
  readonly route: string;
  /** The pattern of Bun's table, such as `/users/:id`. */
  readonly bunPath: string;
  /** The names of the path parameters, in order; `*` for the rest of a wildcard route's path. */
  readonly params: readonly string[];
  /**
   * The parameters whose value Bun and the JS router may read apart, which
   * the route checks: those its validation does not already refuse.
   */
  readonly checkedParams: readonly string[];
  /** Whether another route may match a path Bun hands the route. */
  readonly shadowed: boolean;
  /** Whether the route ends with `*`, and reads its params from the URL path. */
  readonly rest: boolean;
  /** The forms of the middlewares acting on the route, outermost first. */
  readonly forms: readonly GeneratedFormShape[];
  /** Whether the route answers any Accept, so its request reads no header to match. */
  readonly anyAccept: boolean;
  /** Whether the handler is an endpoint's, whose empty result answers 204. */
  readonly endpoint: boolean;
  /**
   * Whose limit bounds the route's request body: `server` for
   * `http({ maxBodySizeBytes })`, `route` for the route's own
   * `maxBodySizeBytes` (also when it lifts the server's bound); `undefined`
   * for a method without a body, or when neither bounds it.
   */
  readonly bodyBound: 'server' | 'route' | undefined;
  /**
   * The input checks of an endpoint route, by input (`params`, `query`,
   * `headers`, `body`): the digest and the TypeScript source of each, which
   * the module writes; `undefined` when the route validates no input.
   */
  readonly checks?: Readonly<Record<string, { readonly digest: string; readonly source: string }>>;
  /**
   * Whether the handler of a route answers a literal value and reads nothing
   * else (`answersLiteral`), and the forms acting on it add to its answer
   * what is known at start: the module asks the runtime for the Response it
   * answers. Out of the fingerprint: the runtime checks the
   * handler it serves again, and a route it does not take answers as any
   * other, so a module stays valid whichever printer read the source.
   */
  readonly literal?: true;
}

/** What a server's generated routes depend on. */
export interface ServerRouteShape {
  /** `http({ asyncContext })`: each request runs in its own async context. */
  readonly asyncContext: boolean;
  /** `http({ requestTimeoutMs })` over 0: each request is held to its deadline. */
  readonly deadlines: boolean;
  /** `http().rewrite(...)`: a rewrite may route a request elsewhere. */
  readonly rewrites: boolean;
  /** The compiled routes, in the order the server registered them. */
  readonly routes: readonly GeneratedRouteShape[];
}

/** Orders routes by method then pattern. */
function byRouteKey(a: GeneratedRouteShape, b: GeneratedRouteShape): number {
  const left = `${a.method} ${a.route}`;
  const right = `${b.method} ${b.route}`;
  return left < right ? -1 : left > right ? 1 : 0;
}

/** The fingerprint of a server shape: a generated module serves only the shape it names. */
export function routeShapeFingerprint(shape: ServerRouteShape): string {
  const canonical = JSON.stringify({
    generator: GENERATOR_VERSION,
    asyncContext: shape.asyncContext,
    deadlines: shape.deadlines,
    rewrites: shape.rewrites,
    // Sorted, so the fingerprint does not change with the order the routes were registered in.
    routes: [...shape.routes]
      .sort(byRouteKey)
      .map((route) => [
        route.method,
        route.route,
        route.bunPath,
        route.params,
        route.checkedParams,
        route.shadowed,
        route.rest,
        route.forms.map((form) => [
          form.option,
          form.hooks,
          ...(form.keepsNoState ? [true] : []),
          ...(form.readsNativeAnswer ? ['readsNativeAnswer'] : []),
        ]),
        route.anyAccept,
        route.endpoint,
        route.bodyBound ?? null,
        route.checks === undefined ? null : Object.entries(route.checks).map(([input, check]) => [input, check.digest]),
      ]),
  });
  return createHash('sha256').update(canonical).digest('hex').slice(0, 16);
}

/**
 * Why a module generated for the fingerprint `expected` cannot serve a server
 * of shape `actual`, or `undefined` when it can: both fingerprints, for the log.
 */
export function routeShapeMismatch(expected: string, actual: ServerRouteShape): string | undefined {
  const fingerprint = routeShapeFingerprint(actual);
  return expected === fingerprint ? undefined : mismatchOf([expected], fingerprint);
}

/** Why routes generated for the shapes `expected` cannot serve a server of shape `fingerprint`. */
function mismatchOf(expected: readonly string[], fingerprint: string): string {
  return `the routes were generated for the server shape ${expected.join(' or ')}, and this server's is ${fingerprint}: regenerate them with the server's current options and routes`;
}

/**
 * The routes of `module` that serve a server of shape `actual`: the module's
 * own, or those it carries for the telemetry the environment switches on; a
 * string says why none does.
 */
export function routesOfShape(module: GeneratedRoutes, actual: ServerRouteShape): GeneratedShapeRoutes | string {
  const fingerprint = routeShapeFingerprint(actual);
  const candidates: GeneratedShapeRoutes[] = [module];
  if (module.withEnvironmentTelemetry !== undefined) candidates.push(module.withEnvironmentTelemetry);
  const found = candidates.find((routes) => routes.fingerprint === fingerprint);
  return (
    found ??
    mismatchOf(
      candidates.map((routes) => routes.fingerprint),
      fingerprint,
    )
  );
}

/** A name of the route's function, unique within the module. */
function functionName(route: GeneratedRouteShape, taken: Set<string>): string {
  const path = route.route
    .replace(/\[\.\.\.(\w+)\]/g, '$1')
    .replace(/\[(\w+)\]/g, '$1')
    .replace(/[^A-Za-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '');
  const base = `${route.method}_${path || 'root'}`;
  let name = base;
  for (let i = 2; taken.has(name); i++) name = `${base}_${i}`;
  taken.add(name);
  return name;
}

/** A string literal of `value`. */
const literal = (value: string): string => JSON.stringify(value).replace(/'/g, "\\'").replace(/^"|"$/g, "'");

/*
 * The reasons a generated route names beside the lines that break a rule for
 * the request path: each such line is preceded by a comment that starts with
 * `exception:` and gives one of them.
 */

/** A form that keeps a state per request: the continuations carry it. */
const CARRIES_A_STATE = 'a form keeps a state per request: the continuations carry it, built per request';

/**
 * How a route of `shape` attaches the continuations it builds once per route
 * to the handler's `value`, and how they read the request: from the async
 * context the request runs in, or, without it, from the context
 * `rt.carry` carries for them.
 */
function sharedContinuations(shape: ServerRouteShape): {
  attach: (answered: string, failed: string) => string;
  current: string;
  currentWhy: string;
} {
  return shape.asyncContext
    ? {
        attach: (answered, failed) => `Promise.resolve(value).then(${answered}, ${failed})`,
        current: 'rt.current()',
        currentWhy: 'the context inContext ran with',
      }
    : {
        attach: (answered, failed) => `rt.carry(ctx, value, ${answered}, ${failed})`,
        current: 'rt.carried()',
        currentWhy: 'http({ asyncContext }): off, the context rt.carry carried',
      };
}

/** An answer that waits past the handler's: an error, or a form's asynchronous answer. */
const WAITING_ANSWER = "an error or a form's asynchronous answer waits: its continuations carry the request";

/** `code` followed by its comment, aligned. */
function line(indent: number, code: string, comment?: string): string {
  const text = `${' '.repeat(indent)}${code}`;
  return comment === undefined ? text : `${text} // ${comment.replace(/[\r\n\u2028\u2029]+/g, ' ')}`;
}

/**
 * The lines of a check's source, indented from `indent`: each block it opens
 * indents the lines inside it by two more columns.
 */
function indentSource(indent: number, source: string): string[] {
  let depth = 0;
  return source.split('\n').map((text) => {
    const code = text.trim();
    if (code.startsWith('}')) depth--;
    const written = line(indent + 2 * Math.max(depth, 0), code);
    depth += (code.match(/\{/g) ?? []).length - (code.match(/\}/g) ?? []).length + (code.startsWith('}') ? 1 : 0);
    return written;
  });
}

/** An HTTP method token, as Bun's table keys it. */
const METHOD = /^[A-Z]+$/;
/** A path parameter name, as the emitted comments name it. */
const PARAM = /^[A-Za-z_$][\w$]*$/;
/** Whether `text` holds a control character or a line terminator: text that would end the emitted line it is written on. */
function breaksLine(text: string): boolean {
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || code === 0x20_28 || code === 0x20_29) return true;
  }
  return false;
}

/**
 * Refuses a route whose text `emitRoutes` cannot write as it is: a method
 * that is not an HTTP token, a pattern that would end the line it is written
 * on, or a parameter that is not a name.
 */
function checkRoute(route: GeneratedRouteShape): void {
  const at = JSON.stringify(`${route.method} ${route.route}`);
  if (!METHOD.test(route.method)) {
    throw new Error(`emitRoutes: route ${at}: the method ${JSON.stringify(route.method)} is not an HTTP method token`);
  }
  if (breaksLine(route.route) || breaksLine(route.bunPath)) {
    throw new Error(`emitRoutes: route ${at}: its pattern holds a control character or a line terminator`);
  }
  route.params.forEach((param, i) => {
    // A wildcard route's last parameter is the rest of its path.
    if (route.rest && param === '*' && i === route.params.length - 1) return;
    if (!PARAM.test(param)) {
      throw new Error(`emitRoutes: route ${at}: the parameter ${JSON.stringify(param)} is not a name`);
    }
  });
  for (const param of route.checkedParams) {
    if (!route.params.includes(param) || param === '*') {
      throw new Error(
        `emitRoutes: route ${at}: the checked parameter ${JSON.stringify(param)} is not one of its params`,
      );
    }
  }
}

/** What the generated lines of one route's forms read: the names of their constants and states. */
interface FormsOfRoute {
  /** The constant of each form: `F<route>_<index>`. */
  readonly constants: readonly string[];
  /** Whether form `i` keeps whether it passed, for its `leave` or `fail`. */
  readonly keepsPassed: readonly boolean[];
  /** Whether form `i` keeps the state it entered with, for its `leave` or `fail`. */
  readonly keepsState: readonly boolean[];
  /** The states the forms keep, as the arguments of the route's helpers. */
  readonly states: readonly string[];
  /** The parameters of the route's helpers that receive {@link states}. */
  readonly stateParams: readonly string[];
  readonly leaves: boolean;
  readonly fails: boolean;
}

function formsOf(route: GeneratedRouteShape, index: number): FormsOfRoute {
  const has = (i: number, hook: string) => route.forms[i].hooks.includes(hook);
  const keeps = route.forms.map((_, i) => has(i, 'leave') || has(i, 'fail'));
  const keepsPassed = keeps.map((kept, i) => kept && has(i, 'passes'));
  const keepsState = keeps.map((kept, i) => kept && has(i, 'enter') && route.forms[i].keepsNoState !== true);
  const states: string[] = [];
  const stateParams: string[] = [];
  route.forms.forEach((_, i) => {
    if (keepsPassed[i]) {
      states.push(`p${i}`);
      stateParams.push(`p${i}: boolean`);
    }
    if (keepsState[i]) {
      states.push(`s${i}`);
      stateParams.push(`s${i}: unknown`);
    }
  });
  return {
    constants: route.forms.map((_, i) => `F${index}_${i}`),
    keepsPassed,
    keepsState,
    states,
    stateParams,
    leaves: route.forms.some((_, i) => has(i, 'leave')),
    fails: route.forms.some((_, i) => has(i, 'fail')),
  };
}

/**
 * The first line of a function, on one line when it fits in 120 columns,
 * otherwise one parameter per line, as the formatter keeps it.
 */
function signature(indent: number, name: string, params: readonly string[], returns: string): string[] {
  const single = line(indent, `function ${name}(${params.join(', ')}): ${returns} {`);
  if (single.length <= 120) return [single];
  return [
    line(indent, `function ${name}(`),
    ...params.map((param) => line(indent + 2, `${param},`)),
    line(indent, `): ${returns} {`),
  ];
}

/** The arguments of a call, after `head`. */
const args = (...parts: (string | readonly string[])[]): string => parts.flat().join(', ');

/**
 * The lines of one route: its function, and when it runs its handler itself,
 * the function that runs it in the request's context, and the helpers that
 * run its forms past the handler.
 */
function emitRoute(shape: ServerRouteShape, route: GeneratedRouteShape, name: string, index: number): string[] {
  checkRoute(route);
  const record = `R${index}`;
  const handler = `H${index}`;
  const context = `C${index}`;
  const out: string[] = [];
  out.push(line(2, `// ${route.method} ${route.route.startsWith('/') ? route.route : `/${route.route}`}`));
  out.push(
    line(2, `const ${record} = rt.route(${literal(route.method)}, ${literal(route.route)});`, 'compiled at start'),
  );
  const head: string[] = [line(2, `function ${name}(req: RouteRequest, server: RouteServer): RouteAnswer {`)];
  if (shape.rewrites) {
    head.push(line(4, 'if (rt.rewritten(req)) return rt.serve(req, server);', 'http().rewrite: on, routes elsewhere'));
  }
  if (route.method === 'GET') {
    head.push(
      line(
        4,
        `if (req.method !== 'GET') return rt.otherMethod(req, server, ${record});`,
        'Bun serves HEAD from GET: the compiled route answers it',
      ),
    );
  }
  const params = route.params.length > 0 ? 'params' : 'undefined';
  if (route.rest) {
    head.push(
      line(4, `const params = rt.rest(req, ${record});`, `wildcard: ${route.params.join(', ')}, from the URL path`),
    );
    head.push(line(4, 'if (params === undefined) return rt.serve(req, server);', 'another route may match it'));
  } else if (route.params.length > 0) {
    head.push(line(4, 'const params = req.params;', `path parameters: ${route.params.join(', ')}`));
    if (route.checkedParams.length > 0) {
      head.push(
        line(
          4,
          `if (!rt.paramsAgree(params, ${record})) return rt.serve(req, server);`,
          `as the JS router reads ${route.checkedParams.join(', ')}`,
        ),
      );
    }
    if (route.shadowed) {
      head.push(
        line(4, `if (rt.shadowed(params, ${record})) return rt.serve(req, server);`, 'another route may match it'),
      );
    }
  }
  if (!route.anyAccept) {
    out.push(...head);
    out.push(
      line(4, `return rt.negotiated(req, server, ${record}, ${params});`, 'endpoint accepts: the Accept is matched'),
    );
    out.push(line(2, '}'));
    return out;
  }
  const forms = formsOf(route, index);
  if (route.checks !== undefined && Object.keys(route.checks).length > 0) {
    // The checks are code the schema compiler writes, as it writes them at runtime: the route's lint rules do not hold them.
    out.push(line(2, '// biome-ignore-start lint: the input checks, written by the schema compiler'));
    out.push(line(2, '// biome-ignore format: the input checks, written by the schema compiler'));
    out.push(line(2, `rt.checks(${record}, {`, 'api(): the input checks, compiled at build'));
    for (const [input, check] of Object.entries(route.checks)) {
      out.push(line(4, `${input}: {`));
      out.push(line(6, `digest: ${literal(check.digest)},`));
      out.push(...indentSource(6, `create: ${check.source},`));
      out.push(line(4, '},'));
    }
    out.push(line(2, '});'));
    out.push(line(2, '// biome-ignore-end lint: the input checks, written by the schema compiler'));
  }
  out.push(
    line(2, `const ${handler} = ${record}.handler;`, route.endpoint ? 'endpoint: input validated' : 'the handler'),
  );
  route.forms.forEach((form, i) => {
    out.push(line(2, `const ${forms.constants[i]} = rt.form(${record}, ${i});`, form.option));
  });
  out.push(
    line(
      2,
      `const ${context} = rt.contextOf(${record});`,
      "the route's context: its constants, written with the request's fields",
    ),
  );
  // A route with no form and no deadline answers with the Response of its handler's value itself.
  const direct = route.forms.length === 0 && !shape.deadlines;
  // A literal answer runs no code of the application per request: no deadline can pass on it.
  const literalAnswer = route.literal === true && route.bodyBound === undefined;
  if (literalAnswer) {
    const options = route.forms.map((form) => form.option);
    out.push(
      line(
        2,
        `const L${index} = rt.literal(${record});`,
        options.length === 0
          ? 'the handler answers a literal: its Response, built at start'
          : `the handler answers a literal: its Response, built at start, with what ${options.join(', ')} add to it`,
      ),
    );
  }
  out.push(...head);
  if (literalAnswer) {
    out.push(
      line(
        4,
        `const literal = L${index} === undefined ? undefined : L${index}(req);`,
        'the Response built at start, for a request the runtime answers from it',
      ),
    );
    out.push(
      line(
        4,
        'if (literal !== undefined) return literal;',
        shape.deadlines ? 'http({ requestTimeoutMs }): answered at once' : undefined,
      ),
    );
  }
  out.push(
    line(
      4,
      `const ctx = ${context}(req, server, ${params});`,
      shape.deadlines
        ? 'the one object of the request; http({ requestTimeoutMs }): on, it records the arrival'
        : 'the one object of the request',
    ),
  );
  const bodyOption = route.bodyBound === 'route' ? "the route's maxBodySizeBytes" : 'http({ maxBodySizeBytes })';
  const bound = line(6, 'rt.bound(ctx);', `${bodyOption}: on, before any form or handler reads the body`);
  const run = shape.asyncContext ? `rt.inContext(ctx, run_${name})` : `run_${name}(ctx)`;
  const runWhy = shape.asyncContext ? 'http({ asyncContext }): on' : 'http({ asyncContext }): off';
  if (direct) {
    out.push(line(4, 'try {'));
    if (route.bodyBound !== undefined) out.push(bound);
    out.push(line(6, `return ${run};`, runWhy));
    out.push(line(4, '} catch (error) {'));
    out.push(line(6, 'return rt.unanswered(ctx, error);'));
    out.push(line(4, '}'));
  } else {
    out.push(line(4, 'let answer: RouteResult;'));
    out.push(line(4, 'try {'));
    if (route.bodyBound !== undefined) out.push(bound);
    out.push(line(6, `answer = ${run};`, runWhy));
    out.push(line(4, '} catch (error) {'));
    out.push(line(6, 'answer = Promise.reject(error);'));
    out.push(line(4, '}'));
    out.push(
      shape.deadlines
        ? line(4, 'return rt.held(ctx, answer);', 'http({ requestTimeoutMs }): on, 408 past the deadline')
        : line(4, 'return rt.finish(ctx, answer);'),
    );
  }
  out.push(line(2, '}'));
  const returns = direct ? 'RouteAnswer' : 'RouteResult';
  if (shape.asyncContext) {
    out.push(line(2, `function run_${name}(): ${returns} {`));
    out.push(line(4, 'const ctx = rt.taken();', 'the context inContext ran with'));
  } else {
    out.push(line(2, `function run_${name}(ctx: RouteContext): ${returns} {`));
  }
  const answerWhy = route.endpoint ? 'endpoint: undefined answers 204; JSON: Response.json' : 'JSON: Response.json';
  const shared = sharedContinuations(shape);
  if (direct) {
    if (route.bodyBound !== undefined) {
      out.push(line(4, 'const refusal = rt.refusal(ctx);', `${bodyOption}: on, a body over the limit`));
      out.push(line(4, 'if (refusal !== undefined) return rt.failed(ctx, refusal);', 'answers 413'));
    }
    out.push(line(4, 'let value: unknown;'));
    out.push(line(4, 'try {'));
    out.push(line(6, `value = ${handler}(ctx);`));
    out.push(line(4, '} catch (error) {'));
    out.push(line(6, 'return rt.failed(ctx, error);'));
    out.push(line(4, '}'));
    out.push(line(4, 'if (!rt.isThenable(value)) {'));
    out.push(line(6, `return rt.answer(ctx, ${record}, value);`, answerWhy));
    out.push(line(4, '}'));
    // The continuations read the request from the async context, or from what rt.carry carries: built once, they capture nothing.
    out.push(line(4, `return ${shared.attach(`answered${index}`, `failed${index}`)};`));
    out.push(line(2, '}'));
    out.push(line(2, `function answered${index}(settled: unknown): RouteAnswer {`));
    out.push(line(4, `return rt.answer(${shared.current}, ${record}, settled);`, shared.currentWhy));
    out.push(line(2, '}'));
    out.push(line(2, `function failed${index}(error: unknown): RouteAnswer {`));
    out.push(line(4, `return rt.failed(${shared.current}, error);`, shared.currentWhy));
    out.push(line(2, '}'));
    return out;
  }
  out.push(...emitForms(route, name, forms));
  const n = route.forms.length;
  // The answer once the part inside the first `depth` forms gave `expression`: the forms leave it, or fail.
  const settle = (depth: number, expression: string) =>
    `settle_${name}(${args('ctx', forms.leaves || forms.fails ? [String(depth)] : [], expression, forms.states)})`;
  if (route.bodyBound !== undefined) {
    out.push(line(4, 'const refusal = rt.refusal(ctx);', `${bodyOption}: on, a body over the limit`));
    out.push(line(4, `if (refusal !== undefined) return ${settle(n, 'rt.failure(ctx, refusal)')};`, 'answers 413'));
  }
  out.push(line(4, 'let value: unknown;'));
  out.push(line(4, 'try {'));
  out.push(line(6, `value = ${handler}(ctx);`));
  out.push(line(4, '} catch (error) {'));
  out.push(line(6, `return ${settle(n, 'rt.failure(ctx, error)')};`));
  out.push(line(4, '}'));
  out.push(line(4, 'if (!rt.isThenable(value)) {'));
  out.push(line(6, `return ${settle(n, `rt.respond(ctx, ${record}, value)`)};`, answerWhy));
  out.push(line(4, '}'));
  const passed = forms.states.length === 1 && forms.states[0].startsWith('p') ? forms.states[0] : undefined;
  if (forms.states.length === 0 || passed !== undefined) {
    // The continuations read the request from the async context, or from what rt.carry carries: built once, they capture nothing.
    // A form's passed flag picks the pair that carries it.
    const variants =
      passed === undefined
        ? [{ suffix: '', states: [] as string[] }]
        : [
            { suffix: '', states: ['false'] },
            { suffix: '_passed', states: ['true'] },
          ];
    const then = (suffix: string) => shared.attach(`answered${index}${suffix}`, `failed${index}${suffix}`);
    const settleWith = (states: readonly string[], expression: string) =>
      `settle_${name}(${args('ctx', forms.leaves || forms.fails ? [String(n)] : [], expression, states)})`;
    if (shape.deadlines) {
      // The continuations answer the held request themselves: its answer takes no promise of its own.
      if (passed !== undefined) out.push(line(4, `if (${passed}) ${then('_passed')};`));
      if (passed !== undefined) out.push(line(4, `else ${then('')};`));
      else out.push(line(4, `${then('')};`));
      out.push(line(4, 'return rt.hold(ctx);', 'http({ requestTimeoutMs }): on, 408 past the deadline'));
      out.push(line(2, '}'));
      for (const variant of variants) {
        for (const [kind, param, expression] of [
          ['answered', 'settled: unknown', `rt.respond(ctx, ${record}, settled)`],
          ['failed', 'error: unknown', 'rt.failure(ctx, error)'],
        ] as const) {
          out.push(line(2, `function ${kind}${index}${variant.suffix}(${param}): void {`));
          out.push(line(4, `const ctx = ${shared.current};`, shared.currentWhy));
          out.push(line(4, 'let answer: RouteResult;'));
          out.push(line(4, 'try {'));
          out.push(line(6, `answer = ${settleWith(variant.states, expression)};`));
          out.push(line(4, '} catch (thrown) {'));
          out.push(line(6, 'answer = Promise.reject(thrown);'));
          out.push(line(4, '}'));
          out.push(line(4, 'rt.settled(ctx, answer);'));
          out.push(line(2, '}'));
        }
      }
      out.push(...emitHelpers(route, name, forms));
      return out;
    }
    if (passed !== undefined) out.push(line(4, `if (${passed}) return ${then('_passed')};`));
    out.push(line(4, `return ${then('')};`));
    out.push(line(2, '}'));
    for (const variant of variants) {
      out.push(line(2, `function answered${index}${variant.suffix}(settled: unknown): RouteResult {`));
      out.push(line(4, `const ctx = ${shared.current};`, shared.currentWhy));
      out.push(line(4, `return ${settleWith(variant.states, `rt.respond(ctx, ${record}, settled)`)};`));
      out.push(line(2, '}'));
      out.push(line(2, `function failed${index}${variant.suffix}(error: unknown): RouteResult {`));
      out.push(line(4, `const ctx = ${shared.current};`, shared.currentWhy));
      out.push(line(4, `return ${settleWith(variant.states, 'rt.failure(ctx, error)')};`));
      out.push(line(2, '}'));
    }
    out.push(...emitHelpers(route, name, forms));
    return out;
  }
  if (shape.deadlines) {
    // The continuations answer the held request themselves: its answer takes no promise of its own.
    // Each carries the request, and the forms' states, as arguments.
    const carried = args('ctx', forms.states);
    out.push(line(4, `// exception: ${CARRIES_A_STATE}`));
    out.push(line(4, 'Promise.resolve(value).then('));
    out.push(line(6, `(settled) => answered_${name}(${args(carried, 'settled')}),`));
    out.push(line(6, `(error: unknown) => failed_${name}(${args(carried, 'error')}),`));
    out.push(line(4, ');'));
    out.push(line(4, 'return rt.hold(ctx);', 'http({ requestTimeoutMs }): on, 408 past the deadline'));
    out.push(line(2, '}'));
    for (const [kind, param, expression] of [
      ['answered', 'settled: unknown', `rt.respond(ctx, ${record}, settled)`],
      ['failed', 'error: unknown', 'rt.failure(ctx, error)'],
    ] as const) {
      out.push(...signature(2, `${kind}_${name}`, ['ctx: RouteContext', ...forms.stateParams, param], 'void'));
      out.push(line(4, 'let answer: RouteResult;'));
      out.push(line(4, 'try {'));
      out.push(line(6, `answer = ${settle(n, expression)};`));
      out.push(line(4, '} catch (thrown) {'));
      out.push(line(6, 'answer = Promise.reject(thrown);'));
      out.push(line(4, '}'));
      out.push(line(4, 'rt.settled(ctx, answer);'));
      out.push(line(2, '}'));
    }
    out.push(...emitHelpers(route, name, forms));
    return out;
  }
  out.push(line(4, `// exception: ${CARRIES_A_STATE}`));
  out.push(line(4, 'return Promise.resolve(value).then('));
  out.push(line(6, `(settled) => ${settle(n, `rt.respond(ctx, ${record}, settled)`)},`));
  out.push(line(6, `(error: unknown) => ${settle(n, 'rt.failure(ctx, error)')},`));
  out.push(line(4, ');'));
  out.push(line(2, '}'));
  out.push(...emitHelpers(route, name, forms));
  return out;
}

/**
 * The lines that run a route's forms before its handler, outermost first, as
 * a compiled route runs them: a form that passes runs no other hook, an
 * answer ends the request there, and an error goes to the forms outside the
 * one that threw it.
 */
function emitForms(route: GeneratedRouteShape, name: string, forms: FormsOfRoute): string[] {
  if (route.forms.length === 0) return [];
  const out: string[] = [];
  const answering = route.forms.flatMap((form, i) => (form.hooks.includes('answer') ? [i] : []));
  // Which form answered matters only to the forms that leave or fail outside it.
  const tracksAnswer = answering.length > 1 && (forms.leaves || forms.fails);
  route.forms.forEach((_, i) => {
    if (forms.keepsPassed[i]) out.push(line(4, `let p${i} = false;`));
    if (forms.keepsState[i]) out.push(line(4, `let s${i}: unknown;`));
  });
  // Only a second form moves it: with one, it stays 0.
  const declared = route.forms.length > 1 ? 'let' : 'const';
  if (forms.fails) out.push(line(4, `${declared} at = 0;`, 'the form running, whose outer forms see its error'));
  if (answering.length > 0) out.push(line(4, 'let early: RouteResult;', 'an answer of a form, which ends the request'));
  if (tracksAnswer) out.push(line(4, 'let answeredAt = 0;', 'the form that answered'));
  out.push(line(4, 'try {'));
  // Each form that answers holds the forms inside it in a block they run in only when it did not answer.
  let depth = 6;
  route.forms.forEach((form, i) => {
    const constant = forms.constants[i];
    const has = (hook: string) => form.hooks.includes(hook);
    let indent = depth;
    if (forms.fails && i > 0) out.push(line(indent, `at = ${i};`));
    const rest = has('answer') || has('enter');
    let open = false;
    if (has('passes')) {
      const why = `${form.option}: passes`;
      if (forms.keepsPassed[i]) {
        out.push(line(indent, `p${i} = ${constant}.passes(ctx);`, why));
        if (rest) out.push(line(indent, `if (!p${i}) {`));
      } else if (rest) {
        out.push(line(indent, `const p${i} = ${constant}.passes(ctx);`, why));
        out.push(line(indent, `if (!p${i}) {`));
      } else {
        out.push(line(indent, `${constant}.passes(ctx);`, why));
      }
      if (rest) {
        open = true;
        indent += 2;
      }
    }
    if (has('answer')) {
      if (tracksAnswer) out.push(line(indent, `answeredAt = ${i};`));
      out.push(line(indent, `early = ${constant}.answer(ctx);`, `${form.option}: answer`));
    }
    if (has('enter')) {
      const call = `${constant}.enter(ctx);`;
      const enter = forms.keepsState[i] ? `s${i} = ${call}` : call;
      out.push(
        has('answer')
          ? line(indent, `if (early === undefined) ${enter}`, `${form.option}: enter`)
          : line(indent, enter, `${form.option}: enter`),
      );
    }
    if (open) out.push(line(depth, '}'));
    if (has('answer') && i < route.forms.length - 1) {
      out.push(line(depth, 'if (early === undefined) {', 'the forms inside it run'));
      depth += 2;
    }
  });
  for (; depth > 6; depth -= 2) out.push(line(depth - 2, '}'));
  out.push(line(4, '} catch (error) {'));
  out.push(
    line(
      6,
      forms.fails
        ? `return fail_${name}(${args('ctx', 'at', 'error', forms.states)});`
        : 'return rt.answerError(ctx, error);',
    ),
  );
  out.push(line(4, '}'));
  if (answering.length > 0) {
    // Settled past the forms' block: what fails from here is not theirs to fail twice.
    const at = tracksAnswer ? 'answeredAt' : String(answering[0]);
    const settle = `settle_${name}(${args('ctx', forms.leaves || forms.fails ? [at] : [], 'early', forms.states)})`;
    out.push(line(4, `if (early !== undefined) return ${settle};`, 'the forms outside it leave'));
  }
  return out;
}

/**
 * The helpers of a route with forms or a deadline: `settle_` hands the
 * answer of the part inside the first `depth` forms to `leave_`, or its error
 * to `fail_`; `leave_` runs each form's `leave`, innermost first; `fail_`
 * runs each form's `fail`, innermost first, then answers the error.
 */
function emitHelpers(route: GeneratedRouteShape, name: string, forms: FormsOfRoute): string[] {
  const out: string[] = [];
  const depthParam = forms.leaves || forms.fails ? ['depth: number'] : [];
  const depthArg = forms.leaves || forms.fails ? ['depth'] : [];
  const fail = (at: string, error: string) =>
    forms.fails ? `fail_${name}(${args('ctx', at, error, forms.states)})` : `rt.answerError(ctx, ${error})`;
  out.push(
    ...signature(
      2,
      `settle_${name}`,
      ['ctx: RouteContext', ...depthParam, 'answer: RouteResult', ...forms.stateParams],
      'RouteResult',
    ),
  );
  out.push(line(4, 'if (answer instanceof Promise) {'));
  out.push(line(6, `// exception: ${WAITING_ANSWER}`));
  if (forms.leaves) {
    out.push(line(6, 'return answer.then('));
    out.push(line(8, `(response) => leave_${name}(${args('ctx', depthArg, 'response', forms.states)}),`));
    out.push(line(8, `(error: unknown) => ${fail('depth', 'error')},`));
    out.push(line(6, ');'));
  } else {
    out.push(line(6, `return answer.catch((error: unknown) => ${fail(forms.fails ? 'depth' : '', 'error')});`));
  }
  out.push(line(4, '}'));
  out.push(
    line(
      4,
      forms.leaves ? `return leave_${name}(${args('ctx', depthArg, 'answer', forms.states)});` : 'return answer;',
    ),
  );
  out.push(line(2, '}'));
  if (forms.leaves) {
    out.push(
      ...signature(
        2,
        `leave_${name}`,
        ['ctx: RouteContext', 'depth: number', 'response: RouteResponse', ...forms.stateParams],
        'RouteResult',
      ),
    );
    // At most one form reads the native answer: two forms that act per request keep the HttpResponse.
    const reader = route.forms.findIndex((form) => form.readsNativeAnswer && form.hooks.includes('leave'));
    if (reader < 0) {
      out.push(line(4, 'if (response instanceof Response) return response;', 'a native answer: no form reads it'));
    } else {
      // The forms' headers are already on the native answer: only the form that reads its status leaves it.
      const option = route.forms[reader].option;
      const ran = forms.keepsPassed[reader] ? `depth > ${reader} && !p${reader}` : `depth > ${reader}`;
      const state = forms.keepsState[reader] ? `s${reader}` : 'undefined';
      out.push(line(4, 'if (response instanceof Response) {', `a native answer: only ${option} reads its status`));
      out.push(line(6, 'try {'));
      out.push(line(8, `if (${ran}) ${forms.constants[reader]}.leave(ctx, response, ${state});`, `${option}: leave`));
      out.push(line(6, '} catch (error) {'));
      out.push(line(8, `return ${fail(String(reader), 'error')};`));
      out.push(line(6, '}'));
      out.push(line(6, 'return response;'));
      out.push(line(4, '}'));
    }
    out.push(line(4, 'let answer = response;'));
    if (forms.fails) out.push(line(4, 'let at = depth;'));
    out.push(line(4, 'try {'));
    for (let i = route.forms.length - 1; i >= 0; i--) {
      const form = route.forms[i];
      if (!form.hooks.includes('leave')) continue;
      if (forms.fails) out.push(line(6, `at = ${i};`));
      const ran = forms.keepsPassed[i] ? `depth > ${i} && !p${i}` : `depth > ${i}`;
      const state = forms.keepsState[i] ? `s${i}` : 'undefined';
      out.push(
        line(6, `if (${ran}) answer = ${forms.constants[i]}.leave(ctx, answer, ${state});`, `${form.option}: leave`),
      );
    }
    out.push(line(4, '} catch (error) {'));
    out.push(line(6, `return ${fail('at', 'error')};`));
    out.push(line(4, '}'));
    out.push(line(4, 'return answer;'));
    out.push(line(2, '}'));
  }
  if (forms.fails) {
    out.push(
      ...signature(
        2,
        `fail_${name}`,
        ['ctx: RouteContext', 'depth: number', 'error: unknown', ...forms.stateParams],
        'RouteResult',
      ),
    );
    out.push(line(4, 'let current = error;'));
    for (let i = route.forms.length - 1; i >= 0; i--) {
      const form = route.forms[i];
      if (!form.hooks.includes('fail')) continue;
      const ran = forms.keepsPassed[i] ? `depth > ${i} && !p${i}` : `depth > ${i}`;
      const state = forms.keepsState[i] ? `s${i}` : 'undefined';
      out.push(line(4, `if (${ran}) {`));
      out.push(line(6, 'try {'));
      out.push(line(8, `${forms.constants[i]}.fail(ctx, current, ${state});`, `${form.option}: fail`));
      out.push(line(6, '} catch (thrown) {'));
      out.push(line(8, 'current = thrown;'));
      out.push(line(6, '}'));
      out.push(line(4, '}'));
    }
    out.push(line(4, 'return rt.answerError(ctx, current);'));
    out.push(line(2, '}'));
  }
  return out;
}

/** The type import of the module, on one line when it fits in 120 columns, as the formatter keeps it. */
function importLine(names: readonly string[]): string {
  const single = `import type { ${names.join(', ')} } from '@putnami/application';`;
  if (single.length <= 120) return single;
  return ['import type {', ...names.map((name) => `  ${name},`), "} from '@putnami/application';"].join('\n');
}

/** The routes factory `name` of `shape`, and the code of its body. */
function emitFactory(shape: ServerRouteShape, name: string): string[] {
  const taken = new Set<string>();
  const body: string[] = [];
  const table = new Map<string, string[]>();
  shape.routes.forEach((route, index) => {
    const fn = functionName(route, taken);
    body.push(...emitRoute(shape, route, fn, index), '');
    let methods = table.get(route.bunPath);
    if (methods === undefined) {
      methods = [];
      table.set(route.bunPath, methods);
    }
    methods.push(`${route.method}: ${fn}`);
  });
  return [
    `${name === 'createRoutes' ? 'export ' : ''}function ${name}(rt: RouteRuntime): GeneratedRouteTable {`,
    ...body,
    line(2, 'return {'),
    ...[...table].map(([path, methods]) => line(4, `${literal(path)}: { ${methods.join(', ')} },`)),
    line(2, '};'),
    '}',
  ];
}

/**
 * The module of a server's generated routes, for `routes.gen.ts`. With
 * `withEnvironmentTelemetry`, the shape of the same server once the
 * environment switches telemetry on at start, the module also carries the
 * routes of that shape.
 */
export function emitRoutes(shape: ServerRouteShape, withEnvironmentTelemetry?: ServerRouteShape): string {
  const factories = [...emitFactory(shape, 'createRoutes')];
  if (withEnvironmentTelemetry !== undefined) {
    factories.push(
      '',
      '/**',
      ' * The same server once the environment switches telemetry on at start',
      " * (OTEL_EXPORTER_OTLP_ENDPOINT, without telemetry() in the source): its routes run telemetry()'s form.",
      ' */',
      'export const withEnvironmentTelemetry = {',
      `  fingerprint: '${routeShapeFingerprint(withEnvironmentTelemetry)}',`,
      '  createRoutes: createRoutesWithEnvironmentTelemetry,',
      '};',
      '',
      ...emitFactory(withEnvironmentTelemetry, 'createRoutesWithEnvironmentTelemetry'),
    );
  }
  const code = factories.join('\n');
  const imports = [
    'GeneratedRouteTable',
    'RouteAnswer',
    'RouteContext',
    'RouteRequest',
    'RouteResponse',
    'RouteResult',
    'RouteRuntime',
    'RouteServer',
  ].filter(
    (type) => new RegExp(`: ${type}\\b`).test(code) || type === 'GeneratedRouteTable' || type === 'RouteRuntime',
  );
  const out = [
    "// Generated by @putnami/application: one function per route of Bun's table. Do not edit.",
    '// Each line that runs a feature names the option that switched it on; a feature switched off runs no line.',
    importLine(imports),
    '',
    '/** The server shape these routes serve: another shape keeps the compiled routes, and the log says why. */',
    `export const fingerprint = '${routeShapeFingerprint(shape)}';`,
    '',
    ...factories,
    '',
  ];
  return out.join('\n');
}
