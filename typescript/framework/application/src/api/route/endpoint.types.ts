import type { Context, ResolvedMap, SchemaDefinition, TagSelector, Token } from '@putnami/runtime';
import type { StandardSchemaV1 } from '@putnami/utils';
import type { HttpRequestContext } from '../../http/http-context.type';
import type { HttpMiddleware } from '../../http/http-middleware.type';
import type { RouteHandler } from '../../http/route.type';
import type { BinaryMeta } from './binary';
import type { ClearCookieOptions, CookieOptions } from './typed-cookies';
import type { EndpointMeta, ResponseDeclarations } from './response-meta';

// ---------------------------------------------------------------------------
// Body content type
// ---------------------------------------------------------------------------

/** Supported content types for request body parsing. */
export type BodyContentType = 'application/json' | 'application/x-www-form-urlencoded' | 'multipart/form-data';

/** Options for `.body()` schema declaration. */
export interface BodyOptions {
  /**
   * Content type for the request body. Defaults to `'application/json'`, or to
   * `'multipart/form-data'` when the schema declares a `File()` field.
   */
  readonly contentType?: BodyContentType;
}

// ---------------------------------------------------------------------------
// EndpointState — single generic carrier for the type-state builder
// ---------------------------------------------------------------------------

export type InjectMap = Record<string, Token | TagSelector>;

/**
 * Compile-time state tracked through fluent calls on `EndpointBuilder`.
 * Each method narrows one slot.
 */
export interface EndpointState {
  params: unknown;
  query: unknown;
  body: unknown;
  headers: unknown;
  /** The cookies `.cookies()` declared, each to the type its schema gives. */
  cookies: unknown;
  returns: unknown;
  bodyStream: boolean;
  returnsStream: boolean;
  /**
   * The endpoint speaks a provider-owned WebSocket wire (a byte stream or a
   * declared subprotocol). Its handler ends the stream by returning, with no
   * terminal value.
   */
  wire: boolean;
  inject: InjectMap | undefined;
  /** The error statuses `.throws()` declared, each to the body its schema types. */
  errors: object;
}

/** Default state — every slot starts unset. */
export interface EndpointInitialState {
  params: undefined;
  query: undefined;
  body: undefined;
  headers: undefined;
  cookies: undefined;
  returns: unknown;
  bodyStream: false;
  returnsStream: false;
  wire: false;
  inject: undefined;
  errors: Record<never, never>;
}

/**
 * The inject map after a further `.inject(M)`: the earlier entries, each
 * replaced by an entry of `M` of the same key, and the entries of `M`.
 */
export type MergeInject<TPrevious, M extends InjectMap> = TPrevious extends InjectMap
  ? Omit<TPrevious, keyof M> & M
  : M;

/** Update a subset of slots in the state, keeping the rest as-is. */
export type EndpointStateUpdate<S extends EndpointState, U extends Partial<EndpointState>> = {
  [K in keyof EndpointState]: K extends keyof U ? U[K] : S[K];
};

// ---------------------------------------------------------------------------
// EndpointDefinition — the object produced by endpoint()
// ---------------------------------------------------------------------------

export const ENDPOINT_MARKER = 'putnami:endpoint' as const;

/** The Standard Schema validators of an endpoint, by the slot that declared them. */
export interface StandardSchemas {
  readonly params?: StandardSchemaV1;
  readonly query?: StandardSchemaV1;
  readonly headers?: StandardSchemaV1;
  readonly cookies?: StandardSchemaV1;
  readonly body?: StandardSchemaV1;
  readonly returns?: StandardSchemaV1;
}

export interface EndpointDefinition {
  readonly __endpoint: typeof ENDPOINT_MARKER;
  readonly handler: RouteHandler;
  /** Build-time-only native DI dependencies used by design discovery. */
  readonly dependencies?: readonly string[];
  /** Build-time-only location of the endpoint declaration. */
  readonly provenance?: { path: string; line?: number; symbol?: string };
  readonly schemas?: {
    readonly params?: SchemaDefinition;
    readonly query?: SchemaDefinition;
    readonly body?: SchemaDefinition;
    /**
     * Content type for the request body. Defaults to `'application/json'`, or to
     * `'multipart/form-data'` when the schema declares a `File()` field.
     */
    readonly bodyContentType?: BodyContentType;
    /** Raw octet request payload: its media type and its byte bound. */
    readonly bodyBinary?: BinaryMeta;
    readonly headers?: SchemaDefinition;
    readonly cookies?: SchemaDefinition;
    /** The declared cookies `.cookies(schema, { signed })` signs, by name. */
    readonly signedCookies?: readonly string[];

    readonly returns?: SchemaDefinition;
    /** Raw octet success payload, mirroring `bodyBinary`. */
    readonly returnsBinary?: BinaryMeta;
    /**
     * Standard Schema validators (Zod, Valibot, …) declared in place of a
     * native schema. A slot holds one or the other, never both: the native
     * slot of the same name is then undefined.
     */
    readonly standard?: StandardSchemas;
  };
  readonly responses?: ResponseDeclarations;
  readonly meta?: EndpointMeta;
  readonly middleware?: readonly HttpMiddleware[];
  /** When `true`, the app's default security middleware is skipped for this route (fast lane). */
  readonly minimal?: boolean;
  /**
   * When `true`, CSRF token validation is skipped for the route this endpoint
   * produces. Opt-in per endpoint via `.csrfExempt()` — sugar over the route's
   * `csrfExempt` flag, scoped to this endpoint only.
   */
  readonly csrfExempt?: boolean;
  /**
   * The request body limit of the route this endpoint produces, in bytes, in
   * place of the server's `maxBodySizeBytes`; `0` lifts it. Set by
   * `.maxBodySize(bytes)`.
   */
  readonly maxBodySizeBytes?: number;
  /**
   * @internal The handler before the generic validation wrapper (but after DI
   * injection). The build-time AOT path rebuilds validation around this, swapping
   * the generic `validateSchema` for compiled validators.
   */
  readonly __rawHandler?: RouteHandler;
}

export function isEndpointDefinition(value: unknown): value is EndpointDefinition {
  return typeof value === 'object' && value !== null && (value as EndpointDefinition).__endpoint === ENDPOINT_MARKER;
}

// ---------------------------------------------------------------------------
// Typed context — extends HttpRequestContext with validated fields and deps
// ---------------------------------------------------------------------------

/**
 * Resolved injected dependencies on the request context.
 *
 * Present only when `.inject()` was called on the builder. The shape is the
 * `ResolvedMap` of the inject token map.
 */
export type EndpointDeps<TInject> = TInject extends InjectMap ? ResolvedMap<TInject> : never;

/**
 * `Omit`, keeping the fields a type declares by name and dropping the index
 * signature it also carries.
 *
 * `HttpRequestContext` intersects `Record<string, unknown>`, so `keyof` it is
 * `string | number` and a plain `Omit` keeps only the index signature: every
 * declared field is erased. A handler then reads `ctx.user` or `ctx.throw` as
 * `unknown` through the index signature instead of its declared type. The key
 * remapping below filters the index signature out; the intersection with
 * `Context` puts it back, so a handler can still carry its own keys.
 */
type OmitDeclared<T, K extends PropertyKey> = {
  [P in keyof T as string extends P ? never : number extends P ? never : P extends K ? never : P]: T[P];
};

/**
 * The arguments of `ctx.error` for a declared status: its body when `.throws()`
 * gave a schema, otherwise an optional message.
 */
export type DeclaredErrorArgs<TBody> = [TBody] extends [undefined] ? [message?: string] : [body: TBody];

/**
 * Answers a status the endpoint declared with `.throws(status, description,
 * schema)`, with the body that schema types. A status the endpoint did not
 * declare, or a body of another shape, does not type-check.
 */
export type DeclaredError<TErrors> = <TStatus extends keyof TErrors & number>(
  status: TStatus,
  ...args: DeclaredErrorArgs<TErrors[TStatus]>
) => never;

/**
 * Request context passed to non-streaming endpoint handlers.
 *
 * Compared to the raw `HttpRequestContext`:
 * - `params` / `queryParams` / `body` are typed by the schemas declared on the builder.
 * - `headerParams()` is added when `.headers()` was called, returning the validated,
 *   typed header values (the raw `headers: Headers` object stays untouched).
 * - `deps` is added when `.inject()` was called, typed by the inject token map.
 * - `error(status, body)` answers a status declared with `.throws()`, typed by its schema.
 * - `cookieParams()`, `setCookie()` and `clearCookie()` are added when `.cookies()` was called,
 *   typed by its schema.
 */
export type EndpointRequestContext<
  TParams = undefined,
  TQuery = undefined,
  TBody = undefined,
  TInject = undefined,
  THeaders = undefined,
  TErrors = Record<never, never>,
  TCookies = undefined,
> = Context &
  OmitDeclared<HttpRequestContext, 'params' | 'queryParams' | 'body'> & {
    params: TParams extends undefined ? Record<string, string> : TParams;
    queryParams: TQuery extends undefined ? () => Record<string, string> : () => TQuery;
    body: TBody extends undefined ? <T>() => Promise<T | undefined> : () => Promise<TBody>;
    error: DeclaredError<TErrors>;
  } & (TInject extends InjectMap ? { deps: ResolvedMap<TInject> } : Record<never, never>) &
  (THeaders extends undefined ? Record<never, never> : { headerParams: () => THeaders }) &
  (TCookies extends undefined ? Record<never, never> : DeclaredCookies<TCookies>);

/** The cookie accessors of an endpoint that declares cookies, typed by its schema. */
export interface DeclaredCookies<TCookies> {
  /** The declared request cookies, validated; a signed one that does not verify reads as absent. */
  cookieParams: () => TCookies;
  /**
   * Writes a declared cookie with the response: a string, a number or a
   * boolean, as its string. A cookie the endpoint signs is signed with the first secret of
   * `cookies.secrets`.
   */
  setCookie: <K extends keyof TCookies & string>(name: K, value: TCookies[K], options?: CookieOptions) => void;
  /** Expires a declared cookie in the browser. */
  clearCookie: (name: keyof TCookies & string, options?: ClearCookieOptions) => void;
}

// ---------------------------------------------------------------------------
// Stream handler context types — conditional on TBodyStream / TReturnsStream
// ---------------------------------------------------------------------------

export type StreamHandlerContext<
  TParams,
  TQuery,
  TBody,
  TReturns,
  TBodyStream extends boolean,
  TReturnsStream extends boolean,
> = {
  readonly req: Request;
  readonly headers: Headers;
  readonly url: string;
  params: TParams extends undefined ? Record<string, string> : TParams;
  queryParams: TQuery extends undefined ? () => Record<string, string> : () => TQuery;
  secured: () => boolean;
  host: () => string;
  domain: () => string;
  path: () => string;
  query: () => string;
  /**
   * Aborted when the client disconnects or the stream is otherwise cancelled.
   * The runtime has always passed it; declaring it is what lets a long-running
   * producer stop instead of looping against a caller that is gone.
   */
  readonly signal: AbortSignal;
} & (TBodyStream extends true ? { messages: () => AsyncIterable<TBody> } : Record<string, never>) &
  (TReturnsStream extends true
    ? {
        send: (data: TReturns) => void;
        /**
         * The sequence a continued stream resumes after, when the provider
         * declared `.client({ resume: true })` and the consumer asked to
         * continue. Absent on a fresh stream.
         *
         * A handler that reads it produces only what the consumer has not
         * received; one that ignores it produces the whole stream, and the
         * consumer then sees values it already read.
         */
        readonly resumeFrom?: bigint;
      }
    : Record<string, never>);

export type StreamHandlerReturn<TReturns, TReturnsStream extends boolean> = TReturnsStream extends true
  ? void | Promise<void>
  : TReturns | Promise<TReturns>;
