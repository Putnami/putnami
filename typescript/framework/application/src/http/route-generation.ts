import { createHash } from 'node:crypto';
import type { Server as BunServer } from 'bun';
import type { HttpRequestContext } from './http-context.type';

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

/** A request Bun matched to a route of its table, with the route's path parameters. */
export type RouteRequest = Request & { readonly params: Record<string, string> };

/** The server Bun hands each route, as the generated routes pass it on. */
export type RouteServer = BunServer<unknown>;

/** The context of a request a generated route serves: opaque to the generated code. */
export type RouteContext = HttpRequestContext;

/** A route the server compiled at start, as its generated function reads it. */
export interface GeneratedRoute {
  /** The route's handler: for an endpoint, its input validation then its handler. */
  readonly handler: (ctx: RouteContext) => unknown;
}

/**
 * What a generated route calls on the server that serves it: everything that
 * depends on the server's configuration at start, as constants.
 */
export interface RouteRuntime {
  /** The route the server compiled for `method` and `route`; throws when it has none. */
  route(method: string, route: string): GeneratedRoute;
  /** Serves `req` through the whole pipeline, as an unmatched request. */
  serve(req: Request, server: RouteServer): RouteAnswer;
  /** Whether Bun's decoded `params` are the ones the JS router reads. */
  paramsAgree(params: Record<string, string>, route: GeneratedRoute): boolean;
  /** Serves `req` on its compiled route, its forms and deadline included. */
  compiled(
    req: Request,
    server: RouteServer,
    route: GeneratedRoute,
    params: Record<string, string> | undefined,
  ): RouteAnswer;
  /** Serves `req` on its compiled route once its Accept is matched. */
  negotiated(
    req: Request,
    server: RouteServer,
    route: GeneratedRoute,
    params: Record<string, string> | undefined,
  ): RouteAnswer;
  /** The one context of the request, matched to `route`. */
  context(
    req: Request,
    server: RouteServer,
    route: GeneratedRoute,
    params: Record<string, string> | undefined,
  ): RouteContext;
  /** Runs `action` with `ctx` as the current async context; `action` reads it with {@link taken}. */
  inContext(ctx: RouteContext, action: () => RouteAnswer): RouteAnswer;
  /** The context {@link inContext} runs its action on, taken. */
  taken(): RouteContext;
  /** Whether `value` is a promise or a thenable. */
  isThenable(value: unknown): value is PromiseLike<unknown>;
  /** The Response of the handler's `value`: a JSON value through `Response.json`. */
  answer(ctx: RouteContext, route: GeneratedRoute, value: unknown): RouteAnswer;
  /** The Response of the handler's error. */
  failed(ctx: RouteContext, error: unknown): RouteAnswer;
  /** The request failed outside its handler's answer: its scope closes, then the error goes on. */
  unanswered(ctx: RouteContext, error: unknown): RouteAnswer;
}

/** The routes of Bun's table a generated module serves, by path then method. */
export type GeneratedRouteTable = Record<
  string,
  Record<string, (req: RouteRequest, server: RouteServer) => RouteAnswer>
>;

/** A generated `routes.gen.ts` module, as `http({ routes })` takes it. */
export interface GeneratedRoutes {
  /** The fingerprint of the server shape the module was generated for. */
  readonly fingerprint: string;
  createRoutes(rt: RouteRuntime): GeneratedRouteTable;
}

/** Bumped when the emitted code changes for the same shape: a module of an older generator is another shape. */
const GENERATOR_VERSION = 1;

/** One form acting on a generated route, outermost first. */
export interface GeneratedFormShape {
  /** The option that put the form on the server, such as `http({ securityHeaders })`. */
  readonly option: string;
  /** The hooks the form runs: `passes`, `answer`, `enter`, `leave`, `fail`. */
  readonly hooks: readonly string[];
}

/** One route of Bun's table a server compiled, as generation reads it. */
export interface GeneratedRouteShape {
  readonly method: string;
  /** The framework pattern, such as `users/[id]`. */
  readonly route: string;
  /** The pattern of Bun's table, such as `/users/:id`. */
  readonly bunPath: string;
  /** The names of the path parameters, in order. */
  readonly params: readonly string[];
  /** The forms of the middlewares acting on the route, outermost first. */
  readonly forms: readonly GeneratedFormShape[];
  /** Whether the route answers any Accept, so its request reads no header to match. */
  readonly anyAccept: boolean;
  /** Whether the handler is an endpoint's, whose empty result answers 204. */
  readonly endpoint: boolean;
}

/** What a server's generated routes depend on. */
export interface ServerRouteShape {
  /** `http({ asyncContext })`: each request runs in its own async context. */
  readonly asyncContext: boolean;
  /** `http({ requestTimeoutMs })` over 0: each request is held to its deadline. */
  readonly deadlines: boolean;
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
    // Sorted, so the fingerprint does not change with the order the routes were registered in.
    routes: [...shape.routes]
      .sort(byRouteKey)
      .map((route) => [
        route.method,
        route.route,
        route.bunPath,
        route.params,
        route.forms.map((form) => [form.option, form.hooks]),
        route.anyAccept,
        route.endpoint,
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
  if (expected === fingerprint) return undefined;
  return `the routes were generated for the server shape ${expected}, and this server's is ${fingerprint}: regenerate them with the server's current options and routes`;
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

/** `code` followed by its comment, aligned. */
function line(indent: number, code: string, comment?: string): string {
  const text = `${' '.repeat(indent)}${code}`;
  return comment === undefined ? text : `${text} // ${comment.replace(/[\r\n\u2028\u2029]+/g, ' ')}`;
}

/** The forms of a route, named for the comment of the line that runs them. */
function formsComment(forms: readonly GeneratedFormShape[]): string {
  return forms.map((form) => `${form.option}: ${form.hooks.join(', ')}`).join('; ');
}

/**
 * The lines of one route: its function, and when it runs its handler itself,
 * the function that runs it in the request's context.
 */
function emitRoute(shape: ServerRouteShape, route: GeneratedRouteShape, name: string, record: string): string[] {
  const out: string[] = [];
  out.push(line(2, `// ${route.method} ${route.route.startsWith('/') ? route.route : `/${route.route}`}`));
  out.push(
    line(2, `const ${record} = rt.route(${literal(route.method)}, ${literal(route.route)});`, 'compiled at start'),
  );
  const handler = `H${record.slice(1)}`;
  out.push(line(2, `function ${name}(req: RouteRequest, server: RouteServer): RouteAnswer {`));
  if (route.method === 'GET') {
    out.push(line(4, "if (req.method !== 'GET') return rt.serve(req, server);", 'Bun serves HEAD from GET'));
  }
  const params = route.params.length > 0 ? 'params' : 'undefined';
  if (route.params.length > 0) {
    out.push(line(4, 'const params = req.params;', `path parameters: ${route.params.join(', ')}`));
    out.push(
      line(4, `if (!rt.paramsAgree(params, ${record})) return rt.serve(req, server);`, 'as the JS router reads them'),
    );
  }
  if (!route.anyAccept) {
    out.push(
      line(4, `return rt.negotiated(req, server, ${record}, ${params});`, 'endpoint accepts: the Accept is matched'),
    );
    out.push(line(2, '}'));
    return out;
  }
  if (route.forms.length > 0 || shape.deadlines) {
    const why = [
      ...(route.forms.length > 0 ? [formsComment(route.forms)] : []),
      ...(shape.deadlines ? ['http({ requestTimeoutMs }): on'] : []),
    ].join('; ');
    out.push(line(4, `return rt.compiled(req, server, ${record}, ${params});`, why));
    out.push(line(2, '}'));
    return out;
  }
  out.splice(
    2,
    0,
    line(2, `const ${handler} = ${record}.handler;`, route.endpoint ? 'endpoint: input validated' : 'the handler'),
  );
  out.push(line(4, `const ctx = rt.context(req, server, ${record}, ${params});`, 'the one object of the request'));
  if (shape.asyncContext) {
    out.push(line(4, 'try {'));
    out.push(line(6, `return rt.inContext(ctx, run_${name});`, 'http({ asyncContext }): on'));
    out.push(line(4, '} catch (error) {'));
    out.push(line(6, 'return rt.unanswered(ctx, error);'));
    out.push(line(4, '}'));
    out.push(line(2, '}'));
    out.push(line(2, `function run_${name}(): RouteAnswer {`));
    out.push(line(4, 'const ctx = rt.taken();', 'the context inContext ran with'));
  } else {
    out.push(line(4, 'try {'));
    out.push(line(6, `return run_${name}(ctx);`, 'http({ asyncContext }): off'));
    out.push(line(4, '} catch (error) {'));
    out.push(line(6, 'return rt.unanswered(ctx, error);'));
    out.push(line(4, '}'));
    out.push(line(2, '}'));
    out.push(line(2, `function run_${name}(ctx: RouteContext): RouteAnswer {`));
  }
  out.push(line(4, 'let value: unknown;'));
  out.push(line(4, 'try {'));
  out.push(line(6, `value = ${handler}(ctx);`));
  out.push(line(4, '} catch (error) {'));
  out.push(line(6, 'return rt.failed(ctx, error);'));
  out.push(line(4, '}'));
  out.push(line(4, 'if (!rt.isThenable(value)) {'));
  out.push(
    line(
      6,
      `return rt.answer(ctx, ${record}, value);`,
      route.endpoint ? 'endpoint: undefined answers 204; JSON: Response.json' : 'JSON: Response.json',
    ),
  );
  out.push(line(4, '}'));
  out.push(line(4, 'return Promise.resolve(value).then('));
  out.push(line(6, `(settled) => rt.answer(ctx, ${record}, settled),`));
  out.push(line(6, '(error: unknown) => rt.failed(ctx, error),'));
  out.push(line(4, ');'));
  out.push(line(2, '}'));
  return out;
}

/** The type import of the module, on one line when it fits in 120 columns, as the formatter keeps it. */
function importLine(names: readonly string[]): string {
  const single = `import type { ${names.join(', ')} } from '@putnami/application';`;
  if (single.length <= 120) return single;
  return ['import type {', ...names.map((name) => `  ${name},`), "} from '@putnami/application';"].join('\n');
}

/** The module of a server's generated routes, for `routes.gen.ts`. */
export function emitRoutes(shape: ServerRouteShape): string {
  const fingerprint = routeShapeFingerprint(shape);
  const taken = new Set<string>();
  const body: string[] = [];
  const table = new Map<string, string[]>();
  shape.routes.forEach((route, index) => {
    const name = functionName(route, taken);
    body.push(...emitRoute(shape, route, name, `R${index}`), '');
    let methods = table.get(route.bunPath);
    if (methods === undefined) {
      methods = [];
      table.set(route.bunPath, methods);
    }
    methods.push(`${route.method}: ${name}`);
  });
  const imports = ['GeneratedRouteTable', 'RouteAnswer', 'RouteRequest', 'RouteRuntime', 'RouteServer'];
  if (body.some((text) => text.includes(': RouteContext'))) imports.splice(2, 0, 'RouteContext');
  const out = [
    "// Generated by @putnami/application: one function per route of Bun's table. Do not edit.",
    '// Each line that runs a feature names the option that switched it on; a feature switched off runs no line.',
    importLine(imports),
    '',
    '/** The server shape these routes serve: another shape keeps the compiled routes, and the log says why. */',
    `export const fingerprint = '${fingerprint}';`,
    '',
    `export function createRoutes(rt: RouteRuntime): GeneratedRouteTable {`,
    ...body,
    line(2, 'return {'),
    ...[...table].map(([path, methods]) => line(4, `${literal(path)}: { ${methods.join(', ')} },`)),
    line(2, '};'),
    '}',
    '',
  ];
  return out.join('\n');
}
