import type { HttpException } from '@putnami/runtime';
import { stableWireCode } from '../api/route/error-codes';
import { DeclaredErrorException } from './declared-error';
import type { HttpRequestContext } from './http-context.type';
import { HttpResponse } from './http-response';
import { getHttpStatusText } from './http-status.type';

/** The media type of an RFC 9457 problem details answer. */
export const PROBLEM_JSON = 'application/problem+json';

/**
 * An RFC 9457 problem details object: `type`, `title`, `status`, the error's
 * message as `detail`, and any extension member.
 */
export interface ProblemDetails {
  readonly type: string;
  readonly title: string;
  readonly status: number;
  readonly detail?: string;
  readonly [member: string]: unknown;
}

/**
 * The requests whose errors answer problem details: every request of the app
 * (`http({ problemDetails: true })`), or the routes whose endpoint opted in
 * with `.problemDetails()`, by `METHOD route`.
 *
 * It is read only on the error path: a request that does not fail never
 * consults it.
 */
export type ProblemScope = true | ReadonlySet<string>;

/** The key of an opted-in route in a {@link ProblemScope}. */
export function problemRouteKey(method: string, route: string): string {
  // The route as the router records it, which a request's context carries.
  const path = route === '' ? '/' : route[0] === '/' ? route : `/${route}`;
  return `${method} ${path.trim()}`;
}

/** Whether the error of the request `context` serves answers problem details. */
export function answersProblemDetails(scope: ProblemScope | undefined, context: HttpRequestContext): boolean {
  if (scope === undefined) return false;
  if (scope === true) return true;
  const route = context.route;
  if (route === undefined) return false;
  // An implicit HEAD is served by the GET route.
  return scope.has(problemRouteKey(context.method, route)) || (context.method === 'HEAD' && scope.has(`GET ${route}`));
}

/** The fields the default envelope adds to an exception's response, which problem details carry as its own members. */
const ENVELOPE_FIELDS = new Set(['statusCode', 'message', 'error']);

/**
 * Projects `e` into problem details. A body `ctx.error` declared goes out
 * whole, every member as declared, with `type`, `title` and `status` added
 * where it does not declare them. For any other exception, its message is
 * `detail` unless it only repeats the title, and the other fields of its
 * response object become extension members beside the answered `status`.
 * Under a first-party client contract they stay in `details` beside the
 * stable `code` and the `message`, the members its clients read.
 */
export function problemDetailsBody(e: HttpException, status: number, firstParty: boolean): ProblemDetails {
  const title = getHttpStatusText(status) ?? e.name;
  if (!firstParty && e instanceof DeclaredErrorException && isRecord(e.body)) {
    // A declared body goes out whole, each of its members as declared; only
    // the problem members it does not declare itself are added.
    const problem: Record<string, unknown> = { type: 'about:blank', title, status, ...e.body };
    if (problem['status'] === undefined) problem['status'] = status;
    return problem as ProblemDetails;
  }
  const members: Record<string, unknown> = {};
  let hasMembers = false;
  const response = e.getResponse();
  if (typeof response === 'object' && response !== null && !Array.isArray(response)) {
    for (const [key, value] of Object.entries(response)) {
      if (ENVELOPE_FIELDS.has(key)) continue;
      members[key] = value;
      hasMembers = true;
    }
  }
  const detail = e.message && e.message !== title ? { detail: e.message } : {};
  if (firstParty) {
    return {
      type: 'about:blank',
      title,
      status,
      ...detail,
      code: stableWireCode(e.code, status),
      // The provider's own prose, which a first-party client may carry.
      message: e.message,
      ...(hasMembers ? { details: members } : {}),
    };
  }
  return { type: 'about:blank', title, ...detail, ...members, status };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/** A problem details answer of `status`; a declared body may carry another `status` member of its own. */
export function problemResponse(status: number, body: ProblemDetails, headers?: Record<string, string>): HttpResponse {
  // Built as JSON, so the answer keeps its data for the code that reads it
  // (a refused Connect stream reads the detail), then typed as problem details.
  return HttpResponse.json(body, { status, headers: { ...headers } }).setHeader('Content-Type', PROBLEM_JSON);
}

/** The problem details of a status the framework answers on its own, such as an unmatched route. */
export function statusProblem(status: number, detail?: string): ProblemDetails {
  const title = getHttpStatusText(status) ?? `HTTP ${status}`;
  return { type: 'about:blank', title, status, ...(detail && detail !== title ? { detail } : {}) };
}

/** The problem scope of each server an app serves, read only when a request is refused. */
const SCOPES = new WeakMap<object, ProblemScope>();

/** Records the problem scope of the requests `server` serves. */
export function registerProblemScope(server: object, scope: ProblemScope): void {
  SCOPES.set(server, scope);
}

/**
 * A refusal the framework writes itself (authentication, CSRF, origin, rate
 * limit, timeout): problem details with `detail` when the app or the route
 * opted in, otherwise `body` as JSON, as ever. A response the application
 * builds itself never goes through it, so it leaves as written.
 */
export function refusal(
  context: HttpRequestContext | undefined,
  status: number,
  body: unknown,
  detail?: string,
  headers?: Record<string, string>,
): HttpResponse {
  const scope = context?.server === undefined ? undefined : SCOPES.get(context.server);
  if (context !== undefined && answersProblemDetails(scope, context)) {
    return problemResponse(status, statusProblem(status, detail), headers);
  }
  return HttpResponse.json(body, headers === undefined ? { status } : { status, headers });
}
