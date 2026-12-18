import type {
  AotFieldValidator,
  AotValidators,
  BuiltCheck,
  BuiltInputChecks,
  SchemaDefinition,
  TagSelector,
  Token,
} from '@putnami/runtime';
import { bindAcceptedInput, emitAcceptedInput } from '@putnami/utils';
import { isSchemaDescriptor } from '@putnami/runtime';
import { useLogger } from '@putnami/runtime';
import { injectionResolver, SCOPE_CONTAINER_KEY, type ScopeContext, useContainer } from '@putnami/runtime/inject';
import type { HttpRequestContext, HttpRequestContextInternal } from '../../http/http-context.type';
import type { HttpMiddleware } from '../../http/http-middleware.type';
import { withEndpointAnswer } from '../../http/endpoint-answer';
import { withSegmentSafeParams } from '../../http/native-endpoints';
import { type RouteCheckSource, type RouteInputChecks, withInputChecks } from '../../http/route-checks';
import { HttpResponse } from '../../http/http-response';
import type { RouteHandler, RouteHandlerResult } from '../../http/route.type';
import { ENDPOINT_MARKER, type EndpointDefinition } from './endpoint.types';
import type { EndpointMeta, ResponseDeclarations } from './response-meta';
import { validateSchema } from './validate';
import { extractResponseBody } from './response-body';
import { validatingStandardSchemas } from './standard-validation';
import { validatingCookies } from './typed-cookies';
import { applyInputValidation, prepareInputs } from './validation';
import { isFormContentType } from './uploaded-files';
import { isConcreteBinaryContentType } from './binary';

export function buildDefinition(
  handler: RouteHandler,
  schemas?: EndpointDefinition['schemas'],
  middleware?: HttpMiddleware[],
  responses?: ResponseDeclarations,
  meta?: EndpointMeta,
  minimal?: boolean,
  csrfExempt?: boolean,
  dependencies?: readonly string[],
  provenance?: EndpointDefinition['provenance'],
  maxBodySizeBytes?: number,
): EndpointDefinition {
  const needsWrapping = needsValidation(schemas);
  const hasMiddleware = middleware && middleware.length > 0;

  let finalHandler = needsWrapping ? wrapWithValidation(handler, schemas) : handler;
  if (schemas?.standard) finalHandler = validatingStandardSchemas(finalHandler, schemas.standard);
  finalHandler = withDeclaredCookies(finalHandler, schemas);
  if (hasMiddleware) {
    finalHandler = wrapWithMiddleware(finalHandler, middleware);
  }

  return {
    __endpoint: ENDPOINT_MARKER,
    handler: finalHandler,
    __rawHandler: handler,
    ...(dependencies && dependencies.length > 0 ? { dependencies } : {}),
    ...(provenance ? { provenance } : {}),
    schemas,
    ...(responses ? { responses } : {}),
    ...(meta ? { meta } : {}),
    middleware: hasMiddleware ? middleware : undefined,
    ...(minimal ? { minimal: true } : {}),
    // Emit the flag for any explicit value (including `false`) so the consumer's
    // `def.csrfExempt ?? apiDefault` inherits only when it was never set. Emitting
    // only on `true` would make `.csrfExempt(false)` silently inherit (and thus
    // stay exempt under a default api()), the opposite of the caller's intent.
    ...(csrfExempt !== undefined ? { csrfExempt } : {}),
    ...(maxBodySizeBytes !== undefined ? { maxBodySizeBytes } : {}),
  };
}

/**
 * Build the handler an endpoint serves on its HTTP route: its validation, then
 * an empty answer for an empty result, then its middleware. An endpoint whose
 * handler returns `undefined` answers 204 No Content, or the status the handler set
 * on the context when it is not 200: a raw HTTP route that returns nothing
 * falls through to the next match, but an endpoint is the operation its path
 * names, so nothing is the answer, not a miss. A fetch `Response` the handler
 * returns answers as returned, its body streamed. Both answers sit inside the
 * middleware chain, so a middleware such as CORS decorates them. The Connect and
 * gRPC bridge, which serves this same handler, reads it back as no result
 * through {@link isEmptyEndpointAnswer}.
 *
 * With `aot.checks`, the checks the build wrote for the endpoint's inputs are
 * bound to its schemas here, with no function built from source; without
 * them, each input's check is compiled when the server starts, unless
 * generated routes install the checks they hold first ({@link inputChecksOf}). Older
 * `aot` validators replace the generic ones, for an endpoint with no
 * route-level middleware, as {@link buildAotValidatedHandler} does.
 */
export function buildHttpEndpointHandler(def: EndpointDefinition, aot?: AotValidators): RouteHandler {
  // A definition built without its raw handler already composes validation
  // and middleware: only the empty answer can be added, around it.
  if (!def.__rawHandler) return answeringNoContent(def.handler);
  const raw = def.__rawHandler;
  const middleware = def.middleware ?? [];
  let validated: RouteHandler = raw;
  let checks: InputValidators | undefined;
  if (aot && aot.checks === undefined && middleware.length === 0) {
    validated = validatingInput(raw, def.schemas, aot) ?? buildAotValidatedHandler(def, aot);
  } else if (needsValidation(def.schemas)) {
    checks = new InputValidators(def.schemas, aot?.checks);
    validated = validatingInput(raw, def.schemas, checks) ?? wrapWithValidation(raw, def.schemas, checks);
  }
  if (def.schemas?.standard) validated = validatingStandardSchemas(validated, def.schemas.standard);
  validated = withDeclaredCookies(validated, def.schemas);
  const answered = answeringNoContent(validated);
  const routed = middleware.length > 0 ? wrapWithMiddleware(answered, middleware) : answered;
  const handler = withSegmentSafeParams(routed, segmentSafeParamNames(def.schemas?.params));
  return checks?.validates() ? withInputChecks(handler, checks) : handler;
}

/** The inputs an endpoint validates, in the order a generated module lists their checks. */
const INPUTS = ['params', 'query', 'headers', 'body'] as const;
type InputName = (typeof INPUTS)[number];

/** The schema of an endpoint's input, and whether its strings are coerced; `undefined` when it declares none. */
function inputSchema(
  schemas: EndpointDefinition['schemas'],
  input: InputName,
): { readonly schema: SchemaDefinition; readonly coerce: boolean } | undefined {
  if (input === 'body') {
    if (schemas?.bodyBinary || !schemas?.body) return undefined;
    return { schema: schemas.body, coerce: isFormContentType(schemas.bodyContentType) };
  }
  const schema = schemas?.[input];
  return schema ? { schema, coerce: true } : undefined;
}

/**
 * The input validators of an endpoint: each accepts a valid input in one pass
 * over its fields and hands any other input to the generic `validateSchema`,
 * so a rejected input answers the same 400. Each is bound to the check the
 * build wrote for it when one is given, with no function built from source;
 * otherwise it is compiled when the server starts ({@link prepare}), once
 * generated routes installed the checks they hold, or at its first request
 * when it serves before a server starts. A schema it cannot compile
 * keeps the generic validator alone.
 */
class InputValidators implements AotValidators, RouteInputChecks {
  params?: AotFieldValidator;
  query?: AotFieldValidator;
  headers?: AotFieldValidator;
  body?: AotFieldValidator;
  /** The inputs whose check is not bound yet: compiled by {@link prepare}, or at their first request. */
  private readonly pending = new Set<InputName>();
  private readonly inputs: Partial<Record<InputName, { readonly schema: SchemaDefinition; readonly coerce: boolean }>> =
    {};

  constructor(schemas: EndpointDefinition['schemas'], built: BuiltInputChecks | undefined) {
    for (const input of INPUTS) {
      const declared = inputSchema(schemas, input);
      if (declared === undefined) continue;
      this.inputs[input] = declared;
      const check = built?.[input];
      if (check === undefined) {
        this[input] = this.compiledOnFirstUse(input);
        this.pending.add(input);
      } else {
        this[input] = this.bound(input, check);
      }
    }
  }

  /** Whether the endpoint validates any input with a check. */
  validates(): boolean {
    return Object.keys(this.inputs).length > 0;
  }

  sources(): Readonly<Record<string, RouteCheckSource>> {
    const sources: Record<string, RouteCheckSource> = {};
    for (const input of INPUTS) {
      const declared = this.inputs[input];
      const emitted = declared && emitAcceptedInput(declared.schema, { coerce: declared.coerce, typed: true });
      if (emitted) sources[input] = { digest: emitted.digest, source: emitted.source };
    }
    return sources;
  }

  prepare(): void {
    for (const input of this.pending) this[input] = this.bound(input, undefined);
    this.pending.clear();
  }

  install(checks: Readonly<Record<string, BuiltCheck>>): void {
    for (const input of INPUTS) {
      const check = checks[input];
      if (check !== undefined && this.inputs[input] !== undefined) {
        this[input] = this.bound(input, check);
        this.pending.delete(input);
      }
    }
  }

  /** The validator of `input` from its check, bound to its schema; `undefined` keeps the generic validator. */
  private bound(input: InputName, check: BuiltCheck | undefined): AotFieldValidator | undefined {
    const { schema, coerce } = this.inputs[input] as { schema: SchemaDefinition; coerce: boolean };
    const accepted = bindAcceptedInput(schema, check, { coerce });
    if (accepted === undefined) return undefined;
    return (raw, fallback) => accepted(raw) ?? fallback(raw);
  }

  /** A validator of `input` that compiles its check at its first call, then gives way to it. */
  private compiledOnFirstUse(input: InputName): AotFieldValidator {
    return (raw, fallback) => {
      const compiled = this.bound(input, undefined);
      this[input] = compiled;
      this.pending.delete(input);
      return compiled === undefined ? fallback(raw) : compiled(raw, fallback);
    };
  }
}

/**
 * The path parameters `schema` refuses whenever they hold `.`, `..`, `#`, `\`
 * or U+FFFD, the values Bun's router and the JS router read apart: a UUID, a
 * number (such a value coerces to no number) or a boolean (only `true` and
 * `false` pass).
 */
function segmentSafeParamNames(schema: SchemaDefinition | undefined): string[] {
  if (schema === undefined) return [];
  const names: string[] = [];
  for (const [name, field] of Object.entries(schema)) {
    if (field === Number || field === Boolean) {
      names.push(name);
      continue;
    }
    if (!isSchemaDescriptor(field) || field.array || field.map || field.optional) continue;
    if (
      field.baseType === 'number' ||
      field.baseType === 'boolean' ||
      field.constraints?.some((constraint) => constraint.name === 'uuid')
    ) {
      names.push(name);
    }
  }
  return names;
}

/** The handler, wrapped to read and write its declared cookies when the endpoint declares any. */
function withDeclaredCookies(handler: RouteHandler, schemas: EndpointDefinition['schemas']): RouteHandler {
  const standard = schemas?.standard?.cookies;
  if (!schemas?.cookies && !standard) return handler;
  return validatingCookies(handler, {
    schema: schemas?.cookies,
    standard,
    signed: new Set(schemas?.signedCookies ?? []),
  });
}

/** The empty answers {@link answeringNoContent} built, so a bridge can read them back as no result. */
const emptyAnswers = new WeakSet<HttpResponse>();

/**
 * Whether a response is the empty answer an endpoint gave for a handler that
 * returned `undefined`. The Connect and gRPC unary bridge serves the same
 * handler and reads such an answer as no result: an empty message, not 204.
 */
export function isEmptyEndpointAnswer(result: unknown): boolean {
  return result instanceof HttpResponse && emptyAnswers.has(result);
}

function answeringNoContent(handler: RouteHandler): RouteHandler {
  const answer = (ctx: HttpRequestContext, result: RouteHandlerResult): RouteHandlerResult => {
    if (result instanceof Response) return HttpResponse.from(result);
    if (result !== undefined) return result;
    const status = ctx.statusCode && ctx.statusCode !== 200 ? ctx.statusCode : 204;
    const empty = new HttpResponse(undefined, { status });
    emptyAnswers.add(empty);
    return empty;
  };
  // No async frame of its own: the answer is read in the continuation of the
  // handler's promise, and a handler that throws or answers at once still
  // answers through a promise.
  const answering = (ctx: HttpRequestContext) => {
    let result: Promise<RouteHandlerResult> | RouteHandlerResult;
    try {
      result = handler(ctx);
    } catch (error) {
      return Promise.reject(error);
    }
    return Promise.resolve(result).then((value) => answer(ctx, value));
  };
  return withEndpointAnswer(answering, {
    inner: handler,
    answer: answer as (ctx: HttpRequestContext, result: unknown) => unknown,
  });
}

function needsValidation(schemas: EndpointDefinition['schemas']): boolean {
  return Boolean(
    schemas?.params ||
      schemas?.query ||
      schemas?.body ||
      schemas?.bodyBinary ||
      schemas?.headers ||
      schemas?.returns ||
      schemas?.returnsBinary?.streamed,
  );
}

/**
 * Rebuild an endpoint's validation around compiled (AOT) validators, reusing its
 * pre-validation handler. Used by the build-time codegen for endpoints with no
 * route-level middleware. Each compiled validator falls back to the generic
 * `validateSchema` on any anomaly, so behaviour is identical to the interpreted path.
 */
export function buildAotValidatedHandler(def: EndpointDefinition, aot: AotValidators): RouteHandler {
  return wrapWithValidation(def.__rawHandler ?? def.handler, def.schemas, aot);
}

function wrapWithMiddleware(handler: RouteHandler, middleware: readonly HttpMiddleware[]): RouteHandler {
  // Pre-compose middleware chain once at definition time (not per request).
  type ChainFn = (
    ctx: HttpRequestContext,
    dispatch: () => Promise<HttpResponse | undefined>,
  ) => Promise<HttpResponse | undefined>;

  const chain: ChainFn = middleware.reduceRight<ChainFn>(
    (next, mw) => (ctx, dispatch) => mw(ctx, () => next(ctx, dispatch)),
    (_ctx, dispatch) => dispatch(),
  );

  return async (ctx: HttpRequestContext) => {
    const dispatch = async (): Promise<HttpResponse | undefined> => {
      const result = await handler(ctx);
      if (result === undefined) return undefined;
      if (result instanceof HttpResponse) {
        return result;
      }
      if (result instanceof Response) return HttpResponse.from(result);
      if (typeof result === 'string') {
        return new HttpResponse(result, {
          status: ctx.statusCode || 200,
          headers: { 'Content-Type': 'text/plain' },
        });
      }
      return HttpResponse.json(result, { status: ctx.statusCode || 200 });
    };

    const res = await chain(ctx, dispatch);
    // Return the HttpResponse directly — it will be handled by the dispatcher
    return res;
  };
}

const DEV_MODE = process.env.NODE_ENV !== 'production';

/**
 * The input validation of an endpoint served over HTTP, as a plain call in
 * front of its handler: with no streamed binary answer and no dev-mode
 * response check, nothing runs after the handler, so the validation needs no
 * async frame of its own. Undefined when something does: the full wrapper
 * applies. Its caller turns a synchronous throw into a rejection.
 */
function validatingInput(
  handler: RouteHandler,
  schemas: EndpointDefinition['schemas'],
  aot?: AotValidators,
): RouteHandler | undefined {
  if (schemas?.returnsBinary?.streamed || (DEV_MODE && schemas?.returns)) return undefined;
  const prepared = prepareInputs(schemas, aot);
  return (ctx: HttpRequestContext) => {
    applyInputValidation(ctx, schemas, aot, prepared);
    return handler(ctx);
  };
}

function wrapWithValidation(
  handler: RouteHandler,
  schemas: EndpointDefinition['schemas'],
  aot?: AotValidators,
): RouteHandler {
  const shouldValidateResponse = DEV_MODE && !!schemas?.returns;
  const prepared = prepareInputs(schemas, aot);

  return async (ctx: HttpRequestContext) => {
    applyInputValidation(ctx, schemas, aot, prepared);

    const handled = await handler(ctx);
    // A fetch Response answers as returned: what follows reads it as the HttpResponse it gives.
    const result = handled instanceof Response ? HttpResponse.from(handled) : handled;
    if (schemas?.returnsBinary?.streamed && (!(result instanceof HttpResponse) || (result.status ?? 200) < 300)) {
      const contentType =
        result instanceof HttpResponse
          ? result.rawHeaderEntries().find(([name]) => name.toLowerCase() === 'content-type')?.[1]
          : undefined;
      if (!(result instanceof HttpResponse) || !isConcreteBinaryContentType(contentType)) {
        const body = result instanceof HttpResponse ? result.getBodyInit() : undefined;
        if (body instanceof ReadableStream) await body.cancel().catch(() => {});
        throw new Error('BinaryStream response requires a concrete Content-Type');
      }
      (ctx as HttpRequestContextInternal).__rawHttpStreamResponse = true;
    }

    // Dev-mode response validation: warn on contract mismatches
    if (shouldValidateResponse && schemas?.returns) {
      validateResponse(result, schemas.returns, ctx.route);
    }

    return result;
  };
}

/**
 * Validate a handler's response against the `returns` schema.
 * Logs a warning instead of throwing so dev servers stay running.
 */
function validateResponse(result: unknown, schema: SchemaDefinition, route?: string): void {
  try {
    // Extract the JSON body from the response
    const body = extractResponseBody(result);
    if (body === undefined) {
      return;
    }

    validateSchema(schema, body, { label: 'response' });
  } catch (err) {
    const logger = useLogger('putnami:route');
    const routeLabel = route ?? 'unknown';
    const message = err instanceof Error ? err.message : String(err);
    logger.warn(`[response-validation] ${routeLabel} — ${message}`);
  }
}

/**
 * Wrap a handler with DI injection — resolves tokens from the current container scope
 * and exposes the resolved dependencies on `ctx.deps` for the handler.
 */
export function wrapWithInjection(
  handler: (ctx: HttpRequestContext & { deps: unknown }) => unknown,
  tokens: Record<string, Token | TagSelector>,
): RouteHandler {
  // The map's entries are read once, here, not on each request.
  const resolve = injectionResolver(tokens);
  // Not an async function: the handler's own answer is the route's, with no
  // promise of the wrapper's around it. A failed resolution still rejects.
  return (ctx: HttpRequestContext) => {
    let deps: unknown;
    try {
      // The request's own scope, which the request carries: it needs no async
      // context (see the server's `asyncContext` option).
      const scope = (ctx as unknown as Record<symbol, ScopeContext | undefined>)[SCOPE_CONTAINER_KEY] ?? useContainer();
      deps = resolve(scope);
    } catch (error) {
      return Promise.reject(error);
    }
    (ctx as HttpRequestContext & { deps: unknown }).deps = deps;
    return handler(ctx as HttpRequestContext & { deps: unknown }) as RouteHandlerResult;
  };
}
