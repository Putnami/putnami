import type { HttpRequestContext, HttpRequestContextInternal } from './http-context.type';
import type { HttpMiddleware } from './http-middleware.type';
import type { HttpResponse } from './http-response';

/**
 * The synchronous form of a middleware: what it does around the inner chain,
 * as hooks with no `next` and no promise of their own. A request runs them in
 * this order:
 *
 * 1. `passes`: `true` leaves the request untouched; no other hook runs.
 * 2. `answer`: an answer (or a promise of one) ends the request there, as a
 *    middleware that returns without calling `next()`; the other hooks do not
 *    run, and the middlewares outside this one see that answer.
 * 3. `enter`: before the inner chain; what it returns is the request's state
 *    for `leave` and `fail`.
 * 4. `leave`: the inner chain answered; what it returns is the middleware's
 *    answer.
 * 5. `fail`: the inner chain failed; the error then goes on to the
 *    middlewares outside this one. An error `fail` throws replaces it.
 *
 * An error thrown by `answer`, `enter` or `leave` goes to the middlewares
 * outside this one, not to this one's `fail`, as an error thrown before
 * `next()` or in the continuation of its result would.
 *
 * {@link middlewareFromForm} builds the `(ctx, next)` middleware of a form,
 * so the middleware and its form cannot differ.
 */
export interface MiddlewareForm<S = undefined> {
  /**
   * The option that put the form on the server, as a generated route names
   * it on the line it emits, such as `http({ securityHeaders })`.
   */
  readonly option?: string;
  readonly passes?: (ctx: HttpRequestContext) => boolean;
  readonly answer?: (ctx: HttpRequestContext) => HttpResponse | Promise<HttpResponse | undefined> | undefined;
  readonly enter?: (ctx: HttpRequestContext) => S;
  readonly leave?: (ctx: HttpRequestContext, response: HttpResponse | undefined, state: S) => HttpResponse | undefined;
  readonly fail?: (ctx: HttpRequestContext, error: unknown, state: S) => void;
}

/**
 * The key a middleware carries its form under. `Symbol.for` keeps it readable
 * when generated routes and the root HTTP plugin resolve the framework from
 * two locations.
 */
const MIDDLEWARE_FORM = Symbol.for('putnami.http.middleware.form');

type FormedMiddleware = HttpMiddleware & { [MIDDLEWARE_FORM]?: MiddlewareForm<unknown> };

/** The form `middleware` was built from, or `undefined` when it has none. */
export function middlewareFormOf(middleware: HttpMiddleware): MiddlewareForm<unknown> | undefined {
  return (middleware as FormedMiddleware)[MIDDLEWARE_FORM];
}

/** Builds the middleware that runs `form` around `next()`, and records the form on it. */
export function middlewareFromForm<S>(form: MiddlewareForm<S>): HttpMiddleware {
  const { passes, answer, enter, leave, fail } = form;
  // No async frame of its own: the hooks run in the continuation of the inner
  // chain's promise.
  const middleware: HttpMiddleware = (ctx, next) => {
    if (passes?.(ctx)) return untouched(next);
    let state: S;
    try {
      if (answer !== undefined) {
        const early = answer(ctx);
        if (early !== undefined) return early instanceof Promise ? early : Promise.resolve(early);
      }
      state = (enter === undefined ? undefined : enter(ctx)) as S;
    } catch (error) {
      return Promise.reject(error);
    }
    let pending: Promise<HttpResponse | undefined>;
    try {
      pending = next();
    } catch (error) {
      if (fail !== undefined) {
        try {
          fail(ctx, error, state);
        } catch (thrown) {
          return Promise.reject(thrown);
        }
      }
      return Promise.reject(error);
    }
    // A middleware that broke its contract and returned a plain value still works.
    const inner = pending instanceof Promise ? pending : Promise.resolve(pending);
    if (leave === undefined && fail === undefined) return inner;
    return inner.then(
      leave === undefined ? undefined : (response) => leave(ctx, response, state),
      fail === undefined
        ? undefined
        : (error: unknown) => {
            fail(ctx, error, state);
            throw error;
          },
    );
  };
  (middleware as FormedMiddleware)[MIDDLEWARE_FORM] = form as MiddlewareForm<unknown>;
  return middleware;
}

/** The inner chain's answer, as a promise: a synchronous throw rejects, a plain value resolves. */
function untouched(next: () => Promise<HttpResponse | undefined>): Promise<HttpResponse | undefined> {
  try {
    const pending = next();
    return pending instanceof Promise ? pending : Promise.resolve(pending);
  } catch (error) {
    return Promise.reject(error);
  }
}

/**
 * The headers of a JSON answer once a form ran on it, when they depend on
 * nothing of the request but its scheme: `plain` for a plain HTTP request,
 * `secured` for an HTTPS one (the same headers when the scheme changes
 * nothing). Each holds the answer's `Content-Type` first.
 */
export interface FixedJsonHeaders {
  readonly plain: Headers;
  readonly secured: Headers;
}

/**
 * What a form does to a request whose answer is a JSON value known at start,
 * in place of its hooks.
 */
export interface FixedJsonEffect {
  /** The headers its `leave` answers with; none when it adds none. */
  readonly headers?: FixedJsonHeaders;
  /**
   * What it does on each such request, outside the request's async context,
   * when its hooks would have an effect no answer carries (a log record
   * counted): `false` when the request must run its hooks instead, before
   * this did anything.
   */
  readonly each?: () => boolean;
}

/**
 * What a form does, at a route whose matched handlers are `matched`, to a
 * JSON answer whose only header is its `Content-Type: application/json`:
 * `null` when it lets every request of that route pass, its effect when it is
 * known at start, or `undefined` when it depends on the request (the request
 * then runs the form).
 */
export type FixedJsonAnswer = (
  matched: HttpRequestContextInternal['__matchedHandlers'],
) => FixedJsonEffect | null | undefined;

/** `Symbol.for` keeps the mark readable across two copies of the framework. */
const FIXED_JSON_ANSWER = Symbol.for('putnami.http.middleware.form.fixedJsonAnswer');

type MarkedForm = MiddlewareForm<unknown> & { [FIXED_JSON_ANSWER]?: FixedJsonAnswer };

/**
 * Records on `form` what it does to a JSON answer known at start: a route
 * whose handler answers a literal then builds its whole answer at start, and
 * runs no hook of the form per request. A generated route also answers any
 * JSON value of its handler natively with the effects' headers, and skips the
 * form's `leave` for it, when {@link nativeJsonHeaders} gives them: no effect
 * has an `each`, or only that of a form whose `leave` reads the native answer,
 * which runs. Internal: only a form
 * whose hooks read nothing of the request but its matched handlers and its
 * scheme, and change nothing but the answer's headers and what its effect's
 * `each` does, carries it.
 */
export function markFixedJsonAnswer<S>(form: MiddlewareForm<S>, fixed: FixedJsonAnswer): MiddlewareForm<S> {
  (form as MarkedForm)[FIXED_JSON_ANSWER] = fixed;
  return form;
}

/** What `form` does to a JSON answer known at start, when it carries the mark. */
export function fixedJsonAnswerOf(form: MiddlewareForm<unknown>): FixedJsonAnswer | undefined {
  return (form as MarkedForm)[FIXED_JSON_ANSWER];
}

/** `Symbol.for` keeps the mark readable across two copies of the framework. */
const PASSES_AT_ROUTE = Symbol.for('putnami.http.middleware.form.passesAtRoute');

/**
 * Whether a form's `passes` answers `true` for every request of a route whose
 * matched handlers are `matched`, or `false` for every one: known at start.
 */
export type PassesAtRoute = (matched: HttpRequestContextInternal['__matchedHandlers']) => boolean;

/**
 * Records on `form` that its `passes` reads nothing of the request but its
 * matched handlers, which `passesAt` reads at start instead: a route compiled
 * at start then runs a `passes` that answers that constant, with no read of
 * the request. Internal: only a form whose `passes` reads the request's
 * matched handlers alone carries it.
 */
export function markPassesAtRoute<S>(form: MiddlewareForm<S>, passesAt: PassesAtRoute): MiddlewareForm<S> {
  (form as MarkedForm & { [PASSES_AT_ROUTE]?: PassesAtRoute })[PASSES_AT_ROUTE] = passesAt;
  return form;
}

/** Passes every request. */
const PASSES = (): boolean => true;
/** Passes no request. */
const RUNS = (): boolean => false;

/**
 * The form a route whose matched handlers are `matched` runs: `form` itself,
 * or, when it is marked by {@link markPassesAtRoute}, a form whose `passes`
 * answers what `passes` answers at that route, a constant, and whose other
 * hooks are `form`'s.
 */
export function formAtRoute<S>(
  form: MiddlewareForm<S>,
  matched: HttpRequestContextInternal['__matchedHandlers'],
): MiddlewareForm<S> {
  const passesAt = (form as MarkedForm & { [PASSES_AT_ROUTE]?: PassesAtRoute })[PASSES_AT_ROUTE];
  if (passesAt === undefined || form.passes === undefined) return form;
  return Object.freeze({ ...form, passes: passesAt(matched) ? PASSES : RUNS });
}

/** `Symbol.for` keeps the mark readable across two copies of the framework. */
const READS_NATIVE_ANSWER = Symbol.for('putnami.http.middleware.form.readsNativeAnswer');

/**
 * Records on `form` that its `leave` reads nothing of the answer but its
 * status, and returns the answer as it is: a generated route that answers a
 * JSON value natively with the headers of the forms' effects (see
 * {@link nativeJsonHeaders}) then runs this form's `leave` on that native
 * `Response`, whose status it reads, even when its effect has an `each`.
 * Internal: only a form whose `leave` reads `response.status` alone, and
 * whose effect on a JSON answer known at start adds no header, carries it.
 */
export function markReadsNativeAnswer<S>(form: MiddlewareForm<S>): MiddlewareForm<S> {
  (form as MarkedForm & { [READS_NATIVE_ANSWER]?: true })[READS_NATIVE_ANSWER] = true;
  return form;
}

/** Whether `form` reads only the status of the answer it leaves, and takes a native `Response` (see {@link markReadsNativeAnswer}). */
export function readsNativeAnswerOf(form: MiddlewareForm<unknown>): boolean {
  return (form as { [READS_NATIVE_ANSWER]?: true })[READS_NATIVE_ANSWER] === true;
}

/**
 * A symbol of this copy of the framework alone: a form marked by another copy
 * holds its request on that copy's contexts, which this copy's routes do not
 * build, so it keeps its state here.
 */
const KEEPS_NO_STATE = Symbol('putnami.http.middleware.form.keepsNoState');

/**
 * Records on `form` that its `enter` keeps what its `leave` and `fail` need
 * on the request's own context, and returns `undefined`: a generated route
 * then keeps no state of its own for it between the hooks, and an
 * asynchronous handler's continuations stay the route's own, built once.
 * Internal: only a form whose `leave` and `fail` read the request back when
 * their state is `undefined` carries it, and only one such form of a route
 * keeps no state (see {@link keepsNoStateOf}).
 */
export function markKeepsNoState<S>(form: MiddlewareForm<S>): MiddlewareForm<S> {
  (form as MarkedForm & { [KEEPS_NO_STATE]?: true })[KEEPS_NO_STATE] = true;
  return form;
}

/** `Symbol.for` keeps the mark readable across two copies of the framework: the form holds nothing on their contexts. */
const ENTER_KEEPS_NOTHING = Symbol.for('putnami.http.middleware.form.enterKeepsNothing');

/**
 * Records on `form` that what its `enter` returns is read by no other hook:
 * its `leave` and `fail` ignore their state. A generated route then keeps no
 * state for it, whatever the other forms of the route keep, and an
 * asynchronous handler's continuations stay the route's own, built once.
 * Internal: only a form whose `leave` and `fail` read no state carries it.
 */
export function markEnterKeepsNothing<S>(form: MiddlewareForm<S>): MiddlewareForm<S> {
  (form as MarkedForm & { [ENTER_KEEPS_NOTHING]?: true })[ENTER_KEEPS_NOTHING] = true;
  return form;
}

/**
 * Whether `form` keeps no state between its hooks at a route of `forms`: its
 * `enter` keeps nothing (see {@link markEnterKeepsNothing}), or it carries this
 * copy's mark and no other form of the route does (nor the same form
 * registered again), since two would hold the request under the same fields.
 */
export function keepsNoStateOf(form: MiddlewareForm<unknown>, forms: readonly MiddlewareForm<unknown>[]): boolean {
  if ((form as { [ENTER_KEEPS_NOTHING]?: true })[ENTER_KEEPS_NOTHING] === true) return true;
  if ((form as { [KEEPS_NO_STATE]?: true })[KEEPS_NO_STATE] !== true) return false;
  // Counted by position: one form registered twice is two forms of the route.
  let marked = 0;
  for (let i = 0; i < forms.length; i++) {
    if ((forms[i] as { [KEEPS_NO_STATE]?: true })[KEEPS_NO_STATE] === true) marked++;
  }
  return marked === 1;
}

/** What `forms` do together to a JSON answer known at start: its headers, and what one of them does per request. */
export interface FixedJsonEffects {
  readonly headers: FixedJsonHeaders;
  readonly each: (() => boolean) | undefined;
}

/**
 * What `forms` do to a JSON answer whose only header is `base`, its
 * `Content-Type`, at a route whose matched handlers are `matched`, when every
 * form's effect is known at start; `undefined` when one depends on the
 * request.
 */
export function fixedJsonEffects(
  forms: readonly MiddlewareForm<unknown>[],
  matched: HttpRequestContextInternal['__matchedHandlers'],
  base: Headers,
): FixedJsonEffects | undefined {
  let headers: FixedJsonHeaders | undefined;
  let each: (() => boolean) | undefined;
  for (let i = 0; i < forms.length; i++) {
    const fixed = fixedJsonAnswerOf(forms[i]);
    if (fixed === undefined) return undefined;
    const effect = fixed(matched);
    if (effect === undefined) return undefined;
    if (effect === null) continue;
    if (effect.headers !== undefined) {
      // A second form that adds headers would read those the first wrote, not a JSON answer's alone.
      if (headers !== undefined) return undefined;
      headers = effect.headers;
    }
    if (effect.each !== undefined) {
      // One alone: a second that refused would leave the first's effect done twice once the forms run.
      if (each !== undefined) return undefined;
      each = effect.each;
    }
  }
  return { headers: headers ?? { plain: base, secured: base }, each };
}

/**
 * The headers a generated route answers any JSON value of its handler with,
 * natively, at a route of `forms` whose matched handlers are `matched`: those
 * of the forms' effects, when every effect is known at start, and the form
 * whose effect does something per request, if any, reads only the status of
 * the native answer in its `leave` (see {@link markReadsNativeAnswer});
 * `undefined` otherwise, and the route answers through an `HttpResponse`.
 */
export function nativeJsonHeaders(
  forms: readonly MiddlewareForm<unknown>[],
  matched: HttpRequestContextInternal['__matchedHandlers'],
  base: Headers,
): FixedJsonHeaders | undefined {
  const effects = fixedJsonEffects(forms, matched, base);
  if (effects === undefined) return undefined;
  if (effects.each === undefined) return effects.headers;
  for (let i = 0; i < forms.length; i++) {
    const effect = (fixedJsonAnswerOf(forms[i]) as FixedJsonAnswer)(matched);
    if (effect?.each !== undefined && (effect.headers !== undefined || !readsNativeAnswerOf(forms[i]))) {
      return undefined;
    }
  }
  return effects.headers;
}
