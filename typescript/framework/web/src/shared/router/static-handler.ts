import { type HydrationData, serializeErrors } from './hydration';
import { createPath, joinBasename, parsePath } from './paths';
import { internalError, isRouteErrorResponse, type Outcome, settle } from './responses';
import { boundaryIdOf, normalizeRedirect, notFound, resolveLazy, targetMatchOf } from './route-loading';
import { createRouteTable, matchRoutes, type RouteTable, stripBasename } from './route-table';
import type { Location, Path, RouteMatch, RouteObject } from './types';

/**
 * The server's match-and-load: a request resolves its matches, runs its action
 * and its loaders, and answers the context a render reads, with its status and
 * errors, or the redirect a loader or an action answered. It reads routes as
 * React Router's `createStaticHandler(...).query` does; the loaders the
 * application registers are Putnami's loader handlers, called as they are.
 */

export interface StaticContext {
  basename: string | undefined;
  location: Location;
  matches: RouteMatch[];
  loaderData: Record<string, unknown>;
  actionData: Record<string, unknown> | null;
  errors: Record<string, unknown> | null;
  statusCode: number;
  loaderHeaders: Record<string, Headers>;
  actionHeaders: Record<string, Headers>;
  /**
   * The pathname below the basename the routes matched, when a rewrite routed
   * the request to a page its own URL does not name; `location` keeps the
   * client's URL.
   */
  routedPathname?: string;
}

export interface StaticHandler {
  table: RouteTable;
  /**
   * The context of `request`, or the redirect response a loader or an action
   * answered, every header it carries kept. A request that ends while its
   * loaders run throws its signal's reason.
   */
  query(
    request: Request,
    options?: { requestContext?: unknown; routedUrl?: string },
  ): Promise<StaticContext | Response>;
}

const METHODS = new Set(['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE']);

function stopped(request: Request): void {
  if (request.signal.aborted) throw request.signal.reason ?? new DOMException('The request ended.', 'AbortError');
}

/**
 * Loader outcomes as React Router processes them on the server: an error goes
 * to its boundary (an action error the loaders met first takes the first
 * boundary a loader error reaches), the first error sets the status, and a
 * data status sets it while no error came first.
 */
function processLoaders(
  context: StaticContext,
  matches: RouteMatch[],
  outcomes: (Outcome | undefined)[],
  actionError: { boundary: string; error: unknown } | undefined,
): Response | undefined {
  let pending = actionError?.error;
  let foundError = false;
  let status: number | undefined;
  for (let i = 0; i < outcomes.length; i++) {
    const outcome = outcomes[i];
    if (!outcome) continue;
    const id = (matches[i] as RouteMatch).route.id;
    if (outcome.kind === 'redirect') return outcome.response;
    if (outcome.headers) context.loaderHeaders[id] = outcome.headers;
    if (outcome.kind === 'data') {
      context.loaderData[id] = outcome.value;
      if (outcome.status && outcome.status !== 200 && !foundError) status = outcome.status;
      continue;
    }
    let error = outcome.value;
    if (pending !== undefined) {
      error = pending;
      pending = undefined;
    }
    context.errors ??= {};
    context.errors[boundaryIdOf(matches, i)] ??= error;
    if (!foundError) {
      foundError = true;
      status = isRouteErrorResponse(outcome.value) ? outcome.value.status : 500;
    }
  }
  if (pending !== undefined && actionError) context.errors = { [actionError.boundary]: pending };
  context.statusCode = status ?? 200;
  return undefined;
}

/** The server's match-and-load of a route tree: built once per tree and basename. */
export function createStaticHandler(routes: RouteObject[], opts: { basename?: string } = {}): StaticHandler {
  const table = createRouteTable(routes);
  const basename = opts.basename;
  return {
    table,
    async query(request, { requestContext, routedUrl } = {}) {
      const url = new URL(request.url);
      // A rewrite routes the request to the page of another path: the routes match it, the location stays.
      const routed = routedUrl === undefined ? url : new URL(routedUrl);
      const location: Location = {
        pathname: url.pathname,
        search: url.search,
        hash: url.hash,
        state: null,
        key: 'default',
      };
      const context: StaticContext = {
        basename,
        location,
        matches: [],
        loaderData: {},
        actionData: null,
        errors: null,
        statusCode: 200,
        loaderHeaders: {},
        actionHeaders: {},
      };
      const routedPathname = stripBasename(routed.pathname, basename);
      if (routed.pathname !== url.pathname && routedPathname !== undefined) context.routedPathname = routedPathname;
      const matches = routedPathname === undefined ? undefined : matchRoutes(table, routed.pathname, basename);
      const method = request.method.toUpperCase();
      if (!matches || !METHODS.has(method)) {
        // An unknown method answers 405 at the root, as React Router answers it, before any loader runs.
        const root = notFound(table);
        Object.assign(context, root, { statusCode: matches ? 405 : 404 });
        const rootId = root.matches[0]?.route.id;
        if (matches && rootId) context.errors = { [rootId]: internalError(405) };
        return context;
      }
      context.matches = matches;
      let last = matches.length - 1;
      // A route module that did not load fails in its match's place among the loader outcomes, and every other
      // matched loader still runs, as in React Router; a submission to it fails as its action would.
      const failures = await resolveLazy(matches);
      let actionError: { boundary: string; error: unknown } | undefined;
      let actionStatus: number | undefined;
      let loaderRequest = request;
      if (method !== 'GET' && method !== 'HEAD') {
        const target = targetMatchOf(matches, url.search, 'action', failures);
        const t = matches.indexOf(target);
        const outcome: Outcome = failures.has(t)
          ? { kind: 'error', value: failures.get(t) }
          : target.route.action
            ? normalizeRedirect(
                await settle(() => target.route.action?.({ request, params: target.params, context: requestContext })),
                url,
                matches,
                matches.indexOf(target),
                basename,
              )
            : { kind: 'error', value: internalError(405) };
        stopped(request);
        if (outcome.kind === 'redirect') return outcome.response;
        if (outcome.headers) context.actionHeaders[target.route.id] = outcome.headers;
        if (outcome.kind === 'error') {
          const boundary = boundaryIdOf(matches, matches.indexOf(target));
          actionError = { boundary, error: outcome.value };
          actionStatus = isRouteErrorResponse(outcome.value) ? outcome.value.status : (outcome.status ?? 500);
          // The loaders above the boundary run; the boundary and the routes below it render the error.
          last = matches.findIndex((m) => m.route.id === boundary) - 1;
        } else {
          context.actionData = { [target.route.id]: outcome.value };
          actionStatus = outcome.status;
        }
        // The loaders read the page as a GET of the same URL, as after a browser's submission.
        loaderRequest = new Request(request.url, {
          headers: request.headers,
          redirect: request.redirect,
          signal: request.signal,
        });
      }
      // A page without loaders resolves without a promise per route.
      let loading: Promise<Outcome>[] | undefined;
      for (let i = 0; i <= last; i++) {
        const m = matches[i] as RouteMatch;
        loading ??= [];
        if (failures.has(i)) loading[i] = Promise.resolve({ kind: 'error', value: failures.get(i) });
        if (!m.route.loader || failures.has(i)) continue;
        loading[i] = settle(() =>
          m.route.loader?.({ request: loaderRequest, params: m.params, context: requestContext }),
        ).then((outcome) => normalizeRedirect(outcome, url, matches, i, basename));
      }
      if (loading) {
        const outcomes = await Promise.all(loading);
        stopped(request);
        const redirected = processLoaders(context, matches, outcomes, actionError);
        if (redirected) return redirected;
      } else if (actionError) context.errors = { [actionError.boundary]: actionError.error };
      if (actionStatus !== undefined) context.statusCode = actionStatus;
      return context;
    },
  };
}

/** The payload a server render writes for the browser router to hydrate from. */
export function hydrationPayload(context: StaticContext): HydrationData {
  return {
    loaderData: context.loaderData,
    actionData: context.actionData,
    errors: serializeErrors(context.errors),
  };
}

/** The href a server render writes for a path below the basename. */
export function staticHref(context: StaticContext, to: Path | string): string {
  return joinBasename(context.basename, createPath(typeof to === 'string' ? parsePath(to) : to));
}
