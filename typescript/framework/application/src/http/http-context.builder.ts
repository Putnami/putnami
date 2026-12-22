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
import {
  CLIENT_FOLLOW,
  CLIENT_GONE,
  CLIENT_LEFT,
  clientSweep,
  SWEEP_NEXT,
  SWEEP_PREV,
  SWEEP_TICK,
  NOT_SWEPT,
  type SweptClient,
} from './client-sweep';
import { bodyTooLarge } from './request-body-bound';
import {
  DEADLINE_AT,
  DEADLINE_EXPIRE,
  DEADLINE_NEXT,
  DEADLINE_PREV,
  DEADLINE_QUEUED,
  LinkedAbortController,
  type RequestDeadline,
  type RequestDeadlines,
} from './request-deadlines';
import type { HttpRequestContext, HttpRequestContextInternal, Server } from './http-context.type';
import type { HttpMethod } from './http-method.type';
import type { HttpResponse } from './http-response';
import type { RouteHandler } from './route.type';
import type { HandlerResult } from './router';
import { traceIdsOf } from './trace-ids';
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
export const REQUEST_ABORT_HOOKS = Symbol.for('putnami.request.abortHooks.v2');
// The key carries the version of the hooks' shape (`v2`: the members under the
// `Symbol.for` keys below): a copy of `@putnami/database` that reads another
// shape finds no hooks under its key and follows the context's signal.

/*
 * The members of the abort hooks, under `Symbol.for` keys that
 * `@putnami/database` reads too: the hooks are the request's context, whose
 * string keys are the handler's to write.
 */
export const REQUEST_ABORTED: unique symbol = Symbol.for('putnami.request.aborted');
export const REQUEST_ON_ABORT: unique symbol = Symbol.for('putnami.request.onAbort');
export const REQUEST_OFF_ABORT: unique symbol = Symbol.for('putnami.request.offAbort');

/** The abort hooks a request context holds under {@link REQUEST_ABORT_HOOKS}, as the framework reads them. */
export interface AbortHookProtocol {
  /** See {@link RequestAbortHooks.aborted}. */
  [REQUEST_ABORTED](): boolean;
  [REQUEST_ON_ABORT](listener: () => void): void;
  [REQUEST_OFF_ABORT](listener: () => void): void;
}

/**
 * What a request's signal tells, without the signal: whether the request
 * ended, and a listener called once when it ends. A request served with a
 * deadline ends on its timeout or when its client leaves, as its signal does.
 * Its listeners are called at once on the timeout. On a server some plugin
 * follows the requests of, a client that leaves is seen by a shared sweep
 * (`./client-sweep.ts`) within one interval (later while the event loop is
 * saturated) while the request is on the sweep; the request leaves it for one
 * listener on its client's signal once it held its listeners for one to two
 * intervals, and sees the client leave at once then. On a server nothing
 * follows, the first listener adds that listener on the client's signal.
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
    /**
     * Whether a plugin follows the end of the run's requests (it declared
     * {@link RequestFollower.followsRequests}): their contexts then carry the
     * shared client sweep's entry. A deadline always does.
     */
    readonly followed: boolean = true,
    /** Whether the server rewrites requests: see {@link HttpRequestContext.hasRewrites}. */
    readonly rewrites: boolean = false,
  ) {}
}

/**
 * A plugin that follows the end of the requests a server serves: it holds
 * abort listeners on a request's {@link RequestAbortHooks} while its work
 * runs, as the SQL layer does for a query. A server whose plugins declare
 * none builds its request contexts without the client sweep's entry; a
 * listener added anyway listens to the client's signal itself.
 *
 * Reserved to the `@putnami/*` packages, such as the SQL layer.
 *
 * @internal
 */
export interface RequestFollower {
  /** Whether the plugin follows the end of the requests, read once when the server starts. */
  followsRequests(): boolean;
}

/** Whether `plugin` declares that it follows the end of the requests a server serves. */
export function followsRequests(plugin: unknown): boolean {
  return (
    typeof plugin === 'object' &&
    plugin !== null &&
    typeof (plugin as Partial<RequestFollower>).followsRequests === 'function' &&
    (plugin as RequestFollower).followsRequests() === true
  );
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
  /** A trace id code set on the request, in place of the one it took at entry. */
  traceId: string | undefined = undefined;
  /** The incoming legacy request id the request's records carry as `request_id`. */
  requestId: string | undefined = undefined;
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

/*
 * The fields the framework keeps on the context under symbols: a handler may
 * write any string key on its context but `handleEvent` and the names that
 * start with an underscore.
 */
const SERVED: unique symbol = Symbol('served');
const COLD: unique symbol = Symbol('cold');
const FLAGS: unique symbol = Symbol('flags');
const ABORT_LISTENER: unique symbol = Symbol('abortListener');
const RESOLVE: unique symbol = Symbol('resolve');
const REJECT: unique symbol = Symbol('reject');

/** {@link FLAGS}: the request read `req.signal`; Bun builds it on its first read. */
const SIGNAL_READ = 1;
/** {@link FLAGS}: the request listens to its client's signal. */
const FOLLOWING = 2;
/** {@link FLAGS}: the request stopped, at its timeout. */
const STOPPED = 4;
/** {@link FLAGS}: the deadline answered the request with a 408. */
const TIMED_OUT = 8;
/**
 * {@link FLAGS}: the body bound found the request's `Content-Length` within
 * its limit, so a read of the body takes no more than that: `body()` checks
 * no length again. See {@link markBodyLengthChecked}.
 */
const BODY_LENGTH_CHECKED = 16;

/** {@link holdHttpLog}: the request log holds the request; its `leave` and `fail` read it back with {@link heldHttpLog}. */
export const HTTP_LOG_HELD = 1;
/** {@link holdHttpLog}: the `http` log field is written, or deferred until the log context is first read. */
export const HTTP_LOG_WRITTEN = 2;

/** The log context of a request that set it to `undefined`: read as `undefined`, and the deferred field is not built. */
const LOG_CONTEXT_CLEARED: Record<string, unknown> = Object.freeze({});

/** Defines `key` on a context derived from the request's, as an assignment to a data field would. */
function defineOwn(ctx: object, key: string, value: unknown): void {
  Object.defineProperty(ctx, key, { value, writable: true, enumerable: true, configurable: true });
}

/**
 * The resolving functions of the promise {@link DeadlinedHttpContext.start} builds,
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
 * request it serves: it is also the request's abort hooks. A run some plugin
 * follows serves a {@link FollowedHttpContext}, also the request's entry on
 * the shared client sweep; a run with a deadline a {@link DeadlinedHttpContext},
 * also the request's lifetime and its entry in the deadline queue. A run with
 * neither builds no field of theirs. Each is a class, so every request of a
 * run shares one hidden class (monomorphic field access), and every field is
 * initialized in the same order, so later assignments by the dispatcher and
 * the middlewares keep it.
 *
 * The fields few requests use live in a {@link ColdState}, allocated on the
 * first write of one. The request accessors (`queryParams`, `body`, `path`,
 * `query`, `host`, `domain`, `secured`) are prototype getters that build a
 * bound closure on first read and keep it: a request pays only for the
 * accessors it reads, and an assignment (the validation wrapper) replaces one.
 */
class HttpContext implements AbortHookProtocol {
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
  __dispatcher?: {
    answerError(e: unknown, context: HttpRequestContext): Promise<HttpResponse>;
    answerRefusal(e: unknown, context: HttpRequestContext): Promise<HttpResponse | undefined>;
  };
  /** The request's body limit; see `HttpRequestContextInternal.__maxBodySizeBytes`. */
  __maxBodySizeBytes?: number;
  user?: Record<string, unknown>;
  /** Set on a request served with a deadline. */
  deadlineAt?: number;
  /** The request's abort hooks, an own property so a context copy keeps them: the context itself, when a server serves it. */
  [REQUEST_ABORT_HOOKS]: AbortHookProtocol | undefined;

  /** What the server run that serves the request shares with its other requests. */
  protected readonly [SERVED]: ServedBy | undefined;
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
  /**
   * The request's log context once built, or {@link LOG_CONTEXT_CLEARED}
   * once set to `undefined`; see {@link logContext}.
   */
  private _logContext: Record<string, unknown> | undefined;
  /** The method and route path the request log holds the request under; see {@link holdHttpLog}. */
  private _logEntry: HttpLogEntry | undefined;
  /** When the request log started timing the request, in epoch milliseconds; see {@link holdHttpLog}. */
  private _logStart: number | undefined;
  /** The fields few requests use, built on the first write of one. */
  protected [COLD]: ColdState | undefined;
  /** {@link SIGNAL_READ}, {@link FOLLOWING}, {@link STOPPED}, {@link TIMED_OUT} and {@link BODY_LENGTH_CHECKED}. */
  protected [FLAGS]: number;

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
    this[SERVED] = served;
    this._deferred = undefined;
    this._body = undefined;
    this._queryParams = undefined;
    this._cachedQuery = undefined;
    this._logContext = undefined;
    this._logEntry = undefined;
    this._logStart = undefined;
    this[COLD] = undefined;
    this[FLAGS] = 0;
  }

  /** The request's cold fields, built on first use: the request's own, for a derived context too. */
  protected static coldOf(ctx: HttpContext): ColdState {
    const owner = requestOf(ctx);
    let cold = owner[COLD];
    if (cold === undefined) {
      cold = new ColdState();
      owner[COLD] = cold;
    }
    return cold;
  }

  /** Whether this is the request's own context, not one derived from it with `Object.create`. */
  private static isRequest(ctx: HttpContext): boolean {
    return Object.hasOwn(ctx, COLD);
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

  /** Whether the server that serves the request rewrites requests. */
  get hasRewrites(): boolean {
    return this[SERVED]?.rewrites === true;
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
  private static slotOf<K extends keyof OwnSlots>(ctx: HttpContext, key: K): OwnSlots[K] {
    const own = (ctx as OwnSlots)[key];
    return own !== undefined ? own : (ctx[COLD]?.[key] as OwnSlots[K]);
  }

  /** Sets an accessor slot: on the request's cold fields, or as a derived context's own. */
  private static setSlot<K extends keyof OwnSlots>(ctx: HttpContext, key: K, value: OwnSlots[K]): void {
    if (HttpContext.isRequest(ctx)) {
      (HttpContext.coldOf(ctx) as OwnSlots)[key] = value;
    } else {
      (ctx as OwnSlots)[key] = value;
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
      owner._body = parseBody(owner);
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
    this._body = parseBody(this, check);
    return true;
  }

  get secured(): () => boolean {
    let secured = HttpContext.slotOf(this, '_secured');
    if (secured === undefined) {
      const owner = requestOf(this);
      secured = () => owner.scanner().secured;
      HttpContext.coldOf(owner)._secured = secured;
    }
    return secured;
  }

  set secured(secured: () => boolean) {
    HttpContext.setSlot(this, '_secured', secured);
  }

  /**
   * What `ctx.secured()` answers, without building the accessor while no one
   * read nor replaced it: the request's own scanner answers, as the accessor
   * would. A context of another kind, or one whose accessor exists, is asked.
   */
  static securedOf(ctx: HttpRequestContext): boolean {
    if (ctx instanceof HttpContext && HttpContext.slotOf(ctx, '_secured') === undefined) {
      const owner = requestOf(ctx);
      return owner._scanner === undefined ? securedRequest(owner.url, owner) : owner._scanner.secured;
    }
    return ctx.secured();
  }

  get host(): () => string {
    let host = HttpContext.slotOf(this, '_host');
    if (host === undefined) {
      const owner = requestOf(this);
      host = () => owner.scanner().host;
      HttpContext.coldOf(owner)._host = host;
    }
    return host;
  }

  set host(host: () => string) {
    HttpContext.setSlot(this, '_host', host);
  }

  get domain(): () => string {
    let domain = HttpContext.slotOf(this, '_domain');
    if (domain === undefined) {
      const owner = requestOf(this);
      domain = () => owner.scanner().domain;
      HttpContext.coldOf(owner)._domain = domain;
    }
    return domain;
  }

  set domain(domain: () => string) {
    HttpContext.setSlot(this, '_domain', domain);
  }

  get path(): () => string {
    let path = HttpContext.slotOf(this, '_path');
    if (path === undefined) {
      const owner = requestOf(this);
      path = () => owner.scanner().path;
      HttpContext.coldOf(owner)._path = path;
    }
    return path;
  }

  set path(path: () => string) {
    HttpContext.setSlot(this, '_path', path);
  }

  get query(): () => string {
    let query = HttpContext.slotOf(this, '_query');
    if (query === undefined) {
      const owner = requestOf(this);
      query = () => owner.scanner().query;
      HttpContext.coldOf(owner)._query = query;
    }
    return query;
  }

  set query(query: () => string) {
    HttpContext.setSlot(this, '_query', query);
  }

  /** The request's signal, built on first read: its builder's, its lifetime's, or its client's. */
  get signal(): AbortSignal {
    const owner = requestOf(this);
    const cold = owner[COLD];
    if (cold?._signal !== undefined) return cold._signal;
    let signal: AbortSignal;
    if (cold?._signalSource !== undefined) {
      signal = cold._signalSource();
    } else if (cold?._lifetime !== undefined) {
      signal = cold._lifetime.signal();
    } else if (owner[SERVED]?.deadlines !== undefined) {
      signal = HttpContext.lifetimeSignal(owner);
    } else {
      signal = owner.req.signal;
    }
    const written = HttpContext.coldOf(owner);
    written._signal = signal;
    written._signalSource = undefined;
    return signal;
  }

  set signal(signal: AbortSignal) {
    if (!HttpContext.isRequest(this)) {
      defineOwn(this, 'signal', signal);
      return;
    }
    const cold = HttpContext.coldOf(this);
    cold._signal = signal;
    cold._signalSource = undefined;
  }

  /**
   * Ends the request now: its signal aborts, as it would at the timeout. Only
   * a request with a deadline has one; the function is built on first read.
   */
  get __endRequest(): (() => void) | undefined {
    const cold = this[COLD];
    if (cold?._endRequest !== undefined) return cold._endRequest;
    const owner = requestOf(this);
    let endRequest: (() => void) | undefined;
    const lifetime = cold?._lifetime;
    if (lifetime !== undefined) {
      endRequest = () => lifetime.stop();
    } else if (owner[SERVED]?.deadlines !== undefined) {
      endRequest = () => HttpContext.stop(owner);
    }
    if (endRequest !== undefined) HttpContext.coldOf(owner)._endRequest = endRequest;
    return endRequest;
  }

  set __endRequest(endRequest: (() => void) | undefined) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this)._endRequest = endRequest;
    else defineOwn(this, '__endRequest', endRequest);
  }

  /**
   * The raw Authorization header, captured for downstream service-to-service
   * forwarding. Read from the request on first use: most requests never
   * forward it. Header names are case-insensitive: one lookup finds either spelling.
   */
  get __authorizationHeader(): string | undefined {
    const cold = this[COLD];
    if (cold === undefined || cold._authorization === null) {
      const authorization = this.headers.get('Authorization') ?? undefined;
      HttpContext.coldOf(this)._authorization = authorization;
      return authorization;
    }
    return cold._authorization;
  }

  set __authorizationHeader(authorization: string | undefined) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this)._authorization = authorization;
    else defineOwn(this, '__authorizationHeader', authorization);
  }

  /** Aborts when the server drains: a long stream ends on it. Set by the HTTP plugin on every request it serves. */
  get __drain(): AbortSignal | undefined {
    const cold = this[COLD];
    return cold?._drainSet === true ? cold.__drain : this[SERVED]?.drain;
  }

  set __drain(drain: AbortSignal | undefined) {
    if (HttpContext.isRequest(this)) {
      const cold = HttpContext.coldOf(this);
      cold.__drain = drain;
      cold._drainSet = true;
    } else {
      defineOwn(this, '__drain', drain);
    }
  }

  /**
   * The request's W3C trace id (telemetry/request-logs): the one it took at
   * entry, which its traceresponse header carries, unless code set another.
   */
  get traceId(): string | undefined {
    return this[COLD]?.traceId ?? traceIdsOf(this.req, this._headers).traceId;
  }

  set traceId(id: string | undefined) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this).traceId = id;
    else defineOwn(this, 'traceId', id);
  }

  /** The request's W3C span id, the one it took at entry. */
  get spanId(): string {
    return traceIdsOf(this.req, this._headers).spanId;
  }

  get requestId(): string | undefined {
    return this[COLD]?.requestId;
  }

  set requestId(id: string | undefined) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this).requestId = id;
    else defineOwn(this, 'requestId', id);
  }

  get __requestError(): unknown {
    return this[COLD]?.__requestError;
  }

  set __requestError(error: unknown) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this).__requestError = error;
    else defineOwn(this, '__requestError', error);
  }

  get __requestErrorLogged(): boolean {
    return this[COLD]?.__requestErrorLogged ?? false;
  }

  set __requestErrorLogged(logged: boolean) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this).__requestErrorLogged = logged;
    else defineOwn(this, '__requestErrorLogged', logged);
  }

  get __callbacks(): ((r: HttpResponse) => HttpResponse)[] | undefined {
    return this[COLD]?.__callbacks;
  }

  set __callbacks(callbacks: ((r: HttpResponse) => HttpResponse)[] | undefined) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this).__callbacks = callbacks;
    else defineOwn(this, '__callbacks', callbacks);
  }

  /** Set by a route that answers an `HttpException` with a body of its own. */
  get __httpExceptionBody(): { exception: unknown; body: unknown; status?: number } | undefined {
    return this[COLD]?.__httpExceptionBody;
  }

  set __httpExceptionBody(body: { exception: unknown; body: unknown; status?: number } | undefined) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this).__httpExceptionBody = body;
    else defineOwn(this, '__httpExceptionBody', body);
  }

  /** See `HttpRequestContextInternal.__bodyRefusal`. */
  get __bodyRefusal(): HttpException | undefined {
    return this[COLD]?.__bodyRefusal;
  }

  set __bodyRefusal(refusal: HttpException | undefined) {
    if (HttpContext.isRequest(this)) HttpContext.coldOf(this).__bodyRefusal = refusal;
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
    const logContext = owner._logContext;
    if (logContext === undefined) {
      const entry = owner._logEntry;
      if (entry === undefined) return undefined;
      const built = { http: { method: entry.method, routePath: entry.routePath } };
      owner._logContext = built;
      return built;
    }
    return logContext === LOG_CONTEXT_CLEARED ? undefined : logContext;
  }

  set logContext(logContext: Record<string, unknown> | undefined) {
    // Set to `undefined`, it stays so: the deferred field is not built any more.
    this._logContext = logContext ?? LOG_CONTEXT_CLEARED;
  }

  /** See {@link holdHttpLog}. */
  holdHttpLog(entry: HttpLogEntry, start: number): number {
    const owner = ownerOf(this);
    // Cleared before the request log entered: it defers its field again, as on a request that set none.
    if (owner._logContext === LOG_CONTEXT_CLEARED) owner._logContext = undefined;
    const deferred = owner._logContext === undefined;
    if (owner._logStart !== undefined) {
      // A request log outside this one holds the request: this one writes its field now, as a deferral would build it.
      if (!deferred) return 0;
      owner._logContext = { http: { method: entry.method, routePath: entry.routePath } };
      return HTTP_LOG_WRITTEN;
    }
    owner._logEntry = entry;
    owner._logStart = start;
    return deferred ? HTTP_LOG_HELD | HTTP_LOG_WRITTEN : HTTP_LOG_HELD;
  }

  /** See {@link heldHttpLog}. */
  heldHttpLog(): HttpLogHold | undefined {
    const owner = ownerOf(this);
    const entry = owner._logEntry;
    const start = owner._logStart;
    if (entry === undefined || start === undefined) return undefined;
    return { method: entry.method, routePath: entry.routePath, start };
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
      // exception: a request that deferred work: its run, and the function that closes its scope, are built for it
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
    if (this[SERVED]?.containerContext === containerContext) return;
    HttpContext.coldOf(this)._scopeContainerContext = containerContext;
  }

  /**
   * Returns the per-request DI scope, creating it on first use. Requests whose
   * handler and middleware never resolve a dependency never pay for a scope;
   * when no provider is registered as scoped, every request shares one scope,
   * which the request holds no slot for and never closes.
   * Returns `undefined` when no DI context is attached (no registrations).
   */
  resolveScope(): ScopeContext | undefined {
    // A derived context (deferred work, a client call's scope) shares the
    // scope of the nearest context that holds one: the request's, or a
    // late deferred run's own.
    const holder = scopeHolderOf(this);
    if (holder !== this) return holder.resolveScope();
    let scope = HttpContext.scopeSlot(this);
    if (scope === undefined) {
      const owner = requestOf(this);
      const containerContext = owner[COLD]?._scopeContainerContext ?? owner[SERVED]?.containerContext;
      if (containerContext === undefined) return undefined;
      scope = containerContext.unitScopeSync();
      // No provider is scoped: every request shares one scope, which nothing closes, and keeps no slot for it.
      if (scope.shared === true) return scope.scope;
      if (Object.hasOwn(this, '_scope')) (this as OwnSlots)._scope = scope;
      else HttpContext.coldOf(this)._scope = scope;
    }
    return scope.scope;
  }

  /** The DI scope this context holds: its own, for a late deferred run, else the request's. */
  private static scopeSlot(ctx: HttpContext): DetachedScope | undefined {
    return Object.hasOwn(ctx, '_scope') ? (ctx as OwnSlots)._scope : ctx[COLD]?._scope;
  }

  /** Disposes the request scope if (and only if) it was materialised. */
  closeScope(): Promise<void> | void {
    const scope = HttpContext.scopeSlot(this);
    if (scope !== undefined) {
      return scope.close();
    }
  }

  // The request's abort hooks. A request of a run no plugin follows holds its
  // listeners itself and listens to its client's signal once one is added; a
  // FollowedHttpContext follows its client through the shared client sweep.
  // Every member lives under a symbol or as a static: the context's string
  // keys are the handler's.

  /**
   * Whether the request ended: it stopped, or its client left, as the sweep
   * or the listener on its signal saw. It does not build `req.signal` to
   * look: a client that left before a statement is seen by the
   * {@link clientSweep} within one interval once the statement holds a listener.
   */
  [REQUEST_ABORTED](): boolean {
    const flags = this[FLAGS];
    return (flags & STOPPED) !== 0 || ((flags & SIGNAL_READ) !== 0 && this.req.signal.aborted);
  }

  /**
   * Calls `listener` once, when the request ends: at once when its client
   * leaves, or in a microtask when the client already left.
   */
  [REQUEST_ON_ABORT](listener: () => void): void {
    const cold = HttpContext.coldOf(this);
    if (cold._abortListeners === undefined) cold._abortListeners = new Set();
    cold._abortListeners.add(listener);
    if ((this[FLAGS] & FOLLOWING) === 0) {
      try {
        this[CLIENT_FOLLOW]();
      } catch (error) {
        // The listener stays held: a later one tries again.
        useLogger().warn('Request abort listener not added to the client signal', error);
      }
    }
    if (this.req.signal.aborted) queueMicrotask(() => HttpContext.abortListeners(this));
  }

  [REQUEST_OFF_ABORT](listener: () => void): void {
    this[COLD]?._abortListeners?.delete(listener);
  }

  /** Whether the client left, read for the {@link clientSweep} without a listener. */
  [CLIENT_LEFT](): boolean {
    this[FLAGS] |= SIGNAL_READ;
    return this.req.signal.aborted;
  }

  /**
   * The request held its listeners until its second sweep tick: one listener
   * on the client's signal for every later one. A listener that could not be
   * added leaves the request to the sweep for its next statement.
   */
  [CLIENT_FOLLOW](): void {
    this[FLAGS] |= SIGNAL_READ;
    this.req.signal.addEventListener('abort', this, { once: true });
    this[FLAGS] |= FOLLOWING;
  }

  /** The sweep saw the client leave. */
  [CLIENT_GONE](): void {
    HttpContext.abortListeners(this);
  }

  /**
   * The client left: the context is the listener on its client's signal, an
   * EventListener object. `handleEvent` is the one name the context reserves
   * for the framework; see `HttpRequestContext`.
   */
  handleEvent(): void {
    HttpContext.abortListeners(this);
  }

  /** Calls every abort listener the request holds, once: the request ended. */
  protected static abortListeners(ctx: HttpContext): void {
    if (ctx instanceof FollowedHttpContext) {
      clientSweep.remove(ctx);
      const one = ctx[ABORT_LISTENER];
      ctx[ABORT_LISTENER] = undefined;
      if (one !== undefined) {
        callAbortListener(one);
      }
    }
    const listeners = ctx[COLD]?._abortListeners;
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
  static timedOut(ctx: HttpContext): boolean {
    return (ctx[FLAGS] & TIMED_OUT) !== 0;
  }

  /**
   * One controller aborts with the first of the two reasons: the request
   * stopped, or its client left. Every context of the request (a derived one
   * reads it again) shares it, so the timeout aborts them all.
   */
  private static lifetimeSignal(ctx: HttpContext): AbortSignal {
    const cold = HttpContext.coldOf(ctx);
    if (cold._controller !== undefined) return cold._controller.signal;
    ctx[FLAGS] |= SIGNAL_READ;
    const controller = new LinkedAbortController(ctx.req.signal);
    cold._controller = controller;
    if (cold._stopReason !== undefined) {
      controller.abort(cold._stopReason);
    } else {
      controller.follow();
    }
    return controller.signal;
  }

  /** Ends the request now: its signal aborts with a `TimeoutError`, and its abort listeners are called. */
  protected static stop(ctx: HttpContext): void {
    if ((ctx[FLAGS] & STOPPED) !== 0) return;
    ctx[FLAGS] |= STOPPED;
    const cold = HttpContext.coldOf(ctx);
    cold._stopReason = new DOMException('Request Timeout', 'TimeoutError');
    cold._controller?.abort(cold._stopReason);
    HttpContext.abortListeners(ctx);
  }

  /**
   * The request answered: its deadline bounded it until its response. A
   * stream or a background task that runs on after it is no longer held to
   * it. A request that never built its signal does not read req.signal here:
   * requestEnded() reads the signal, which still sees the client leave.
   */
  static release(ctx: HttpContext): void {
    if ((ctx[FLAGS] & (TIMED_OUT | STOPPED)) === 0 && !ctx[COLD]?._controller?.signal.aborted) {
      ctx.deadlineAt = undefined;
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

/**
 * The context of a request of a run some plugin follows (it declared
 * {@link RequestFollower.followsRequests}), or of a run with a deadline: also
 * the request's entry on the shared client sweep, so a short statement that
 * holds an abort listener adds no listener on its client's signal.
 */
class FollowedHttpContext extends HttpContext implements SweptClient {
  [SWEEP_PREV]: SweptClient | undefined;
  [SWEEP_NEXT]: SweptClient | undefined;
  [SWEEP_TICK]: number;
  /**
   * The abort listener while the request holds one alone: the common case, a
   * request whose queries run one at a time, needs no set.
   */
  [ABORT_LISTENER]: (() => void) | undefined;

  constructor(
    req: Request,
    method: HttpMethod | undefined,
    url: string | undefined,
    server: Server | undefined,
    maxBodySizeBytes: number | undefined,
    served: ServedBy | undefined,
  ) {
    super(req, method, url, server, maxBodySizeBytes, served);
    this[SWEEP_PREV] = undefined;
    this[SWEEP_NEXT] = undefined;
    this[SWEEP_TICK] = NOT_SWEPT;
    this[ABORT_LISTENER] = undefined;
  }

  /**
   * Calls `listener` once, when the request ends. On the client leaving:
   * within one interval of the shared {@link clientSweep} (later while the
   * event loop is saturated) while the request is on the sweep, which it
   * leaves once it held its listeners for one to two intervals; at once
   * afterwards.
   */
  override [REQUEST_ON_ABORT](listener: () => void): void {
    // A short statement ends before its second sweep tick: no listener on the
    // client's signal, which costs Bun about 2.5 us a request.
    if ((this[FLAGS] & FOLLOWING) === 0) clientSweep.add(this);
    const listeners = this[COLD]?._abortListeners;
    if (listeners !== undefined) {
      listeners.add(listener);
    } else if (this[ABORT_LISTENER] === undefined) {
      this[ABORT_LISTENER] = listener;
    } else {
      HttpContext.coldOf(this)._abortListeners = new Set([this[ABORT_LISTENER], listener]);
      this[ABORT_LISTENER] = undefined;
    }
  }

  override [REQUEST_OFF_ABORT](listener: () => void): void {
    const listeners = this[COLD]?._abortListeners;
    if (this[ABORT_LISTENER] === listener) {
      this[ABORT_LISTENER] = undefined;
    } else {
      listeners?.delete(listener);
    }
    if (
      this[SWEEP_TICK] !== NOT_SWEPT &&
      this[ABORT_LISTENER] === undefined &&
      (listeners === undefined || listeners.size === 0)
    ) {
      clientSweep.remove(this);
    }
  }
}

/**
 * The context of a request of a run with a deadline: also the request's
 * lifetime, its entry in the shared deadline queue, and the answer that the
 * response or the 408 settles first.
 */
class DeadlinedHttpContext extends FollowedHttpContext implements RequestDeadline {
  [DEADLINE_AT]: number;
  [DEADLINE_PREV]: RequestDeadline | undefined;
  [DEADLINE_NEXT]: RequestDeadline | undefined;
  [DEADLINE_QUEUED]: boolean;
  /** The resolving functions of the promise the request answers through, from {@link DeadlinedHttpContext.start}. */
  [RESOLVE]: ((response: Response) => void) | undefined;
  [REJECT]: ((reason: unknown) => void) | undefined;

  constructor(
    req: Request,
    method: HttpMethod | undefined,
    url: string | undefined,
    server: Server | undefined,
    maxBodySizeBytes: number | undefined,
    served: ServedBy | undefined,
  ) {
    super(req, method, url, server, maxBodySizeBytes, served);
    this[DEADLINE_AT] = 0;
    this[DEADLINE_PREV] = undefined;
    this[DEADLINE_NEXT] = undefined;
    this[DEADLINE_QUEUED] = false;
    this[RESOLVE] = undefined;
    this[REJECT] = undefined;
  }

  /** The deadline came first: the request stops and answers 408. */
  [DEADLINE_EXPIRE](): void {
    this[FLAGS] |= TIMED_OUT;
    HttpContext.stop(this);
    this[RESOLVE]?.((this[SERVED] as ServedBy).timeoutAnswer(this as unknown as HttpRequestContextInternal));
  }

  /**
   * Queues the request on its deadline and gives the promise that answers it:
   * with the response {@link settle} hands it, or with the 408 the shared
   * deadline sweeper sends first. `arrivedAt` is when the request arrived, on
   * the `performance.now()` clock; now by default.
   */
  static start(ctx: DeadlinedHttpContext, arrivedAt?: number): Promise<Response> {
    const promise = new Promise<Response>(captureResolvers);
    ctx[RESOLVE] = capturedResolve;
    ctx[REJECT] = capturedReject;
    capturedResolve = undefined;
    capturedReject = undefined;
    ((ctx[SERVED] as ServedBy).deadlines as RequestDeadlines).enqueue(ctx, arrivedAt);
    return promise;
  }

  /** Answers with what `answer` makes of the chain's outcome, unless the deadline answered first. */
  static settle<T>(ctx: DeadlinedHttpContext, answer: (outcome: T) => Response | Promise<Response>, outcome: T): void {
    try {
      DeadlinedHttpContext.respond(ctx, answer(outcome));
    } catch (error) {
      DeadlinedHttpContext.fail(ctx, error);
    }
  }

  /**
   * Answers with the response `finish` makes of the chain's answer for this
   * request, unless the deadline answered first: as {@link settle} does, with
   * no function of its own for the outcome.
   */
  static finish(
    ctx: DeadlinedHttpContext,
    finish: (
      context: HttpRequestContextInternal,
      res: HttpResponse | Response | undefined,
    ) => Response | Promise<Response>,
    res: HttpResponse | Response | undefined,
  ): void {
    try {
      DeadlinedHttpContext.respond(ctx, finish(ctx as unknown as HttpRequestContextInternal, res));
    } catch (error) {
      DeadlinedHttpContext.fail(ctx, error);
    }
  }

  /** {@link finish} for the chain's failure: answers with what `fail` makes of `error` for this request. */
  static finishFailed(
    ctx: DeadlinedHttpContext,
    fail: (context: HttpRequestContextInternal, error: unknown) => Response | Promise<Response>,
    error: unknown,
  ): void {
    try {
      DeadlinedHttpContext.respond(ctx, fail(ctx as unknown as HttpRequestContextInternal, error));
    } catch (thrown) {
      DeadlinedHttpContext.fail(ctx, thrown);
    }
  }

  private static respond(ctx: DeadlinedHttpContext, response: Response | Promise<Response>): void {
    if (response instanceof Promise) {
      // exception: a Response that waits (a request that deferred work, an error): its continuations carry the request
      response.then(
        (answered) => DeadlinedHttpContext.respond(ctx, answered),
        (error: unknown) => DeadlinedHttpContext.fail(ctx, error),
      );
      return;
    }
    // A request is held on its deadline only when its server has deadlines: the queue exists.
    ((ctx[SERVED] as ServedBy).deadlines as RequestDeadlines).remove(ctx);
    HttpContext.release(ctx);
    ctx[RESOLVE]?.(response);
  }

  private static fail(ctx: DeadlinedHttpContext, error: unknown): void {
    ((ctx[SERVED] as ServedBy).deadlines as RequestDeadlines).remove(ctx);
    ctx[REJECT]?.(error);
  }
}

/** Whether `proto` is the prototype of one of the request context classes, not a request's own context. */
function isContextPrototype(proto: object): boolean {
  return (
    proto === HttpContext.prototype ||
    proto === FollowedHttpContext.prototype ||
    proto === DeadlinedHttpContext.prototype ||
    SHADOW_PROTOTYPES.has(proto)
  );
}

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
 * abort hooks and, on a run with deadlines, its lifetime. Call the lifetime
 * functions below (`startServed`, `settleServed`, `finishServed`,
 * `failServed`) only behind a deadline check.
 */
export type ServedContext = HttpRequestContextInternal;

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
  if (served.deadlines !== undefined) {
    return new DeadlinedHttpContext(req, method, url, server, maxBodySizeBytes, served) as unknown as ServedContext;
  }
  if (served.followed) {
    return new FollowedHttpContext(req, method, url, server, maxBodySizeBytes, served) as unknown as ServedContext;
  }
  return new HttpContext(req, method, url, server, maxBodySizeBytes, served) as unknown as ServedContext;
}

/**
 * What a compiled route fixes at start, for the contexts of its requests:
 * each value is the same for every request of the route.
 */
export interface RouteContextConstants {
  readonly method: HttpMethod;
  readonly route: string;
  readonly statusCode: number | undefined;
  readonly matched: HandlerResult<RouteHandler<HttpRequestContext>>[];
  readonly firstPartyErrors: boolean | undefined;
  readonly dispatcher: HttpRequestContextInternal['__dispatcher'];
  readonly maxBodySizeBytes: number | undefined;
}

/** Builds the context of one request of a route, in the shape of the generated routes' contexts. */
export type RouteContextFactory = (
  req: Request,
  server: Server | undefined,
  params: Record<string, string> | undefined,
) => ServedContext;

/*
 * The constructors of the generated routes' contexts, one per server, of
 * one context class, and so one shape per class, whatever the route: the
 * code every route shares (the context's getters, the dispatcher, the forms)
 * sees as few shapes as on a compiled route. JavaScriptCore sizes an object
 * by the fields its constructor writes. Each constructor writes the route's
 * constants and the fields every request writes, in one pass, with no field
 * written twice; a field a request may never write (its query, its body,
 * its user, the route of its log context) is not one of them, and is added
 * on its first write; the run that serves the request is read from the
 * prototype. Its prototype is one per server, built at start, under the
 * class's own: a generated route's context is the same class of object as a
 * compiled route's.
 */

/** The fields a generated route's context writes on each request; the others are added on their first write. */
interface RouteContextFields {
  req: Request;
  server: Server | undefined;
  method: HttpMethod;
  _url: string | undefined;
  _headers: Headers | undefined;
  _scanner: UrlScanner | undefined;
  route: string;
  params: Record<string, string>;
  statusCode: number | undefined;
  __matchedHandlers: HandlerResult<RouteHandler<HttpRequestContext>>[];
  __firstPartyErrors: boolean | undefined;
  __dispatcher: HttpRequestContextInternal['__dispatcher'];
  __maxBodySizeBytes: number | undefined;
  [REQUEST_ABORT_HOOKS]: unknown;
  _deferred: unknown;
  _logContext: Record<string, unknown> | undefined;
  [COLD]: ColdState | undefined;
  [FLAGS]: number;
}

interface FollowedRouteContextFields extends RouteContextFields {
  [SWEEP_PREV]: SweptClient | undefined;
  [SWEEP_NEXT]: SweptClient | undefined;
  [SWEEP_TICK]: number;
  [ABORT_LISTENER]: (() => void) | undefined;
}

interface DeadlinedRouteContextFields extends FollowedRouteContextFields {
  deadlineAt: number;
  [DEADLINE_AT]: number;
  [DEADLINE_PREV]: RequestDeadline | undefined;
  [DEADLINE_NEXT]: RequestDeadline | undefined;
  [DEADLINE_QUEUED]: boolean;
  [RESOLVE]: ((response: Response) => void) | undefined;
  [REJECT]: ((reason: unknown) => void) | undefined;
}

type RouteContextConstructor = new (
  req: Request,
  server: Server | undefined,
  params: Record<string, string>,
  route: RouteContextConstants,
) => ServedContext;

/** The fields a generated route's context adds on their first write, `undefined` until then. */
const FIRST_WRITE_FIELDS = ['user', 'deadlineAt', '_body', '_queryParams', '_cachedQuery', '_logEntry', '_logStart'];

/** Generated route contexts' prototypes: each a context prototype, not a request's own context. */
const SHADOW_PROTOTYPES = new WeakSet<object>();

/**
 * The prototype of one server's generated route contexts of a class: the
 * class's own, under the fields a request adds on their first write, as
 * `undefined`, so that a read before it stops there, as on a compiled
 * route's context, and never reaches `Object.prototype`; and under the run
 * that serves every request of the server, which no request writes. One per
 * server and class, built at start, and held weakly: a stopped server's run
 * goes with its routes.
 */
function shadowPrototype(base: object, served: ServedBy): object {
  const shadow = Object.create(base) as Record<PropertyKey, unknown>;
  for (const field of FIRST_WRITE_FIELDS) shadow[field] = undefined;
  shadow[SERVED] = served;
  SHADOW_PROTOTYPES.add(shadow);
  return shadow;
}

/**
 * The constructor of one server's generated route contexts, built at start:
 * one per server, whatever the route, so the code every route shares sees
 * one shape per class. Each call builds functions of the same code, under
 * the server's own prototype: a process that serves several servers gives
 * the shared code one shape per server and class.
 */
function routeContextConstructor(served: ServedBy): RouteContextConstructor {
  if (served.deadlines !== undefined) {
    const { timeoutMs } = served.deadlines;
    /** A generated route's {@link DeadlinedHttpContext}. */
    function DeadlinedRouteHttpContext(
      this: DeadlinedRouteContextFields,
      req: Request,
      server: Server | undefined,
      params: Record<string, string>,
      route: RouteContextConstants,
    ): void {
      this.req = req;
      this.server = server;
      this.method = route.method;
      this._url = undefined;
      this._headers = undefined;
      this._scanner = undefined;
      this.route = route.route;
      this.params = params;
      this.statusCode = route.statusCode;
      this.__matchedHandlers = route.matched;
      this.__firstPartyErrors = route.firstPartyErrors;
      this.__dispatcher = route.dispatcher;
      this.__maxBodySizeBytes = route.maxBodySizeBytes;
      this[REQUEST_ABORT_HOOKS] = this;
      this._deferred = undefined;
      this._logContext = undefined;
      this[COLD] = undefined;
      this[FLAGS] = 0;
      this[SWEEP_PREV] = undefined;
      this[SWEEP_NEXT] = undefined;
      this[SWEEP_TICK] = NOT_SWEPT;
      this[ABORT_LISTENER] = undefined;
      this.deadlineAt = Date.now() + timeoutMs;
      // The request's arrival, on the `performance.now()` clock, until it is queued on its deadline.
      this[DEADLINE_AT] = performance.now();
      this[DEADLINE_PREV] = undefined;
      this[DEADLINE_NEXT] = undefined;
      this[DEADLINE_QUEUED] = false;
      this[RESOLVE] = undefined;
      this[REJECT] = undefined;
    }
    DeadlinedRouteHttpContext.prototype = shadowPrototype(DeadlinedHttpContext.prototype, served);
    return DeadlinedRouteHttpContext as unknown as RouteContextConstructor;
  }
  if (served.followed) {
    /** A generated route's {@link FollowedHttpContext}. */
    function FollowedRouteHttpContext(
      this: FollowedRouteContextFields,
      req: Request,
      server: Server | undefined,
      params: Record<string, string>,
      route: RouteContextConstants,
    ): void {
      this.req = req;
      this.server = server;
      this.method = route.method;
      this._url = undefined;
      this._headers = undefined;
      this._scanner = undefined;
      this.route = route.route;
      this.params = params;
      this.statusCode = route.statusCode;
      this.__matchedHandlers = route.matched;
      this.__firstPartyErrors = route.firstPartyErrors;
      this.__dispatcher = route.dispatcher;
      this.__maxBodySizeBytes = route.maxBodySizeBytes;
      this[REQUEST_ABORT_HOOKS] = this;
      this._deferred = undefined;
      this._logContext = undefined;
      this[COLD] = undefined;
      this[FLAGS] = 0;
      this[SWEEP_PREV] = undefined;
      this[SWEEP_NEXT] = undefined;
      this[SWEEP_TICK] = NOT_SWEPT;
      this[ABORT_LISTENER] = undefined;
    }
    FollowedRouteHttpContext.prototype = shadowPrototype(FollowedHttpContext.prototype, served);
    return FollowedRouteHttpContext as unknown as RouteContextConstructor;
  }
  /** A generated route's {@link HttpContext}. */
  function RouteHttpContext(
    this: RouteContextFields,
    req: Request,
    server: Server | undefined,
    params: Record<string, string>,
    route: RouteContextConstants,
  ): void {
    this.req = req;
    this.server = server;
    this.method = route.method;
    this._url = undefined;
    this._headers = undefined;
    this._scanner = undefined;
    this.route = route.route;
    this.params = params;
    this.statusCode = route.statusCode;
    this.__matchedHandlers = route.matched;
    this.__firstPartyErrors = route.firstPartyErrors;
    this.__dispatcher = route.dispatcher;
    this.__maxBodySizeBytes = route.maxBodySizeBytes;
    this[REQUEST_ABORT_HOOKS] = this;
    this._deferred = undefined;
    this._logContext = undefined;
    this[COLD] = undefined;
    this[FLAGS] = 0;
  }
  RouteHttpContext.prototype = shadowPrototype(HttpContext.prototype, served);
  return RouteHttpContext as unknown as RouteContextConstructor;
}

/** The constructor of each server's generated route contexts. */
const routeContextConstructors = new WeakMap<ServedBy, RouteContextConstructor>();

/**
 * The factory of the contexts of one route a server serves, built at start:
 * the same context, protections and answers as {@link serveContext} gives a
 * compiled route, its route's constants written with its other fields, in
 * one pass. Its query, its body, its user and the route of its log context
 * are added the first time something writes them.
 */
export function routeContextFactory(served: ServedBy, constants: RouteContextConstants): RouteContextFactory {
  let Context = routeContextConstructors.get(served);
  if (Context === undefined) {
    Context = routeContextConstructor(served);
    routeContextConstructors.set(served, Context);
  }
  const Built = Context;
  return (req, server, params) => new Built(req, server, params === undefined ? NO_PARAMS : params, constants);
}

/** Whether the deadline answered the request `ctx` serves with a 408. */
export function requestTimedOut(ctx: HttpRequestContext): boolean {
  return ctx instanceof HttpContext && HttpContext.timedOut(ctx);
}

/** The request answered: its deadline no longer bounds what runs on after it. */
export function releaseServed(ctx: ServedContext): void {
  HttpContext.release(ctx as unknown as HttpContext);
}

/** Queues a served request on its deadline; the promise answers with the response or the 408. */
export function startServed(ctx: ServedContext, arrivedAt?: number): Promise<Response> {
  return DeadlinedHttpContext.start(ctx as unknown as DeadlinedHttpContext, arrivedAt);
}

/**
 * Queues a generated route's request on its deadline, counted from its
 * arrival, which its context recorded; the promise answers with the response
 * or the 408.
 */
export function holdRouteServed(ctx: ServedContext): Promise<Response> {
  const deadlined = ctx as unknown as DeadlinedHttpContext;
  return DeadlinedHttpContext.start(deadlined, deadlined[DEADLINE_AT]);
}

/** Whether a generated route's request is already queued on its deadline, by {@link holdRouteServed}. */
export function routeServedHeld(ctx: ServedContext): boolean {
  return (ctx as unknown as DeadlinedHttpContext)[RESOLVE] !== undefined;
}

/** When a generated route's request arrived, on the `performance.now()` clock, as its context recorded it. */
export function routeServedArrival(ctx: ServedContext): number {
  return (ctx as unknown as DeadlinedHttpContext)[DEADLINE_AT];
}

/** Answers a served request with what `answer` makes of `outcome`, unless its deadline answered first. */
export function settleServed<T>(
  ctx: ServedContext,
  answer: (outcome: T) => Response | Promise<Response>,
  outcome: T,
): void {
  DeadlinedHttpContext.settle(ctx as unknown as DeadlinedHttpContext, answer, outcome);
}

/** Answers a served request with what `finish` makes of `res`, unless its deadline answered first. */
export function finishServed(
  ctx: ServedContext,
  finish: (
    context: HttpRequestContextInternal,
    res: HttpResponse | Response | undefined,
  ) => Response | Promise<Response>,
  res: HttpResponse | Response | undefined,
): void {
  DeadlinedHttpContext.finish(ctx as unknown as DeadlinedHttpContext, finish, res);
}

/** {@link finishServed} for a failure. */
export function failServed(
  ctx: ServedContext,
  fail: (context: HttpRequestContextInternal, error: unknown) => Response | Promise<Response>,
  error: unknown,
): void {
  DeadlinedHttpContext.finishFailed(ctx as unknown as DeadlinedHttpContext, fail, error);
}

/**
 * The abort hooks of a served request under string names, for a caller
 * outside the framework (a test, a tool): it allocates its view on each call.
 * The framework reads the hooks under their `Symbol.for` keys.
 */
export function requestAbortHooks(ctx: HttpRequestContext): RequestLifetime | undefined {
  const hooks = (ctx as unknown as { [REQUEST_ABORT_HOOKS]?: AbortHookProtocol })[REQUEST_ABORT_HOOKS];
  if (hooks === undefined) return undefined;
  return {
    aborted: () => hooks[REQUEST_ABORTED](),
    onAbort: (listener) => hooks[REQUEST_ON_ABORT](listener),
    offAbort: (listener) => hooks[REQUEST_OFF_ABORT](listener),
    signal: () => (ctx as HttpRequestContextInternal).signal as AbortSignal,
    stop: () => (ctx as HttpRequestContextInternal).__endRequest?.(),
  };
}

/** The symbol protocol of hooks a caller of {@link buildHttpContext} gives under string names. */
function hookProtocolOf(hooks: RequestAbortHooks): AbortHookProtocol {
  return {
    [REQUEST_ABORTED]: () => hooks.aborted(),
    [REQUEST_ON_ABORT]: (listener) => hooks.onAbort(listener),
    [REQUEST_OFF_ABORT]: (listener) => hooks.offAbort(listener),
  };
}

export function buildHttpContext<C extends HttpRequestContext>(args: BuildContextArgs): C {
  const ctx = new HttpContext(args.req, args.method, args.url, args.server, args.maxBodySizeBytes, undefined);
  // Without a signal, the first read of `signal` takes the lifetime's or the request's.
  if (args.signal !== undefined || args.lifetime !== undefined) {
    const cold = new ColdState();
    if (typeof args.signal === 'function') cold._signalSource = args.signal;
    else cold._signal = args.signal;
    cold._lifetime = args.lifetime;
    (ctx as unknown as { [COLD]: ColdState })[COLD] = cold;
  }
  const hooks = args.abortHooks ?? args.lifetime;
  ctx[REQUEST_ABORT_HOOKS] = hooks === undefined ? undefined : hookProtocolOf(hooks);
  return ctx as unknown as C;
}

/** Whether the request is secured, as `ctx.secured()` answers; see {@link HttpContext.securedOf}. */
export function requestSecured(ctx: HttpRequestContext): boolean {
  return HttpContext.securedOf(ctx);
}

/** The method and route path a request log writes a request under: one per route and method, shared by its requests. */
export interface HttpLogEntry {
  readonly method: string;
  readonly routePath: string;
}

/** What a request log holds a request under: its {@link HttpLogEntry} and when it started timing it. */
export interface HttpLogHold extends HttpLogEntry {
  readonly start: number;
}

/**
 * Holds `ctx` under the request log's `entry` and `start`, on the request's
 * own fields, so that its `leave` and `fail` need no state of their own, and
 * defers the `{ method, routePath }` http log field of the request until its
 * log context is first read: when a record is written or a field is set.
 * Returns {@link HTTP_LOG_HELD} when it holds it (not when the context is not
 * a pipeline request context, or another request log outside this one holds
 * it), and {@link HTTP_LOG_WRITTEN} when the field is deferred or written;
 * without it, the caller sets the field itself.
 */
export function holdHttpLog(ctx: HttpRequestContext, entry: HttpLogEntry, start: number): number {
  return ctx instanceof HttpContext ? ctx.holdHttpLog(entry, start) : 0;
}

/**
 * What the request log holds `ctx` under, read back by its `leave` and
 * `fail`: the method, the route path and the start it held; `undefined` when
 * it holds nothing there.
 */
export function heldHttpLog(ctx: HttpRequestContext): HttpLogHold | undefined {
  return ctx instanceof HttpContext ? ctx.heldHttpLog() : undefined;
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
    if (proto === null || isContextPrototype(proto)) return ctx;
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
  const copy = {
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
  // The copy outlives the request: it keeps none of the request's links into
  // the shared sweep and deadline queue, nor the request's answer, which would
  // retain a neighbouring request's context.
  const links = copy as unknown as Record<PropertyKey, unknown>;
  // The run that serves the request, which a generated route's context reads from its prototype.
  links[SERVED] = (ctx as unknown as Record<PropertyKey, unknown>)[SERVED];
  links[SWEEP_PREV] = undefined;
  links[SWEEP_NEXT] = undefined;
  links[SWEEP_TICK] = NOT_SWEPT;
  links[DEADLINE_AT] = 0;
  links[DEADLINE_PREV] = undefined;
  links[DEADLINE_NEXT] = undefined;
  links[DEADLINE_QUEUED] = false;
  links[RESOLVE] = undefined;
  links[REJECT] = undefined;
  return copy;
}

/**
 * The context whose DI scope a context uses: itself, or the nearest
 * prototype that holds a scope slot of its own.
 */
function scopeHolderOf(ctx: HttpContext): HttpContext {
  let holder: HttpContext = ctx;
  while (!Object.hasOwn(holder, '_scope')) {
    const proto = Object.getPrototypeOf(holder) as HttpContext | null;
    if (proto === null || isContextPrototype(proto)) return ctx;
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
    if (proto === null || isContextPrototype(proto)) return ctx;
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

/**
 * Attach a DI context to a request so its scope is created lazily on first
 * resolve. The plugin gives its requests the run's DI context through
 * {@link ServedBy}; a context built by {@link buildHttpContext} (tests, callers
 * outside the plugin) takes one here.
 */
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
 * being one of its fields: the record holds the value of a name sent once and
 * the list of values of a repeated one, and a list field reads every value of
 * its name from the form.
 */
export const FORM_DATA = Symbol.for('putnami.request.formData');

/**
 * What `ctx.body()` reads from a form body without a schema: a name sent once
 * maps to its value, a name sent several times to its values, in order.
 */
export type FormBody = Record<string, FormDataEntryValue | FormDataEntryValue[]>;

/** What `check` makes of a read body, `{}` for an empty one; the body itself without a check. */
function checkedBody<T>(body: unknown, check: ((raw: unknown) => unknown) | undefined): T | undefined {
  return (check === undefined ? body : check(body ?? {})) as T | undefined;
}

/**
 * Marks a served request whose `Content-Length` the body bound found within
 * its limit: its `body()` reads without checking the length again. A context
 * of another kind is left as it is, and its `body()` checks the length.
 */
export function markBodyLengthChecked(ctx: HttpRequestContext): void {
  const flagged = ctx as unknown as { [FLAGS]?: number };
  const flags = flagged[FLAGS];
  if (flags !== undefined) flagged[FLAGS] = flags | BODY_LENGTH_CHECKED;
}

const parseBody =
  (owner: HttpContext, check?: (raw: unknown) => unknown) =>
  async <T>(): Promise<T | undefined> => {
    const req = owner.req;
    const maxBodySizeBytes = owner.__maxBodySizeBytes;
    // A limit that is off awaits nothing: the read takes no frame for it. Nor
    // does a length the body bound already found within the limit: the
    // server reads no more than the length the request announced.
    if (bodyLimited(maxBodySizeBytes) && (owner[FLAGS] & BODY_LENGTH_CHECKED) === 0) {
      await ensureBodyWithinLimit(req, maxBodySizeBytes);
    }

    const contentTypeHeader = req.headers.get('Content-Type');
    // The common JSON type is compared as sent: no parameter to split off, no case to fold.
    const contentType =
      contentTypeHeader === 'application/json'
        ? contentTypeHeader
        : (contentTypeHeader?.split(';')[0]?.trim().toLowerCase() ?? '');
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
      const data = {} as FormBody;
      form.forEach((value, key) => {
        // `__proto__` names no field: assigning it would replace the record's prototype.
        if (key === '__proto__') return;
        // A name sent once reads as its value; a repeated one, as every value in
        // order. Only an own field counts as sent: `constructor` is not.
        if (!Object.hasOwn(data, key)) data[key] = value;
        else {
          const held = data[key] as FormDataEntryValue | FormDataEntryValue[];
          if (Array.isArray(held)) held.push(value);
          else data[key] = [held, value];
        }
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
