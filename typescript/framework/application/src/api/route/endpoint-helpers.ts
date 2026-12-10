import type { AotFieldValidator, AotValidators, SchemaDefinition, TagSelector, Token } from '@putnami/runtime';
import { compileAcceptedInput } from '@putnami/utils';
import { isSchemaDescriptor } from '@putnami/runtime';
import { useLogger } from '@putnami/runtime';
import { resolveInjection, SCOPE_CONTAINER_KEY, type ScopeContext, useContainer } from '@putnami/runtime/inject';
import type { HttpRequestContext, HttpRequestContextInternal } from '../../http/http-context.type';
import type { HttpMiddleware } from '../../http/http-middleware.type';
import { withEndpointAnswer } from '../../http/endpoint-answer';
import { withSegmentSafeParams } from '../../http/native-endpoints';
import { HttpResponse } from '../../http/http-response';
import type { RouteHandler, RouteHandlerResult } from '../../http/route.type';
import { ENDPOINT_MARKER, type EndpointDefinition } from './endpoint.types';
import type { EndpointMeta, ResponseDeclarations } from './response-meta';
import { validateSchema } from './validate';
import { extractResponseBody } from './response-body';
import { validatingStandardSchemas } from './standard-validation';
import { validatingCookies } from './typed-cookies';
import { applyInputValidation } from './validation';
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
 * names, so nothing is the answer, not a miss. The empty answer sits inside the
 * middleware chain, so a middleware such as CORS decorates it. The Connect and
 * gRPC bridge, which serves this same handler, reads it back as no result
 * through {@link isEmptyEndpointAnswer}.
 *
 * With `aot`, the compiled validators replace the generic ones, for an endpoint
 * with no route-level middleware, as {@link buildAotValidatedHandler} does.
 */
export function buildHttpEndpointHandler(def: EndpointDefinition, aot?: AotValidators): RouteHandler {
  // A definition built without its raw handler already composes validation
  // and middleware: only the empty answer can be added, around it.
  if (!def.__rawHandler) return answeringNoContent(def.handler);
  const raw = def.__rawHandler;
  const middleware = def.middleware ?? [];
  let validated: RouteHandler = raw;
  if (aot && middleware.length === 0) {
    validated = validatingInput(raw, def.schemas, aot) ?? buildAotValidatedHandler(def, aot);
  } else if (needsValidation(def.schemas)) {
    const compiled = compileInputValidators(def.schemas);
    validated = validatingInput(raw, def.schemas, compiled) ?? wrapWithValidation(raw, def.schemas, compiled);
  }
  if (def.schemas?.standard) validated = validatingStandardSchemas(validated, def.schemas.standard);
  validated = withDeclaredCookies(validated, def.schemas);
  const answered = answeringNoContent(validated);
  const routed = middleware.length > 0 ? wrapWithMiddleware(answered, middleware) : answered;
  return withSegmentSafeParams(routed, segmentSafeParamNames(def.schemas?.params));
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

/**
 * The input validators of an endpoint, compiled once when it is built: each
 * accepts a valid input in one loop over its fields and hands any other input
 * to the generic `validateSchema`, so a rejected input answers the same 400.
 * A schema it cannot compile (an array, a map, a nested object) keeps the
 * generic validator alone.
 */
function compileInputValidators(schemas: EndpointDefinition['schemas']): AotValidators | undefined {
  const params = compileInputValidator(schemas?.params, true);
  const query = compileInputValidator(schemas?.query, true);
  const body = schemas?.bodyBinary
    ? undefined
    : compileInputValidator(schemas?.body, isFormContentType(schemas?.bodyContentType));
  if (!params && !query && !body) return undefined;
  return { params, query, body };
}

function compileInputValidator(schema: SchemaDefinition | undefined, coerce: boolean): AotFieldValidator | undefined {
  const accepted = schema ? compileAcceptedInput(schema, { coerce }) : undefined;
  if (!accepted) return undefined;
  return (raw, fallback) => accepted(raw) ?? fallback(raw);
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
  return (ctx: HttpRequestContext) => {
    applyInputValidation(ctx, schemas, aot);
    return handler(ctx);
  };
}

function wrapWithValidation(
  handler: RouteHandler,
  schemas: EndpointDefinition['schemas'],
  aot?: AotValidators,
): RouteHandler {
  const shouldValidateResponse = DEV_MODE && !!schemas?.returns;

  return async (ctx: HttpRequestContext) => {
    applyInputValidation(ctx, schemas, aot);

    const result = await handler(ctx);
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
  return async (ctx: HttpRequestContext) => {
    // The request's own scope, which the request carries: it needs no async
    // context (see the server's `asyncContext` option).
    const scope = (ctx as unknown as Record<symbol, ScopeContext | undefined>)[SCOPE_CONTAINER_KEY] ?? useContainer();
    const deps = resolveInjection(tokens, scope);
    (ctx as HttpRequestContext & { deps: unknown }).deps = deps;
    return handler(ctx as HttpRequestContext & { deps: unknown }) as RouteHandlerResult;
  };
}
