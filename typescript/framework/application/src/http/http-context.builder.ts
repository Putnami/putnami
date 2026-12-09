import {
  BadRequestException,
  type ContainerContext,
  type Context,
  type DetachedScope,
  HttpException,
  type ScopeContext,
} from '@putnami/runtime';
import { SCOPE_CONTAINER_KEY } from '@putnami/runtime/inject';
import { parseQueryString } from '@putnami/utils';
import { declaredError } from './declared-error';
import { type DeferredRun, type DeferredTask, DeferredTasks, type DeferredWork } from './deferred-work';
import { HttpAbortException } from './http.exception';
import { bodyTooLarge } from './request-body-bound';
import type { HttpRequestContext, Server } from './http-context.type';
import type { HttpMethod } from './http-method.type';
import type { HttpResponse } from './http-response';
import type { RouteHandler } from './route.type';
import type { HandlerResult } from './router';
import { securedRequest, UrlScanner } from './url.scanner';

/**
 * The path parameters of a request no route matched, and of a route without
 * parameters: one frozen empty object every such request shares.
 */
export const NO_PARAMS: Record<string, string> = Object.freeze({}) as Record<string, string>;

/** The lifetime of a served request that has a deadline: its signal and its end. */
/**
 * The key a request context holds its {@link RequestAbortHooks} under.
 * `@putnami/database` reads the same key (`Symbol.for`, so two copies of the
 * framework agree) to cancel a query without building the request's signal.
 */
export const REQUEST_ABORT_HOOKS = Symbol.for('putnami.request.abortHooks');

/**
 * What a request's signal tells, without the signal: whether the request
 * ended, and a listener called once when it ends. A request served with a
 * deadline ends on its timeout or when its client leaves, as its signal does.
 * Its listeners are called at once on the timeout. A client that leaves is
 * seen by a shared sweep (`./client-sweep.ts`) within one interval (later
 * while the event loop is saturated) while the request is on the sweep; the
 * request leaves it for one listener on its client's signal once it held its
 * listeners for one to two intervals, and sees the client leave at once then.
 */
export interface RequestAbortHooks {
  /**
   * Whether the request ended: its timeout, or a client that left once the
   * sweep or the listener on its signal read that signal. It never builds
   * `req.signal` to look, which costs Bun about 0.2 µs a request.
   */
  aborted(): boolean;
  onAbort(listener: () => void): void;
  offAbort(listener: () => void): void;
}

export interface RequestLifetime extends RequestAbortHooks {
  /** Builds the request's signal; called once, on its first read. */
  signal(): AbortSignal;
  /** Ends the request now: its signal aborts with a `TimeoutError`. */
  stop(): void;
}

type BuildContextArgs = {
  req: Request;
  /**
   * The URL the request is routed and handled at: the one a rewrite gave it,
   * or the request's own URL its caller already read. Without one, the
   * context reads `req.url` the first time something reads its `url`.
   */
  url?: string;
  /** The request's method, when its caller already read it. Without one, the context reads `req.method`. */
  method?: HttpMethod;
  server?: Server;
  /**
   * The request's signal, or a function that builds it the first time the
   * context's `signal` is read. Without one, the first read of `signal` takes
   * the lifetime's, or `req.signal`.
   */
  signal?: AbortSignal | (() => AbortSignal);
  /**
   * The lifetime of a request with a deadline: it builds the signal on its
   * first read and gives the context its `__endRequest`.
   */
  lifetime?: RequestLifetime;
  /**
   * The request's abort hooks: its lifetime when it has one, else hooks that
   * follow its client alone. Without them, code that follows the request's
   * end reads its `signal`.
   */
  abortHooks?: RequestAbortHooks;
  maxBodySizeBytes?: number;
};

/**
 * The per-request HTTP context, implemented as a class so every request shares
 * one hidden class (monomorphic field access). The request accessors
 * (`queryParams`, `body`, `path`, `query`, `host`, `domain`, `secured`) are
 * prototype getters that build a bound closure on first read and keep it in a
 * pre-declared slot: a request pays only for the accessors it reads, and an
 * assignment (the validation wrapper) replaces one in place. Mutable plumbing
 * slots are declared and pre-initialised so later assignment by the
 * dispatcher/middleware never triggers a hidden-class transition.
 */
class HttpContext {
  readonly req: Request;
  /** The request's headers once read: Bun builds them on the first read of `req.headers`. */
  private _headers: Headers | undefined;
  readonly method: HttpMethod;
  /** The URL its caller gave, or the request's own once read: Bun builds `req.url` on each read. */
  private _url: string | undefined;
  readonly server?: Server;

  route?: string;
  params: Record<string, string>;
  statusCode?: number;
  user?: Record<string, unknown>;
  /** Set by the HTTP plugin on a request it serves with a deadline. */
  deadlineAt?: number;
  /** Set by the HTTP plugin on every request it serves. */
  __drain?: AbortSignal;
  /** Set by the dispatcher on every request a route matched. */
  __firstPartyErrors?: boolean;
  /** Set by the dispatcher on every request it serves. */
  __dispatcher?: { answerError(e: unknown, context: HttpRequestContext): Promise<HttpResponse> };
  /** Set by a route that answers an `HttpException` with a body of its own. */
  __httpExceptionBody?: { exception: unknown; body: unknown; status?: number };

  __requestError?: unknown;
  __requestErrorLogged?: boolean;
  __callbacks?: ((r: HttpResponse) => HttpResponse)[];
  __matchedHandlers?: HandlerResult<RouteHandler<HttpRequestContext>>[];

  // The accessors (`path`, `query`, `body`...) are bound closures, so they keep
  // working when extracted, destructured (the logger middleware) or copied into
  // a sub-context (WebSocket / SSE / stream / gRPC), all of which call them
  // without the original `this`. Each is built on its first read, from a
  // prototype getter, and held in its slot below: a request pays only for the
  // accessors it reads. Assigning one (the validation wrapper) replaces it.
  private _queryParams?: () => Record<string, string>;
  private _body?: <T>() => Promise<T | undefined>;
  private _secured?: () => boolean;
  private _host?: () => string;
  private _domain?: () => string;
  private _path?: () => string;
  private _query?: () => string;
  /** The request's body limit; see `HttpRequestContextInternal.__maxBodySizeBytes`. */
  __maxBodySizeBytes?: number;
  /** See `HttpRequestContextInternal.__bodyRefusal`. */
  __bodyRefusal?: HttpException;

  private _signal?: AbortSignal;
  private _signalSource?: () => AbortSignal;
  private readonly _lifetime?: RequestLifetime;
  /** The request's abort hooks, an own property so a context copy keeps them. */
  [REQUEST_ABORT_HOOKS]: RequestAbortHooks | undefined;
  private _endRequest?: () => void;
  /** The Authorization header once read, `null` before its first read. */
  private _authorization?: string | null;
  /** The request's log context once built; see {@link logContext}. */
  private _logContext?: Record<string, unknown>;
  /** The route path of the deferred `http` log context, set by {@link deferHttpLogContext}. */
  private _logRoute?: string;
  /** The method of the deferred `http` log context, as the request arrived. */
  private _logMethod?: string;
  /** The URL's scanner, built on first use: see {@link scanner}. An own property, so {@link requestOf} finds the request. */
  private _scanner: UrlScanner | undefined;
  private _cachedQuery?: Record<string, string>;
  private _scopeContainerContext?: ContainerContext;
  private _scope?: DetachedScope;
  /**
   * The work the request deferred, built on its first `defer`; once the
   * response went out with nothing deferred, the runner a later `defer`
   * starts at once. One slot: a request pays one field for the feature.
   */
  declare private _deferred: DeferredTasks | DeferredWork | undefined;

  constructor(args: BuildContextArgs) {
    const req = args.req;
    this.req = req;
    this._lifetime = args.lifetime;
    this[REQUEST_ABORT_HOOKS] = args.abortHooks ?? args.lifetime;
    this._endRequest = undefined;
    // Without a signal, the first read of `signal` takes the lifetime's or the request's.
    if (typeof args.signal === 'function') {
      this._signal = undefined;
      this._signalSource = args.signal;
    } else {
      this._signal = args.signal;
      this._signalSource = undefined;
    }
    // Each read of a native request field builds its value again: read each
    // once, and not at all when the caller already read it. The headers are
    // read on first use: a request no code asks a header of never builds them.
    this._headers = undefined;
    this.method = args.method ?? (req.method as HttpMethod);
    this._url = args.url;
    this.server = args.server;
    this._scanner = undefined;
    this._authorization = null;

    // Pre-initialise the mutable plumbing so assigning these later keeps the shape stable.
    this.route = undefined;
    this.params = NO_PARAMS;
    this.statusCode = undefined;
    this.user = undefined;
    this.deadlineAt = undefined;
    this.__drain = undefined;
    this.__firstPartyErrors = undefined;
    this.__dispatcher = undefined;
    this.__httpExceptionBody = undefined;
    this._cachedQuery = undefined;
    this._logContext = undefined;
    this._logRoute = undefined;
    this._logMethod = undefined;
    this._scopeContainerContext = undefined;
    this._scope = undefined;
    this._deferred = undefined;
    this.__requestError = undefined;
    this.__requestErrorLogged = false;
    this.__callbacks = undefined;
    this.__matchedHandlers = undefined;

    this.__maxBodySizeBytes = args.maxBodySizeBytes;
    this.__bodyRefusal = undefined;
    this._queryParams = undefined;
    this._body = undefined;
    this._secured = undefined;
    this._host = undefined;
    this._domain = undefined;
    this._path = undefined;
    this._query = undefined;
  }

  /** The URL the request is routed and handled at: its caller's, or `req.url` read on first use. */
  get url(): string {
    let url = this._url;
    if (url === undefined) {
      url = this.req.url;
      this._url = url;
    }
    return url;
  }

  /** The request's headers, read from the request on first use. */
  get headers(): Headers {
    let headers = this._headers;
    if (headers === undefined) {
      headers = this.req.headers;
      this._headers = headers;
    }
    return headers;
  }

  /** The scanner of the request's URL, built on first use. */
  private scanner(): UrlScanner {
    // The scanner reads the headers through the context, on first need only.
    if (this._scanner === undefined) this._scanner = new UrlScanner(this.url, this);
    return this._scanner;
  }

  get queryParams(): () => Record<string, string> {
    if (this._queryParams === undefined) {
      // Built on the request's own context, so a context derived from it
      // reads the request's accessor, and a later replacement of it.
      const owner = requestOf(this);
      owner._queryParams = () => {
        if (owner._cachedQuery === undefined) {
          owner._cachedQuery = parseQueryString(owner.scanner().query);
        }
        return owner._cachedQuery;
      };
    }
    return this._queryParams as () => Record<string, string>;
  }

  set queryParams(queryParams: () => Record<string, string>) {
    this._queryParams = queryParams;
  }

  get body(): <T>() => Promise<T | undefined> {
    if (this._body === undefined) {
      const owner = requestOf(this);
      owner._body = parseBody(owner.req, owner.__maxBodySizeBytes);
    }
    return this._body as <T>() => Promise<T | undefined>;
  }

  set body(body: <T>() => Promise<T | undefined>) {
    this._body = body;
  }

  /**
   * Makes `body()` answer what `check` makes of the request's body, read and
   * checked in one async frame, when no one read or replaced the accessor.
   * Answers false otherwise: the caller then wraps the accessor.
   */
  checkBody(check: (raw: unknown) => unknown): boolean {
    if (this._body !== undefined) return false;
    this._body = parseBody(this.req, this.__maxBodySizeBytes, check);
    return true;
  }

  get secured(): () => boolean {
    if (this._secured === undefined) {
      const owner = requestOf(this);
      owner._secured = () => owner.scanner().secured;
    }
    return this._secured as () => boolean;
  }

  set secured(secured: () => boolean) {
    this._secured = secured;
  }

  /**
   * What `ctx.secured()` answers, without building the accessor while no one
   * read nor replaced it: the request's own scanner answers, as the accessor
   * would. A context of another kind, or one whose accessor exists, is asked.
   */
  static securedOf(ctx: HttpRequestContext): boolean {
    if (ctx instanceof HttpContext && ctx._secured === undefined) {
      const owner = requestOf(ctx);
      return owner._scanner === undefined ? securedRequest(owner.url, owner) : owner._scanner.secured;
    }
    return ctx.secured();
  }

  get host(): () => string {
    if (this._host === undefined) {
      const owner = requestOf(this);
      owner._host = () => owner.scanner().host;
    }
    return this._host as () => string;
  }

  set host(host: () => string) {
    this._host = host;
  }

  get domain(): () => string {
    if (this._domain === undefined) {
      const owner = requestOf(this);
      owner._domain = () => owner.scanner().domain;
    }
    return this._domain as () => string;
  }

  set domain(domain: () => string) {
    this._domain = domain;
  }

  get path(): () => string {
    if (this._path === undefined) {
      const owner = requestOf(this);
      owner._path = () => owner.scanner().path;
    }
    return this._path as () => string;
  }

  set path(path: () => string) {
    this._path = path;
  }

  get query(): () => string {
    if (this._query === undefined) {
      const owner = requestOf(this);
      owner._query = () => owner.scanner().query;
    }
    return this._query as () => string;
  }

  set query(query: () => string) {
    this._query = query;
  }

  /** The request's signal, built on first read when the server gave a builder. */
  get signal(): AbortSignal {
    if (this._signal === undefined) {
      if (this._signalSource) {
        this._signal = this._signalSource();
      } else {
        this._signal = this._lifetime ? this._lifetime.signal() : this.req.signal;
      }
      this._signalSource = undefined;
    }
    return this._signal;
  }

  /**
   * Ends the request now: its signal aborts, as it would at the timeout. Only
   * a request with a deadline has one; the function is built on first read.
   */
  get __endRequest(): (() => void) | undefined {
    if (this._endRequest === undefined && this._lifetime !== undefined) {
      const lifetime = this._lifetime;
      this._endRequest = () => lifetime.stop();
    }
    return this._endRequest;
  }

  set __endRequest(endRequest: (() => void) | undefined) {
    this._endRequest = endRequest;
  }

  /**
   * The raw Authorization header, captured for downstream service-to-service
   * forwarding. Read from the request on first use: most requests never
   * forward it. Header names are case-insensitive: one lookup finds either spelling.
   */
  get __authorizationHeader(): string | undefined {
    if (this._authorization === null) {
      this._authorization = this.headers.get('Authorization') ?? undefined;
    }
    return this._authorization;
  }

  set __authorizationHeader(authorization: string | undefined) {
    this._authorization = authorization;
  }

  set signal(signal: AbortSignal) {
    this._signal = signal;
    this._signalSource = undefined;
  }

  /**
   * The request-scoped log context every logger of the request writes and
   * reads. When the logger middleware deferred its `http` field, the first
   * read builds `{ http: { method, routePath } }`: a request that writes no
   * record and sets no field never builds it.
   *
   * A context derived from this one with `Object.create` (a client call's
   * telemetry scope) reads and builds the request's own log context, as it
   * read the field the logger middleware used to set on the request.
   */
  get logContext(): Record<string, unknown> | undefined {
    const owner = ownerOf(this);
    if (owner._logContext === undefined && owner._logRoute !== undefined) {
      owner._logContext = { http: { method: owner._logMethod, routePath: owner._logRoute } };
      owner._logRoute = undefined;
      owner._logMethod = undefined;
    }
    return owner._logContext;
  }

  set logContext(logContext: Record<string, unknown> | undefined) {
    this._logContext = logContext;
    this._logRoute = undefined;
    this._logMethod = undefined;
  }

  /**
   * Defers the `http` log field, with the method and route path the request
   * has now; false when the log context already exists.
   */
  deferHttpLogContext(method: string, routePath: string): boolean {
    const owner = ownerOf(this);
    if (owner._logContext !== undefined) return false;
    owner._logRoute = routePath;
    owner._logMethod = method;
    return true;
  }

  /**
   * The path the router matches: the URL path less one leading slash, with a
   * leading slash again. A path that starts with `//` keeps one slash less,
   * as `path()` gives it; any other path is the URL path itself.
   */
  __pathname(): string {
    const pathname = requestOf(this).scanner().pathname;
    return pathname.charCodeAt(1) === 47 && pathname.charCodeAt(0) === 47 ? pathname.slice(1) : pathname;
  }

  throw(status: number, message?: string): never {
    throw new HttpAbortException(status, message);
  }

  /**
   * Answers a status the endpoint declared with `.throws()`, with the body its
   * schema types. A prototype method: a request that does not call it pays
   * nothing for it.
   */
  error(status: number, body?: unknown): never {
    return declaredError(status, body);
  }

  /**
   * Hands a task to run once the response is handed to the server, inside the request's
   * context. Each read gives a function bound to the request's own context,
   * so it keeps working once destructured and a derived context defers to
   * the request; a request that never reads it pays nothing for it.
   */
  get defer(): (task: DeferredTask) => void {
    const owner = requestOf(this);
    return (task) => owner.deferTask(task);
  }

  /** Replaces `defer` on this context alone, as an assignment does on a plain context. */
  set defer(defer: (task: DeferredTask) => void) {
    Object.defineProperty(this, 'defer', { value: defer, writable: true, enumerable: true, configurable: true });
  }

  private deferTask(task: DeferredTask): void {
    if (typeof task !== 'function') throw new TypeError('ctx.defer expects a function');
    const deferred = this._deferred;
    if (deferred instanceof DeferredTasks) {
      deferred.add(task);
      return;
    }
    const tasks = new DeferredTasks(task);
    this._deferred = tasks;
    // The response already went out: the task starts now, after nothing.
    if (deferred !== undefined) {
      deferred.start(tasks, () => this.lateRun());
    }
  }

  /** The work the request deferred, if any. */
  deferredTasks(): DeferredTasks | undefined {
    const deferred = requestOf(this)._deferred;
    return deferred instanceof DeferredTasks ? deferred : undefined;
  }

  /**
   * Ends the request's scope once its response is out: it closes now when
   * the request deferred nothing; otherwise `work` starts the deferred tasks
   * and the scope closes after them. A task deferred later starts at once.
   */
  endScope(work: DeferredWork): Promise<void> | void {
    const deferred = this._deferred;
    if (deferred === undefined) {
      this._deferred = work;
      return this.closeScope();
    }
    if (deferred instanceof DeferredTasks) {
      work.start(deferred, (first) =>
        first
          ? { context: this.deferredContext(false) as unknown as Context, after: () => this.closeScope() }
          : this.lateRun(),
      );
      return;
    }
    return this.closeScope();
  }

  /** A run of tasks deferred once the request's scope closed: its own scope, which it closes. */
  private lateRun(): DeferredRun {
    const context = this.deferredContext(true);
    return { context: context as unknown as Context, after: () => context.closeScope() };
  }

  /**
   * The context deferred work runs in: the request's, with a signal of its
   * own that never aborts and no deadline nor abort hooks, so the work is not
   * stopped by the request's end (its timeout, its client leaving). It reads
   * the request's log context, trace, accessors and DI scope through it.
   */
  private deferredContext(ownScope: boolean): HttpContext {
    const derived = Object.create(this) as HttpContext;
    // A run after the request's scope closed opens a scope of its own, which it closes.
    if (ownScope) Object.defineProperty(derived, '_scope', { value: undefined, writable: true });
    Object.defineProperty(derived, 'signal', {
      value: new AbortController().signal,
      writable: true,
      enumerable: true,
      configurable: true,
    });
    Object.defineProperty(derived, '_lifetime', { value: undefined });
    derived[REQUEST_ABORT_HOOKS] = undefined;
    derived.deadlineAt = undefined;
    return derived;
  }

  /** Records the DI context so a request scope can be materialised on demand. */
  attachScope(containerContext: ContainerContext): void {
    this._scopeContainerContext = containerContext;
  }

  /**
   * Returns the per-request DI scope, creating it on first use. Requests whose
   * handler and middleware never resolve a dependency never pay for a scope.
   * Returns `undefined` when no DI context is attached (no registrations).
   */
  resolveScope(): ScopeContext | undefined {
    if (this._scope === undefined) {
      // A derived context (deferred work, a client call's scope) shares the
      // scope of the nearest context that holds one: the request's, or a
      // late deferred run's own.
      const holder = scopeHolderOf(this);
      if (holder !== this) return holder.resolveScope();
      if (this._scopeContainerContext === undefined) {
        return undefined;
      }
      this._scope = this._scopeContainerContext.createScopeSync();
    }
    return this._scope.scope;
  }

  /** Disposes the request scope if (and only if) it was materialised. */
  closeScope(): Promise<void> | void {
    if (this._scope !== undefined) {
      return this._scope.close();
    }
  }
}

// The scope is exposed under the runtime's shared symbol via a prototype getter
// (not an own property), so reading it lazily materialises the scope without
// disturbing the instance's hidden class. `SCOPE_CONTAINER_KEY` is a runtime
// `symbol` (not `unique symbol`), so it can't be a computed class member name —
// hence the defineProperty here.
Object.defineProperty(HttpContext.prototype, SCOPE_CONTAINER_KEY, {
  configurable: true,
  get(this: HttpContext): ScopeContext | undefined {
    return this.resolveScope();
  },
});

export function buildHttpContext<C extends HttpRequestContext>(context: BuildContextArgs): C {
  return new HttpContext(context) as unknown as C;
}

/** Whether the request is secured, as `ctx.secured()` answers; see {@link HttpContext.securedOf}. */
export function requestSecured(ctx: HttpRequestContext): boolean {
  return HttpContext.securedOf(ctx);
}

/**
 * Defers the `{ method, routePath }` http log field of a request until its log
 * context is first read: when a record is written or a field is set. Returns
 * false when the context cannot defer it (not a pipeline request context, or
 * its log context already exists): the caller then sets the field itself.
 */
export function deferHttpLogContext(ctx: HttpRequestContext, method: string, routePath: string): boolean {
  return ctx instanceof HttpContext && ctx.deferHttpLogContext(method, routePath);
}

/**
 * The request context that holds the log state a context reads: itself, or,
 * for a context derived with `Object.create`, the first prototype that owns
 * it. Every context owns it from its constructor; a derived one owns it once
 * it set its own log context.
 */
function ownerOf(ctx: HttpContext): HttpContext {
  let owner: HttpContext = ctx;
  while (!Object.hasOwn(owner, '_logContext')) {
    const proto = Object.getPrototypeOf(owner) as HttpContext | null;
    if (proto === null || proto === HttpContext.prototype) return ctx;
    owner = proto;
  }
  return owner;
}

/**
 * A copy of a request context, for a context that outlives the request (a
 * stream). A spread copies own fields only: this adds the URL, the request accessors,
 * the headers, the log context, `defer` and the Authorization header. It does not carry `throw`,
 * `signal`, `__endRequest` or the request's DI scope; a stream sets its own
 * signal.
 */
export function copyRequestContext(ctx: HttpRequestContext): HttpRequestContext {
  return {
    ...ctx,
    url: ctx.url,
    headers: ctx.headers,
    queryParams: ctx.queryParams,
    body: ctx.body,
    secured: ctx.secured,
    host: ctx.host,
    domain: ctx.domain,
    path: ctx.path,
    query: ctx.query,
    logContext: ctx.logContext,
    defer: ctx.defer,
    __authorizationHeader: (ctx as HttpRequestContext & { __authorizationHeader?: string }).__authorizationHeader,
  } as HttpRequestContext;
}

/**
 * The context whose DI scope a context uses: itself, or the nearest
 * prototype that holds a scope slot of its own.
 */
function scopeHolderOf(ctx: HttpContext): HttpContext {
  let holder: HttpContext = ctx;
  while (!Object.hasOwn(holder, '_scope')) {
    const proto = Object.getPrototypeOf(holder) as HttpContext | null;
    if (proto === null || proto === HttpContext.prototype) return ctx;
    holder = proto;
  }
  return holder;
}

/**
 * The request's own context, which holds its URL scanner and its accessors:
 * itself, or the prototype a context derived with `Object.create` reads
 * through, even when the derived one set its own log context.
 */
function requestOf(ctx: HttpContext): HttpContext {
  let owner: HttpContext = ctx;
  while (!Object.hasOwn(owner, '_scanner')) {
    const proto = Object.getPrototypeOf(owner) as HttpContext | null;
    if (proto === null || proto === HttpContext.prototype) return ctx;
    owner = proto;
  }
  return owner;
}

/**
 * Makes `ctx.body()` answer what `check` makes of the request's body, `{}`
 * for an empty one, in the same async frame as the read: see
 * {@link HttpContext.checkBody}. Answers false, and changes nothing, for a
 * context of another kind or one whose accessor was read or replaced.
 */
export function checkRequestBody(ctx: HttpRequestContext, check: (raw: unknown) => unknown): boolean {
  return ctx instanceof HttpContext && ctx.checkBody(check);
}

/** Attach a DI context to a request so its scope is created lazily on first resolve. */
export function attachRequestScope(ctx: HttpRequestContext, containerContext: ContainerContext): void {
  (ctx as unknown as HttpContext).attachScope(containerContext);
}

/** The work a request served by the pipeline deferred with `ctx.defer`, if any. */
export function deferredTasksOf(ctx: HttpRequestContext): DeferredTasks | undefined {
  return (ctx as unknown as HttpContext).deferredTasks();
}

/**
 * Ends a served request's scope once its response is out: closes it now when
 * the request deferred nothing, otherwise starts its deferred work and closes
 * the scope after it. A task deferred later starts at once.
 */
export function endRequestScope(ctx: HttpRequestContext, work: DeferredWork): Promise<void> | void {
  return (ctx as unknown as HttpContext).endScope(work);
}

/** Close a request's DI scope if it was materialised; a no-op otherwise. */
export function closeRequestScope(ctx: HttpRequestContext): Promise<void> | void {
  return (ctx as unknown as HttpContext).closeScope();
}

/**
 * The form a parsed form body came from, kept on the parsed record without
 * being one of its fields: the record holds the last value of each name, and
 * a list field reads every value of its name from the form.
 */
export const FORM_DATA = Symbol.for('putnami.request.formData');

/** What `check` makes of a read body, `{}` for an empty one; the body itself without a check. */
function checkedBody<T>(body: unknown, check: ((raw: unknown) => unknown) | undefined): T | undefined {
  return (check === undefined ? body : check(body ?? {})) as T | undefined;
}

const parseBody =
  (req: Request, maxBodySizeBytes?: number, check?: (raw: unknown) => unknown) =>
  async <T>(): Promise<T | undefined> => {
    // A limit that is off awaits nothing: the read takes no frame for it.
    if (bodyLimited(maxBodySizeBytes)) await ensureBodyWithinLimit(req, maxBodySizeBytes);

    const contentTypeHeader = req.headers.get('Content-Type');
    const contentType = contentTypeHeader?.split(';')[0]?.trim().toLowerCase() ?? '';
    if (contentType === 'application/x-www-form-urlencoded' || contentType === 'multipart/form-data') {
      let form: FormData;
      try {
        form = await req.formData();
      } catch (error) {
        // A body cut before its closing boundary, or a multipart content type
        // with no boundary, is the caller's malformed request; a refusal the
        // size guard raised keeps its own status.
        if (error instanceof HttpException) throw error;
        throw new BadRequestException('Malformed form body');
      }
      const data = {} as Record<string, string | File>;
      form.forEach((value, key) => {
        data[key] = value;
      });
      Object.defineProperty(data, FORM_DATA, { value: form });

      return checkedBody<T>(data, check);
    }
    if (contentType === 'application/json') {
      // The text is read first so that only a parse failure, the caller's
      // fault, answers 400; a failed read keeps its own error.
      const text = await req.text();
      if (text.trim() === '') return checkedBody<T>(undefined, check);
      let parsed: unknown;
      try {
        parsed = JSON.parse(text);
      } catch {
        throw new BadRequestException('Malformed JSON body');
      }
      return checkedBody<T>(parsed, check);
    }
    return checkedBody<T>(undefined, check);
  };

/** Whether `maxBodySizeBytes` bounds a body: a positive, finite size. */
function bodyLimited(maxBodySizeBytes: number | undefined): maxBodySizeBytes is number {
  return maxBodySizeBytes !== undefined && maxBodySizeBytes > 0 && Number.isFinite(maxBodySizeBytes);
}

/** Default request-body size limit (1 MiB), shared by `parseBody` and the CSRF form-token extraction. */
export const DEFAULT_MAX_BODY_SIZE_BYTES = 1_048_576;

/**
 * Reject a request whose body exceeds `maxBodySizeBytes` with a 413
 * `PayloadTooLargeException` — via the `Content-Length` header when present (no body
 * read at all), otherwise by stream-counting a clone with early rejection.
 * Exported so every body-buffering consumer (e.g. CSRF form-token extraction)
 * enforces the same limit as `parseBody`.
 */
export async function ensureBodyWithinLimit(req: Request, maxBodySizeBytes?: number): Promise<void> {
  if (!bodyLimited(maxBodySizeBytes)) {
    return;
  }

  const contentLengthHeader = req.headers.get('Content-Length');
  const contentLength = contentLengthHeader ? Number.parseInt(contentLengthHeader, 10) : Number.NaN;
  if (!Number.isNaN(contentLength)) {
    if (contentLength > maxBodySizeBytes) {
      throw bodyTooLarge(maxBodySizeBytes);
    }
    return; // Content-Length is present and within limit
  }

  // No Content-Length header — stream-count bytes with early rejection
  const clonedBody = req.clone().body;
  if (!clonedBody) return;
  let totalBytes = 0;
  await clonedBody.pipeTo(
    new WritableStream({
      write(chunk) {
        totalBytes += chunk.byteLength;
        if (totalBytes > maxBodySizeBytes) {
          throw bodyTooLarge(maxBodySizeBytes);
        }
      },
    }),
  );
}
