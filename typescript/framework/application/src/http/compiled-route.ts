import type { HttpRequestContext, HttpRequestContextInternal } from './http-context.type';
import type { HttpMiddleware } from './http-middleware.type';
import type { HttpResponse } from './http-response';
import { type FixedJsonHeaders, type MiddlewareForm, middlewareFormOf } from './middleware-form';
import type { RouteHandler } from './route.type';

/**
 * What a compiled route's middlewares answer: at once, or through a promise.
 * A native `Response` is the answer of a JSON value that no form changes
 * after the handler (see {@link RouteContinuation.native}).
 */
export type CompiledAnswer = HttpResponse | Response | undefined | Promise<HttpResponse | Response | undefined>;

/**
 * Where the handler of a compiled route hands its answer, or the error past
 * its own answer, with the request's context: one continuation may serve
 * every request of a route. `A` is what it makes of them.
 */
export interface RouteContinuation<A = CompiledAnswer> {
  /**
   * Whether nothing reads or changes the answer once the handler gave it: a
   * JSON value is then answered with its native `Response`, built with
   * `Response.json` and a shared init, and `answered` takes it in place of an
   * `HttpResponse`.
   */
  readonly native?: boolean;
  /**
   * The headers the route's forms answer a JSON value with, when they are
   * known at start by the request's scheme and no form does anything else per
   * request (see `fixedJsonEffects`): a JSON value is then answered with its
   * native `Response` and these headers, as the forms would answer it, and
   * `answered` takes it in place of an `HttpResponse`.
   */
  readonly jsonHeaders?: FixedJsonHeaders;
  answered(ctx: HttpRequestContextInternal, response: HttpResponse | Response | undefined): A;
  failed(ctx: HttpRequestContextInternal, error: unknown): A;
}

/** Runs a compiled route's handler and hands its answer on; see `HttpDispatcher.runRoute`. */
export interface RouteDispatcher {
  runRoute<A>(
    ctx: HttpRequestContextInternal,
    handler: RouteHandler<HttpRequestContext>,
    continuation: RouteContinuation<A>,
  ): A | Promise<Awaited<A>>;
}

/**
 * The forms of `middlewares`, in order, when every one has a form; otherwise
 * the reason the route keeps the middleware chain.
 */
export function compiledForms(
  middlewares: readonly HttpMiddleware[],
): { readonly forms: readonly MiddlewareForm<unknown>[] } | { readonly reason: string } {
  const forms: MiddlewareForm<unknown>[] = [];
  for (let i = 0; i < middlewares.length; i++) {
    const form = middlewareFormOf(middlewares[i]);
    if (form === undefined) {
      const name = middlewares[i].name;
      return {
        reason: `middleware ${i + 1} of ${middlewares.length} (${name || 'anonymous'}) has no synchronous form`,
      };
    }
    forms.push(form);
  }
  return { forms };
}

/**
 * Whether a route served through `forms` can take the native answer of its
 * handler's JSON value: no form leaves, so none reads or changes the answer.
 */
export function nativeForms(forms: readonly MiddlewareForm<unknown>[]): boolean {
  for (let i = 0; i < forms.length; i++) if (forms[i].leave !== undefined) return false;
  return true;
}

/** The state of a form that let the request pass: it runs no other hook. */
const PASSED: unique symbol = Symbol('passed');

/** The states of a request no form entered with a state: read only, never written. */
const NO_STATES: unknown[] = [];

/** The forms whose PASSED a request keeps in its bits. */
const PASSED_BITS = 30;

/**
 * One request on a compiled route: it runs `forms`, the first outermost,
 * around the route's handler, as the middleware chain built from the same
 * forms would. Each form's `passes`, `answer` and `enter` run outermost
 * first, then the handler, then each `leave` innermost first, in one
 * continuation. An error goes to the `fail` of the forms outside the one that
 * threw it, then becomes the request's answer through `answerError`, as an
 * error that escapes the chain does. The answer comes back at once when no
 * hook and no handler answered through a promise.
 */
export class CompiledRequest<E> implements RouteContinuation {
  /**
   * The state each form entered with, built only once a form enters with
   * one: a request whose forms pass or only leave builds none.
   */
  private states: unknown[] = NO_STATES;
  /** Bit `i` set: form `i` passed, for the first {@link PASSED_BITS} forms; a later one keeps PASSED in {@link states}. */
  private passed = 0;

  constructor(
    private readonly ctx: HttpRequestContextInternal,
    private readonly forms: readonly MiddlewareForm<unknown>[],
    /** Passed back to `answerError` as it is: what the caller needs to answer an error. */
    private readonly served: E,
    private readonly answerError: (
      ctx: HttpRequestContextInternal,
      served: E,
      error: unknown,
    ) => HttpResponse | Promise<HttpResponse>,
    /** No form leaves: the handler's JSON value is answered natively (see {@link nativeForms}). */
    readonly native = false,
  ) {}

  /** The state form `i` entered with, or PASSED. */
  private stateOf(i: number): unknown {
    if (i < PASSED_BITS && (this.passed & (1 << i)) !== 0) return PASSED;
    return this.states[i];
  }

  /** Records the state form `i` entered with, or PASSED. */
  private setState(i: number, state: unknown): void {
    if (state === PASSED && i < PASSED_BITS) {
      this.passed |= 1 << i;
      return;
    }
    if (this.states === NO_STATES) {
      if (state === undefined) return;
      this.states = new Array(this.forms.length);
    }
    this.states[i] = state;
  }

  /** Runs the forms, and `handler` inside them through `dispatcher`, which hands its answer to this request. */
  run(dispatcher: RouteDispatcher, handler: RouteHandler<HttpRequestContext>): CompiledAnswer {
    const { ctx, forms } = this;
    let depth = 0;
    let early: HttpResponse | Promise<HttpResponse | undefined> | undefined;
    try {
      for (; depth < forms.length; depth++) {
        const form = forms[depth];
        if (form.passes?.(ctx)) {
          this.setState(depth, PASSED);
          continue;
        }
        if (form.answer !== undefined) {
          early = form.answer(ctx);
          if (early !== undefined) break;
        }
        if (form.enter !== undefined) this.setState(depth, form.enter(ctx));
      }
    } catch (error) {
      return this.fail(depth, error);
    }
    // An early answer leaves the forms outside the one that gave it, after
    // the hooks above: what fails from here is not theirs to fail twice.
    if (early !== undefined) {
      if (!(early instanceof Promise)) return this.unwind(depth, early);
      const at = depth;
      return early.then(
        (response) => this.unwind(at, response),
        (error: unknown) => this.fail(at, error),
      );
    }
    return dispatcher.runRoute(ctx, handler, this);
  }

  answered(_ctx: HttpRequestContextInternal, response: HttpResponse | Response | undefined): CompiledAnswer {
    // A native answer only comes back when no form leaves: none reads it.
    if (response instanceof Response) return response;
    return this.unwind(this.forms.length, response);
  }

  failed(_ctx: HttpRequestContextInternal, error: unknown): CompiledAnswer {
    return this.fail(this.forms.length, error);
  }

  /**
   * The answer of the first `depth` forms once the part inside them answered
   * `response`: each leaves, innermost first. One that throws hands the error
   * to the forms outside it.
   */
  private unwind(depth: number, response: HttpResponse | undefined): CompiledAnswer {
    const { ctx, forms } = this;
    let answer = response;
    let i = depth - 1;
    try {
      for (; i >= 0; i--) {
        const state = this.stateOf(i);
        const leave = forms[i].leave;
        if (state !== PASSED && leave !== undefined) answer = leave(ctx, answer, state);
      }
    } catch (error) {
      return this.fail(i, error);
    }
    return answer;
  }

  /**
   * The error that escaped the part inside the first `depth` forms: each of
   * them sees it, innermost first, then it becomes the request's answer.
   */
  private fail(depth: number, error: unknown): HttpResponse | Promise<HttpResponse> {
    const { ctx, forms } = this;
    let current = error;
    for (let i = depth - 1; i >= 0; i--) {
      const state = this.stateOf(i);
      const onFail = forms[i].fail;
      if (state === PASSED || onFail === undefined) continue;
      try {
        onFail(ctx, current, state);
      } catch (thrown) {
        current = thrown;
      }
    }
    return this.answerError(ctx, this.served, current);
  }
}
