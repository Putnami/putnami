import {
  BadRequestException,
  type ContainerContext,
  type Context,
  type DetachedScope,
  HttpException,
  type ScopeContext,
  useLogger,
} from '@putnami/runtime';
import { SCOPE_CONTAINER_KEY } from '@putnami/runtime/inject';
import { parseQueryString } from '@putnami/utils';
import { declaredError } from './declared-error';
import { type DeferredRun, type DeferredTask, DeferredTasks, type DeferredWork } from './deferred-work';
import { HttpAbortException } from './http.exception';
import { clientSweep, type SweptClient } from './client-sweep';
import { bodyTooLarge } from './request-body-bound';
import { LinkedAbortController, type RequestDeadline, type RequestDeadlines } from './request-deadlines';
import type { HttpRequestContext, HttpRequestContextInternal, Server } from './http-context.type';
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

/** The lifetime of a request its caller follows itself: its signal and its end. */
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
   * The lifetime of a request its caller follows: it builds the signal on its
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
 * What every request one server run serves shares: built once at start, so
 * each request holds it in one slot.
 */
export class ServedBy {
  constructor(
    /** Aborts when the server drains: a long stream ends on it. */
    readonly drain: AbortSignal | undefined,
    /** The DI context a request scope is created from, on its first resolve. */
    readonly containerContext: ContainerContext | undefined,
    /** The deadlines of the run's requests, when they have one. */
    readonly deadlines: RequestDeadlines | undefined,
    /** The 408 a request that reached its deadline answers. */
    readonly timeoutAnswer: (ctx: HttpRequestContextInternal) => Response,
  ) {}
}

/**
 * The fields few requests use, allocated on the first write of one: a
 * request that reads no query, sets no error and builds no signal never
 * builds it. A context derived with `Object.create` reads the request's.
 */
class ColdState {
  _secured: (() => boolean) | undefined = undefined;
  _host: (() => string) | undefined = undefined;
  _domain: (() => string) | undefined = undefined;
  _path: (() => string) | undefined = undefined;
  _query: (() => string) | undefined = undefined;
  _signal: AbortSignal | undefined = undefined;
  _signalSource: (() => AbortSignal) | undefined = undefined;
  /** The lifetime a caller of `buildHttpContext` follows the request with. */
  _lifetime: RequestLifetime | undefined = undefined;
  _endRequest: (() => void) | undefined = undefined;
  /** The Authorization header once read, `null` before its first read. */
  _authorization: string | undefined | null = null;
  _scopeContainerContext: ContainerContext | undefined = undefined;
  _scope: DetachedScope | undefined = undefined;
  __drain: AbortSignal | undefined = undefined;
  /** Whether `__drain` was set on the request, so an explicit `undefined` replaces the server's. */
  _drainSet = false;
  __requestError: unknown = undefined;
  __requestErrorLogged = false;
  __callbacks: ((r: HttpResponse) => HttpResponse)[] | undefined = undefined;
  __httpExceptionBody: { exception: unknown; body: unknown; status?: number } | undefined = undefined;
  __bodyRefusal: HttpException | undefined = undefined;
  /** The abort listeners, in the order they came, once the request held two at once. */
  _abortListeners: Set<() => void> | undefined = undefined;
  /** Why the request stopped: its timeout. */
  _stopReason: DOMException | undefined = undefined;
  /** The controller of the signal of a request with a deadline, built on its first read. */
  _controller: LinkedAbortController | undefined = undefined;
}

/**
 * The fields a context derived with `Object.create` sets as its own: a
 * setter on such a context shadows the request's value, as an assignment
 * to an inherited data field does.
 */
type OwnSlots = {
  _secured?: () => boolean;
  _host?: () => string;
  _domain?: () => string;
  _path?: () => string;
  _query?: () => string;
  _scope?: DetachedScope;
};

/** {@link HttpContext._flags}: the request read `req.signal`; Bun builds it on its first read. */
const SIGNAL_READ = 1;
/** {@link HttpContext._flags}: the request listens to its client's signal. */
const FOLLOWING = 2;
/** {@link HttpContext._flags}: the request stopped, at its timeout. */
const STOPPED = 4;
/** {@link HttpContext._flags}: the deadline answered the request with a 408. */
const TIMED_OUT = 8;

/** Defines `key` on a context derived from the request's, as an assignment to a data field would. */
function defineOwn(ctx: object, key: string, value: unknown): void {
  Object.defineProperty(ctx, key, { value, writable: true, enumerable: true, configurable: true });
}

/**
 * The resolving functions of the promise {@link HttpContext.__start} builds,
 * which it takes at once. One executor serves every request: building the
 * promise costs no closure, and no object as `Promise.withResolvers()` does.
 */
let capturedResolve: ((response: Response) => void) | undefined;
let capturedReject: ((reason: unknown) => void) | undefined;
function captureResolvers(resolve: (response: Response) => void, reject: (reason: unknown) => void): void {
  capturedResolve = resolve;
  capturedReject = reject;
}

/**
 * The per-request HTTP context, the one object the framework allocates for a
 * request it serves: it is also the request's abort hooks, its entry on the
 * shared client sweep and, with a deadline, its lifetime and its entry in the
 * deadline queue. It is a class so every request shares one hidden class
 * (monomorphic field access), and every field is initialized in the same
 * order, so later assignments by the dispatcher and the middlewares keep it.
 *
 * The fields few requests use live in a {@link ColdState}, allocated on the
 * first write of one. The request accessors (`queryParams`, `body`, `path`,
 * `query`, `host`, `domain`, `secured`) are prototype getters that build a
 * bound closure on first read and keep it: a request pays only for the
 * accessors it reads, and an assignment (the validation wrapper) replaces one.
 */
class HttpContext implements RequestAbortHooks, SweptClient, RequestDeadline {
  readonly req: Request;
  readonly method: HttpMethod;
  readonly server?: Server;
  /** The URL its caller gave, or the request's own once read: Bun builds `req.url` on each read. */
  private _url: string | undefined;
  /** The request's headers once read: Bun builds them on the first read of `req.headers`. */
  private _headers: Headers | undefined;
  /** The URL's scanner, built on first use: see {@link scanner}. An own property, so {@link requestOf} finds the request. */
  private _scanner: UrlScanner | undefined;

  route?: string;
  params: Record<string, string>;
  statusCode?: number;
  /** Set by the dispatcher on every request a route matched. */
  __matchedHandlers?: HandlerResult<RouteHandler<HttpRequestContext>>[];
  /** Set by the dispatcher on every request a route matched. */
  __firstPartyErrors?: boolean;
  /** Set by the dispatcher on every request it serves. */
  __dispatcher?: { answerError(e: unknown, context: HttpRequestContext): Promise<HttpResponse> };
  /** The request's body limit; see `HttpRequestContextInternal.__maxBodySizeBytes`. */
  __maxBodySizeBytes?: number;
  user?: Record<string, unknown>;
  /** Set on a request served with a deadline. */
  deadlineAt?: number;
  /** The request's abort hooks, an own property so a context copy keeps them: the context itself, when a server serves it. */
  [REQUEST_ABORT_HOOKS]: RequestAbortHooks | undefined;

  /** What the server run that serves the request shares with its other requests. */
  private readonly _served: ServedBy | undefined;
  /**
   * The work the request deferred, built on its first `defer`; once the
   * response went out with nothing deferred, the runner a later `defer`
   * starts at once. One slot: a request pays one field for the feature.
   */
  private _deferred: DeferredTasks | DeferredWork | undefined;
  private _body: (<T>() => Promise<T | undefined>) | undefined;
  /** The query accessor, read by every route that validates its query. */
  private _queryParams: (() => Record<string, string>) | undefined;
  private _cachedQuery: Record<string, string> | undefined;
  /** The request's log context once built; see {@link logContext}. */
  private _logContext: Record<string, unknown> | undefined;
  /** The route path of the deferred `http` log context, set by {@link deferHttpLogContext}. */
  private _logRoute: string | undefined;
  /** The method of the deferred `http` log context, as the request arrived. */
  private _logMethod: string | undefined;
  /** The fields few requests use, built on the first write of one. */
  private _cold: ColdState | undefined;
  /** {@link SIGNAL_READ}, {@link FOLLOWING}, {@link STOPPED} and {@link TIMED_OUT}. */
  private _flags: number;

  sweepPrev: SweptClient | undefined;
  sweepNext: SweptClient | undefined;
  sweepTick: number;
  swept: boolean;
  /**
   * The abort listener while the request holds one alone: the common case, a
   * request whose queries run one at a time, needs no set.
   */
  private _abortListener: (() => void) | undefined;

  expiresAt: number;
  deadlinePrev: RequestDeadline | undefined;
  deadlineNext: RequestDeadline | undefined;
  deadlineQueued: boolean;
  /** The resolving functions of the promise the request answers through, from {@link __start}. */
  private _resolve: ((response: Response) => void) | undefined;
  private _reject: ((reason: unknown) => void) | undefined;

  constructor(
    req: Request,
    method: HttpMethod | undefined,
    url: string | undefined,
    server: Server | undefined,
    maxBodySizeBytes: number | undefined,
    served: ServedBy | undefined,
  ) {
    // Each read of a native request field builds its value again: read each
    // once, and not at all when the caller already read it. The headers are
    // read on first use: a request no code asks a header of never builds them.
    this.req = req;
    this.method = method ?? (req.method as HttpMethod);
    this.server = server;
    this._url = url;
    this._headers = undefined;
    this._scanner = undefined;
    this.route = undefined;
    this.params = NO_PARAMS;
    this.statusCode = undefined;
    this.__matchedHandlers = undefined;
    this.__firstPartyErrors = undefined;
    this.__dispatcher = undefined;
    this.__maxBodySizeBytes = maxBodySizeBytes;
    this.user = undefined;
    const deadlines = served?.deadlines;
    this.deadlineAt = deadlines !== undefined ? Date.now() + deadlines.timeoutMs : undefined;
    this[REQUEST_ABORT_HOOKS] = this;
    this._served = served;
    this._deferred = undefined;
    this._body = undefined;
    this._queryParams = undefined;
    this._cachedQuery = undefined;
    this._logContext = undefined;
    this._logRoute = undefined;
    this._logMethod = undefined;
    this._cold = undefined;
    this._flags = 0;
    this.sweepPrev = undefined;
    this.sweepNext = undefined;
    this.sweepTick = 0;
    this.swept = false;
    this._abortListener = undefined;
    this.expiresAt = 0;
    this.deadlinePrev = undefined;
    this.deadlineNext = undefined;
    this.deadlineQueued = false;
    this._resolve = undefined;
    this._reject = undefined;
  }

  /** The request's cold fields, built on first use: the request's own, for a derived context too. */
  private cold(): ColdState {
    const owner = requestOf(this);
    let cold = owner._cold;
    if (cold === undefined) {
      cold = new ColdState();
      owner._cold = cold;
    }
    return cold;
  }

  /** Whether this is the request's own context, not one derived from it with `Object.create`. */
  private isRequest(): boolean {
    return Object.hasOwn(this, '_cold');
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

  /**
   * An accessor slot: the one a derived context set as its own, else the
   * request's. Built on the request's own context, so a context derived from
   * it reads the request's accessor, and a later replacement of it.
   */
  private slot<K extends keyof OwnSlots>(key: K): OwnSlots[K] {
    const own = (this as OwnSlots)[key];
    return own !== undefined ? own : (this._cold?.[key] as OwnSlots[K]);
  }

  /** Sets an accessor slot: on the request's cold fields, or as a derived context's own. */
  private setSlot<K extends keyof OwnSlots>(key: K, value: OwnSlots[K]): void {
    if (this.isRequest()) {
      (this.cold() as OwnSlots)[key] = value;
    } else {
      (this as OwnSlots)[key] = value;
    }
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
    let secured = this.slot('_secured');
    if (secured === undefined) {
      const owner = requestOf(this);
      secured = () => owner.scanner().secured;
      owner.cold()._secured = secured;
    }
    return secured;
  }

  set secured(secured: () => boolean) {
    this.setSlot('_secured', secured);
  }

  /**
   * What `ctx.secured()` answers, without building the accessor while no one
   * read nor replaced it: the request's own scanner answers, as the accessor
   * would. A context of another kind, or one whose accessor exists, is asked.
   */
  static securedOf(ctx: HttpRequestContext): boolean {
    if (ctx instanceof HttpContext && ctx.slot('_secured') === undefined) {
      const owner = requestOf(ctx);
      return owner._scanner === undefined ? securedRequest(owner.url, owner) : owner._scanner.secured;
    }
    return ctx.secured();
  }

  get host(): () => string {
    let host = this.slot('_host');
    if (host === undefined) {
      const owner = requestOf(this);
      host = () => owner.scanner().host;
      owner.cold()._host = host;
    }
    return host;
  }

  set host(host: () => string) {
    this.setSlot('_host', host);
  }

  get domain(): () => string {
    let domain = this.slot('_domain');
    if (domain === undefined) {
      const owner = requestOf(this);
      domain = () => owner.scanner().domain;
      owner.cold()._domain = domain;
    }
    return domain;
  }

  set domain(domain: () => string) {
    this.setSlot('_domain', domain);
  }

  get path(): () => string {
    let path = this.slot('_path');
    if (path === undefined) {
      const owner = requestOf(this);
      path = () => owner.scanner().path;
      owner.cold()._path = path;
    }
    return path;
  }

  set path(path: () => string) {
    this.setSlot('_path', path);
  }

  get query(): () => string {
    let query = this.slot('_query');
    if (query === undefined) {
      const owner = requestOf(this);
      query = () => owner.scanner().query;
      owner.cold()._query = query;
    }
    return query;
  }

  set query(query: () => string) {
    this.setSlot('_query', query);
  }

  /** The request's signal, built on first read: its builder's, its lifetime's, or its client's. */
  get signal(): AbortSignal {
    const owner = requestOf(this);
    const cold = owner._cold;
    if (cold?._signal !== undefined) return cold._signal;
    let signal: AbortSignal;
    if (cold?._signalSource !== undefined) {
      signal = cold._signalSource();
    } else if (cold?._lifetime !== undefined) {
      signal = cold._lifetime.signal();
    } else if (owner._served?.deadlines !== undefined) {
      signal = owner.lifetimeSignal();
    } else {
      signal = owner.req.signal;
    }
    const written = owner.cold();
    written._signal = signal;
    written._signalSource = undefined;
    return signal;
  }

  set signal(signal: AbortSignal) {
    if (!this.isRequest()) {
      defineOwn(this, 'signal', signal);
      return;
    }
    const cold = this.cold();
    cold._signal = signal;
    cold._signalSource = undefined;
  }

  /**
   * Ends the request now: its signal aborts, as it would at the timeout. Only
   * a request with a deadline has one; the function is built on first read.
   */
  get __endRequest(): (() => void) | undefined {
    const cold = this._cold;
    if (cold?._endRequest !== undefined) return cold._endRequest;
    const owner = requestOf(this);
    let endRequest: (() => void) | undefined;
    const lifetime = cold?._lifetime;
    if (lifetime !== undefined) {
      endRequest = () => lifetime.stop();
    } else if (owner._served?.deadlines !== undefined) {
      endRequest = () => owner.__stopRequest();
    }
    if (endRequest !== undefined) owner.cold()._endRequest = endRequest;
    return endRequest;
  }

  set __endRequest(endRequest: (() => void) | undefined) {
    if (this.isRequest()) this.cold()._endRequest = endRequest;
    else defineOwn(this, '__endRequest', endRequest);
  }

  /**
   * The raw Authorization header, captured for downstream service-to-service
   * forwarding. Read from the request on first use: most requests never
   * forward it. Header names are case-insensitive: one lookup finds either spelling.
   */
  get __authorizationHeader(): string | undefined {
    const cold = this._cold;
    if (cold === undefined || cold._authorization === null) {
      const authorization = this.headers.get('Authorization') ?? undefined;
      this.cold()._authorization = authorization;
      return authorization;
    }
    return cold._authorization;
  }

  set __authorizationHeader(authorization: string | undefined) {
    if (this.isRequest()) this.cold()._authorization = authorization;
    else defineOwn(this, '__authorizationHeader', authorization);
  }

  /** Aborts when the server drains: a long stream ends on it. Set by the HTTP plugin on every request it serves. */
  get __drain(): AbortSignal | undefined {
    const cold = this._cold;
    return cold?._drainSet === true ? cold.__drain : this._served?.drain;
  }

  set __drain(drain: AbortSignal | undefined) {
    if (this.isRequest()) {
      const cold = this.cold();
      cold.__drain = drain;
      cold._drainSet = true;
    } else {
      defineOwn(this, '__drain', drain);
    }
  }

  get __requestError(): unknown {
    return this._cold?.__requestError;
  }

  set __requestError(error: unknown) {
    if (this.isRequest()) this.cold().__requestError = error;
    else defineOwn(this, '__requestError', error);
  }

  get __requestErrorLogged(): boolean {
    return this._cold?.__requestErrorLogged ?? false;
  }

  set __requestErrorLogged(logged: boolean) {
    if (this.isRequest()) this.cold().__requestErrorLogged = logged;
    else defineOwn(this, '__requestErrorLogged', logged);
  }

  get __callbacks(): ((r: HttpResponse) => HttpResponse)[] | undefined {
    return this._cold?.__callbacks;
  }

  set __callbacks(callbacks: ((r: HttpResponse) => HttpResponse)[] | undefined) {
    if (this.isRequest()) this.cold().__callbacks = callbacks;
    else defineOwn(this, '__callbacks', callbacks);
  }

  /** Set by a route that answers an `HttpException` with a body of its own. */
  get __httpExceptionBody(): { exception: unknown; body: unknown; status?: number } | undefined {
    return this._cold?.__httpExceptionBody;
  }

  set __httpExceptionBody(body: { exception: unknown; body: unknown; status?: number } | undefined) {
    if (this.isRequest()) this.cold().__httpExceptionBody = body;
    else defineOwn(this, '__httpExceptionBody', body);
  }

  /** See `HttpRequestContextInternal.__bodyRefusal`. */
  get __bodyRefusal(): HttpException | undefined {
    return this._cold?.__bodyRefusal;
  }

  set __bodyRefusal(refusal: HttpException | undefined) {
    if (this.isRequest()) this.cold().__bodyRefusal = refusal;
    else defineOwn(this, '__bodyRefusal', refusal);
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
    defineOwn(this, 'defer', defer);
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
    defineOwn(derived, 'signal', new AbortController().signal);
    defineOwn(derived, '__endRequest', undefined);
    derived[REQUEST_ABORT_HOOKS] = undefined;
    derived.deadlineAt = undefined;
    return derived;
  }

  /** Records the DI context so a request scope can be materialised on demand. */
  attachScope(containerContext: ContainerContext): void {
    if (this._served?.containerContext === containerContext) return;
    this.cold()._scopeContainerContext = containerContext;
  }

  /**
   * Returns the per-request DI scope, creating it on first use. Requests whose
   * handler and middleware never resolve a dependency never pay for a scope.
   * Returns `undefined` when no DI context is attached (no registrations).
   */
  resolveScope(): ScopeContext | undefined {
    // A derived context (deferred work, a client call's scope) shares the
    // scope of the nearest context that holds one: the request's, or a
    // late deferred run's own.
    const holder = scopeHolderOf(this);
    if (holder !== this) return holder.resolveScope();
    let scope = this.scopeSlot();
    if (scope === undefined) {
      const owner = requestOf(this);
      const containerContext = owner._cold?._scopeContainerContext ?? owner._served?.containerContext;
      if (containerContext === undefined) return undefined;
      scope = containerContext.createScopeSync();
      if (Object.hasOwn(this, '_scope')) (this as OwnSlots)._scope = scope;
      else this.cold()._scope = scope;
    }
    return scope.scope;
  }

  /** The DI scope this context holds: its own, for a late deferred run, else the request's. */
  private scopeSlot(): DetachedScope | undefined {
    return Object.hasOwn(this, '_scope') ? (this as OwnSlots)._scope : this._cold?._scope;
  }

  /** Disposes the request scope if (and only if) it was materialised. */
  closeScope(): Promise<void> | void {
    const scope = this.scopeSlot();
    if (scope !== undefined) {
      return scope.close();
    }
  }

  // The request's abort hooks: it follows its client through the shared
  // client sweep, and, with a deadline, its timeout.

  /**
   * Whether the request ended: it stopped, or its client left, as the sweep
   * or the listener on its signal saw. It does not build `req.signal` to
   * look: a client that left before a statement is seen by the
   * {@link clientSweep} within one interval once the statement holds a listener.
   */
  aborted(): boolean {
    const flags = this._flags;
    return (flags & STOPPED) !== 0 || ((flags & SIGNAL_READ) !== 0 && this.req.signal.aborted);
  }

  /**
   * Calls `listener` once, when the request ends. On the client leaving:
   * within one interval of the shared {@link clientSweep} (later while the
   * event loop is saturated) while the request is on the sweep, which it
   * leaves once it held its listeners for one to two intervals; at once
   * afterwards.
   */
  onAbort(listener: () => void): void {
    // A short statement ends before its second sweep tick: no listener on the
    // client's signal, which costs Bun about 2.5 us a request.
    if ((this._flags & FOLLOWING) === 0) clientSweep.add(this);
    const listeners = this._cold?._abortListeners;
    if (listeners !== undefined) {
      listeners.add(listener);
    } else if (this._abortListener === undefined) {
      this._abortListener = listener;
    } else {
      this.cold()._abortListeners = new Set([this._abortListener, listener]);
      this._abortListener = undefined;
    }
  }

  offAbort(listener: () => void): void {
    const listeners = this._cold?._abortListeners;
    if (this._abortListener === listener) {
      this._abortListener = undefined;
    } else {
      listeners?.delete(listener);
    }
    if (this.swept && this._abortListener === undefined && (listeners === undefined || listeners.size === 0)) {
      clientSweep.remove(this);
    }
  }

  /** Whether the client left, read for the {@link clientSweep} without a listener. */
  clientLeft(): boolean {
    this._flags |= SIGNAL_READ;
    return this.req.signal.aborted;
  }

  /**
   * The request held its listeners until its second sweep tick: one listener
   * on the client's signal for every later one. A listener that could not be
   * added leaves the request to the sweep for its next statement.
   */
  follow(): void {
    this._flags |= SIGNAL_READ;
    this.req.signal.addEventListener('abort', this, { once: true });
    this._flags |= FOLLOWING;
  }

  /** The client left. */
  handleEvent(): void {
    this.abortListeners();
  }

  /** Calls every abort listener the request holds, once: the request ended. */
  private abortListeners(): void {
    clientSweep.remove(this);
    const one = this._abortListener;
    this._abortListener = undefined;
    const listeners = this._cold?._abortListeners;
    if (one !== undefined) {
      callAbortListener(one);
    }
    if (listeners === undefined || listeners.size === 0) return;
    const called = [...listeners];
    listeners.clear();
    for (const listener of called) {
      callAbortListener(listener);
    }
  }

  // The lifetime of a request served with a deadline: the signal it builds on
  // first read, its stop, its entry in the shared deadline queue and the
  // answer that the response or the 408 settles first.

  /** Whether the deadline answered the request with a 408. */
  __timedOut(): boolean {
    return (this._flags & TIMED_OUT) !== 0;
  }

  /**
   * One controller aborts with the first of the two reasons: the request
   * stopped, or its client left. Every context of the request (a derived one
   * reads it again) shares it, so the timeout aborts them all.
   */
  private lifetimeSignal(): AbortSignal {
    const cold = this.cold();
    if (cold._controller !== undefined) return cold._controller.signal;
    this._flags |= SIGNAL_READ;
    const controller = new LinkedAbortController(this.req.signal);
    cold._controller = controller;
    if (cold._stopReason !== undefined) {
      controller.abort(cold._stopReason);
    } else {
      controller.follow();
    }
    return controller.signal;
  }

  /** Ends the request now: its signal aborts with a `TimeoutError`, and its abort listeners are called. */
  __stopRequest(): void {
    if ((this._flags & STOPPED) !== 0) return;
    this._flags |= STOPPED;
    const cold = this.cold();
    cold._stopReason = new DOMException('Request Timeout', 'TimeoutError');
    cold._controller?.abort(cold._stopReason);
    this.abortListeners();
  }

  /** The deadline came first: the request stops and answers 408. */
  expire(): void {
    this._flags |= TIMED_OUT;
    this.__stopRequest();
    this._resolve?.((this._served as ServedBy).timeoutAnswer(this as unknown as HttpRequestContextInternal));
  }

  /**
   * The request answered: its deadline bounded it until its response. A
   * stream or a background task that runs on after it is no longer held to
   * it. A request that never built its signal does not read req.signal here:
   * requestEnded() reads the signal, which still sees the client leave.
   */
  __release(): void {
    if ((this._flags & (TIMED_OUT | STOPPED)) === 0 && !this._cold?._controller?.signal.aborted) {
      this.deadlineAt = undefined;
    }
  }

  /**
   * Queues the request on its deadline and gives the promise that answers it:
   * with the response {@link __settle} hands it, or with the 408 the shared
   * deadline sweeper sends first. `arrivedAt` is when the request arrived, on
   * the `performance.now()` clock; now by default.
   */
  __start(arrivedAt?: number): Promise<Response> {
    const promise = new Promise<Response>(captureResolvers);
    this._resolve = capturedResolve;
    this._reject = capturedReject;
    capturedResolve = undefined;
    capturedReject = undefined;
    ((this._served as ServedBy).deadlines as RequestDeadlines).enqueue(this, arrivedAt);
    return promise;
  }

  /** Answers with what `answer` makes of the chain's outcome, unless the deadline answered first. */
  __settle<T>(answer: (outcome: T) => Response | Promise<Response>, outcome: T): void {
    try {
      this.respond(answer(outcome));
    } catch (error) {
      this.fail(error);
    }
  }

  /**
   * Answers with the response `finish` makes of the chain's answer for this
   * request, unless the deadline answered first: as {@link __settle} does, with
   * no function of its own for the outcome.
   */
  __finish(
    finish: (context: HttpRequestContextInternal, res: HttpResponse | undefined) => Response | Promise<Response>,
    res: HttpResponse | undefined,
  ): void {
    try {
      this.respond(finish(this as unknown as HttpRequestContextInternal, res));
    } catch (error) {
      this.fail(error);
    }
  }

  /** {@link __finish} for the chain's failure: answers with what `fail` makes of `error` for this request. */
  __finishFailed(
    fail: (context: HttpRequestContextInternal, error: unknown) => Response | Promise<Response>,
    error: unknown,
  ): void {
    try {
      this.respond(fail(this as unknown as HttpRequestContextInternal, error));
    } catch (thrown) {
      this.fail(thrown);
    }
  }

  private respond(response: Response | Promise<Response>): void {
    if (response instanceof Promise) {
      response.then(
        (answered) => this.respond(answered),
        (error: unknown) => this.fail(error),
      );
      return;
    }
    this._served?.deadlines?.remove(this);
    this.__release();
    this._resolve?.(response);
  }

  private fail(error: unknown): void {
    this._served?.deadlines?.remove(this);
    this._reject?.(error);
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

/** Calls one abort listener of a request; what it throws is logged, and the others are still called. */
function callAbortListener(listener: () => void): void {
  try {
    listener();
  } catch (error) {
    useLogger().error('Request abort listener failed', error);
  }
}

/**
 * The context of a request a server serves, its one framework object: its
 * abort hooks, and, when `served` has deadlines, its lifetime.
 */
export type ServedContext = HttpRequestContextInternal & ServedLifetime;

/** The lifetime of a served request, as {@link HttpContext} implements it. */
export interface ServedLifetime {
  /** Whether the deadline answered the request with a 408. */
  __timedOut(): boolean;
  /** The request answered: its deadline no longer bounds what runs on after it. */
  __release(): void;
  /** Queues the request on its deadline; the promise answers with the response or the 408. */
  __start(arrivedAt?: number): Promise<Response>;
  /** Answers with what `answer` makes of `outcome`, unless the deadline answered first. */
  __settle<T>(answer: (outcome: T) => Response | Promise<Response>, outcome: T): void;
  /** Answers with what `finish` makes of `res` for this request, unless the deadline answered first. */
  __finish(
    finish: (context: HttpRequestContextInternal, res: HttpResponse | undefined) => Response | Promise<Response>,
    res: HttpResponse | undefined,
  ): void;
  /** {@link __finish} for a failure. */
  __finishFailed(
    fail: (context: HttpRequestContextInternal, error: unknown) => Response | Promise<Response>,
    error: unknown,
  ): void;
}

/**
 * The context of a request a server serves, built from what its caller
 * already read: the URL (a rewrite's, or the request's own), the method,
 * the body limit, and what the server run shares with its other requests.
 */
export function serveContext(
  req: Request,
  method: HttpMethod | undefined,
  url: string | undefined,
  server: Server | undefined,
  maxBodySizeBytes: number | undefined,
  served: ServedBy,
): ServedContext {
  return new HttpContext(req, method, url, server, maxBodySizeBytes, served) as unknown as ServedContext;
}

/** Whether the deadline answered the request `ctx` serves with a 408. */
export function requestTimedOut(ctx: HttpRequestContext): boolean {
  return ctx instanceof HttpContext && ctx.__timedOut();
}

export function buildHttpContext<C extends HttpRequestContext>(args: BuildContextArgs): C {
  const ctx = new HttpContext(args.req, args.method, args.url, args.server, args.maxBodySizeBytes, undefined);
  // Without a signal, the first read of `signal` takes the lifetime's or the request's.
  if (args.signal !== undefined || args.lifetime !== undefined) {
    const cold = new ColdState();
    if (typeof args.signal === 'function') cold._signalSource = args.signal;
    else cold._signal = args.signal;
    cold._lifetime = args.lifetime;
    (ctx as unknown as { _cold: ColdState })._cold = cold;
  }
  ctx[REQUEST_ABORT_HOOKS] = args.abortHooks ?? args.lifetime;
  return ctx as unknown as C;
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
 * the headers, the log context, `defer`, the Authorization header, the drain
 * signal and the error and callback fields the request keeps with its cold ones. It does not carry `throw`,
 * `signal`, `__endRequest` or the request's DI scope; a stream sets its own
 * signal.
 */
export function copyRequestContext(ctx: HttpRequestContext): HttpRequestContext {
  const internal = ctx as HttpRequestContextInternal;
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
    // The fields the request keeps with its cold ones, which a spread does not copy.
    __drain: internal.__drain,
    __requestError: internal.__requestError,
    __requestErrorLogged: internal.__requestErrorLogged,
    __callbacks: internal.__callbacks,
    __httpExceptionBody: internal.__httpExceptionBody,
    __bodyRefusal: internal.__bodyRefusal,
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
