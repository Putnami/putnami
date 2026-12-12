import { HttpException, type Logger, useLogger } from '@putnami/runtime';
import {
  HTTP_LOG_HELD,
  HTTP_LOG_WRITTEN,
  type HttpLogEntry,
  type HttpLogHold,
  heldHttpLog,
  holdHttpLog,
} from './http-context.builder';
import type { HttpRequestContext, HttpRequestContextInternal } from './http-context.type';
import type { HttpMiddleware } from './http-middleware.type';
import {
  type MiddlewareForm,
  markFixedJsonAnswer,
  markKeepsNoState,
  markReadsNativeAnswer,
  middlewareFromForm,
} from './middleware-form';

/** Configuration for the logger middleware. */
export interface LoggerOptions {
  /** Route paths to exclude from logging (e.g. health-check endpoints). */
  exclude?: string[];
}

/** Creates a middleware that logs HTTP request method, route, status, and duration. */
export const LoggerMiddleware = (options: LoggerOptions = {}): HttpMiddleware => {
  const exclude = new Set(options.exclude || []);
  // The `http` logger derived from the last base logger: a request served by
  // the same base reuses it instead of deriving a new one.
  let base: Logger | undefined;
  let named: Logger | undefined;
  const httpLogger = (): Logger => {
    const current = useLogger();
    if (current !== base || !named) {
      base = current;
      named = current.named('http');
    }
    return named;
  };

  /** Completes the request's `http` log field and writes its error record. */
  const logError = (
    context: HttpRequestContextInternal,
    routePath: string,
    status: number,
    start: number,
    error: unknown,
  ): void => {
    const logger = httpLogger();
    logger.with('http', { status, durationMs: Date.now() - start, outcome: status < 500 ? 'success' : 'failure' });
    context.__requestErrorLogged = true;
    // Message stays `[METHOD] routePath` on every path — severity and the
    // structured error (passed as the log param → entry.error) carry the
    // failure, so no error text leaks into the message.
    logger.error(`[${context.method}] ${routePath}`, error);
  };

  /** The path a request logs under: its route pattern, else its path. */
  const loggedRoute = (context: HttpRequestContext): string => {
    const routePath = context.route || context.path();
    return routePath.startsWith('/') ? routePath : `/${routePath}`;
  };

  // The entry of each matched route and method, built once: its route path, slashed, is the same on every request.
  const entries = new Map<string, HttpLogEntry[]>();
  /** The method and route path a request logs under, as it is now. */
  const entryOf = (context: HttpRequestContext): HttpLogEntry => {
    const method = context.method;
    const route = context.route;
    // No route matched: the path, which varies with each request.
    if (!route) return { method, routePath: loggedRoute(context) };
    let byMethod = entries.get(route);
    if (byMethod === undefined) {
      byMethod = [];
      entries.set(route, byMethod);
    }
    for (let i = 0; i < byMethod.length; i++) if (byMethod[i].method === method) return byMethod[i];
    const entry: HttpLogEntry = Object.freeze({ method, routePath: loggedRoute(context) });
    byMethod.push(entry);
    return entry;
  };

  // Its state is the request's own while it holds it (see holdHttpLog): the form keeps none of its own then.
  const form: MiddlewareForm<HttpLogHold | undefined> = {
    option: 'logger()',
    passes:
      exclude.size > 0 ? (context) => exclude.has(loggedRoute(context)) || exclude.has(context.path()) : undefined,
    enter: (context) => {
      // Read before the inner chain: a HEAD request is matched to its GET route inside it.
      const entry = entryOf(context);
      const start = Date.now();
      const held = holdHttpLog(context, entry, start);
      if ((held & HTTP_LOG_WRITTEN) === 0) {
        httpLogger().with('http', { method: entry.method, routePath: entry.routePath });
      }
      return (held & HTTP_LOG_HELD) !== 0 ? undefined : { method: entry.method, routePath: entry.routePath, start };
    },
    // What a request that answered leaves: an error record for a 5xx it failed with, else the access record.
    // It reads only the answer's status, which a native Response carries as well (see markReadsNativeAnswer).
    leave: (ctx, response, state) => {
      const context = ctx as HttpRequestContextInternal;
      // HttpResponse instances may omit `status` to mean implicit 200.
      const status = response ? (response.status ?? 200) : 404;
      const requestError = context.__requestError;
      if (status >= 500 && requestError) {
        const { routePath, start } = state ?? (heldHttpLog(context) as HttpLogHold);
        logError(context, routePath, status, start, requestError);
        return response;
      }

      // The http.server.* metrics count every served request, so the access
      // line stays out of info.
      const logger = httpLogger();
      if (logger.isEnabled('debug')) {
        const { method, routePath, start } = state ?? (heldHttpLog(context) as HttpLogHold);
        logger.with('http', { status, durationMs: Date.now() - start, outcome: status < 500 ? 'success' : 'failure' });
        logger.debug(`[${method}] ${routePath}`);
      } else {
        // Below debug the record is dropped: it is still counted as dropped.
        logger.debug();
      }
      return response;
    },
    // Errors that escape the dispatcher (framework-level failures).
    fail: (context, error, state) => {
      const { routePath, start } = state ?? (heldHttpLog(context) as HttpLogHold);
      logError(
        context as HttpRequestContextInternal,
        routePath,
        error instanceof HttpException ? error.getStatus() : 500,
        start,
        error,
      );
    },
  };
  markKeepsNoState(form);
  markReadsNativeAnswer(form);
  // A request answered with a JSON value known at start never fails: below
  // debug, the form only counts its access record as dropped, which needs no
  // context. With an exclusion, whether it passes depends on the request's path.
  if (exclude.size === 0) {
    markFixedJsonAnswer(form, () => ({
      each: () => {
        const logger = httpLogger();
        if (logger.isEnabled('debug')) return false;
        logger.debug();
        return true;
      },
    }));
  }
  return middlewareFromForm(form);
};
