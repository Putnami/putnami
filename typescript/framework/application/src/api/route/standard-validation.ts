import { useLogger } from '@putnami/runtime';
import { type StandardOutcome, type StandardSchemaV1, validateStandard } from '@putnami/utils';
import type { HttpRequestContext } from '../../http/http-context.type';
import type { RouteHandler, RouteHandlerResult } from '../../http/route.type';
import type { StandardSchemas } from './endpoint.types';
import { extractResponseBody } from './response-body';
import { validationFailure } from './validate';

const DEV_MODE = process.env.NODE_ENV !== 'production';

/**
 * Validate the inputs an endpoint declared with Standard Schema validators,
 * then call the handler. Only an endpoint that declares one is wrapped, so a
 * native endpoint runs none of this.
 *
 * Params, query and headers reach the validator as the raw strings of the
 * request, headers keyed by lowercase name, the body as its parsed value; each slot is replaced by the validator's output. A
 * validator that answers synchronously costs no promise; one that answers with
 * a promise delays the handler until it settles. A rejected input throws the
 * same 400 the native validation throws, one error per issue. In development,
 * a `returns` validator checks the handler's result and logs a mismatch, as a
 * native `returns` schema does.
 */
export function validatingStandardSchemas(handler: RouteHandler, standard: StandardSchemas): RouteHandler {
  const { params, query, headers, body, returns } = standard;
  const answer: RouteHandler =
    DEV_MODE && returns
      ? (ctx) =>
          Promise.resolve(handler(ctx)).then((result) => checkResponse(result, returns, ctx.route).then(() => result))
      : handler;
  return function standardSchemaValidation(ctx: HttpRequestContext) {
    try {
      return validateThenAnswer(ctx);
    } catch (error) {
      // A synchronous rejection leaves as a rejected promise, as an async handler's would.
      return Promise.reject(error);
    }
  };

  function validateThenAnswer(ctx: HttpRequestContext): ReturnType<RouteHandler> {
    if (body) {
      const original = ctx.body;
      ctx.body = (async () =>
        accepted(await validateStandard(body, await original(), 'body'))) as HttpRequestContext['body'];
    }
    let pending: Promise<void> | undefined;
    if (params) {
      pending = settle(validateStandard(params, ctx.params ?? {}, 'params'), pending, (value) => {
        ctx.params = value as Record<string, string>;
      });
    }
    if (query) {
      pending = settle(validateStandard(query, ctx.queryParams(), 'query'), pending, (value) => {
        ctx.queryParams = () => value as Record<string, string>;
      });
    }
    if (headers) {
      pending = settle(validateStandard(headers, requestHeaders(ctx.headers), 'headers'), pending, (value) => {
        (ctx as unknown as { headerParams: () => unknown }).headerParams = () => value;
      });
    }
    return pending ? pending.then(() => answer(ctx)) : answer(ctx);
  }
}

/** The request headers as a record of strings, keyed by lowercase name, as `Headers` iterates them. */
function requestHeaders(headers: Headers): Record<string, string> {
  const record: Record<string, string> = {};
  for (const [name, value] of headers) record[name] = value;
  return record;
}

/** Apply a settled outcome at once, or once it and the outcomes before it settle. */
function settle(
  outcome: StandardOutcome | Promise<StandardOutcome>,
  pending: Promise<void> | undefined,
  apply: (value: unknown) => void,
): Promise<void> | undefined {
  if (!(outcome instanceof Promise)) {
    if (pending) return pending.then(() => apply(accepted(outcome)));
    apply(accepted(outcome));
    return undefined;
  }
  // Observed at once: when an earlier slot already failed, this outcome is
  // never awaited, and its rejection must not surface as an unhandled one.
  outcome.catch(() => {});
  const after = pending ? pending.then(() => outcome) : outcome;
  return after.then((resolved) => apply(accepted(resolved)));
}

function accepted(outcome: StandardOutcome): unknown {
  if (outcome.errors) throw validationFailure(outcome.errors);
  return outcome.value;
}

/**
 * Development check of a handler's result against its `returns` validator: a
 * mismatch, or a validator that throws, is logged, never thrown, so the answer
 * is the one production gives.
 */
async function checkResponse(
  result: RouteHandlerResult,
  returns: StandardSchemaV1,
  route: string | undefined,
): Promise<void> {
  let message: string;
  try {
    const value = extractResponseBody(result);
    if (value === undefined) return;
    const outcome = await validateStandard(returns, value, 'response');
    if (!outcome.errors) return;
    message = outcome.errors.map((error) => error.message).join('; ');
  } catch (error) {
    message = error instanceof Error ? error.message : String(error);
  }
  useLogger('putnami:route').warn(`[response-validation] ${route ?? 'unknown'} — ${message}`);
}
