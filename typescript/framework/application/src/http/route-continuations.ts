/**
 * The context a generated route carries for its continuations when the
 * server runs no async context (`http({ asyncContext: false })`).
 *
 * A continuation a promise calls gets the settled value alone. Without the
 * async context to read the request from, a continuation built once per route
 * needs the request carried to it some other way, or the route builds two
 * closures per request around it. `carry` attaches the route's shared
 * continuations inside an async context of its own, entered only for the
 * `then` that attaches them: the promise keeps that context for the
 * continuations, which read the request with `carried`. It is not the
 * application's async context: `useContext()` and `tryContext()` read nothing
 * there, and the handler and the forms run outside it.
 */

import { AsyncLocalStorage } from 'node:async_hooks';

/** The request each continuation `carry` attached reads. */
const carriedContexts = new AsyncLocalStorage<unknown>();

/*
 * What the next `attach` attaches: set just before `run` calls it, and taken
 * at once, so carrying a request builds no function. `run` calls its action
 * synchronously: no other request sets them in between.
 */
let pendingValue: PromiseLike<unknown> | undefined;
let pendingAnswered: ((settled: unknown) => unknown) | undefined;
let pendingFailed: ((error: unknown) => unknown) | undefined;

/** Attaches the pending continuations to the pending value, in the carried context. */
function attach(): Promise<unknown> {
  const value = pendingValue;
  const answered = pendingAnswered;
  const failed = pendingFailed;
  pendingValue = undefined;
  pendingAnswered = undefined;
  pendingFailed = undefined;
  return Promise.resolve(value).then(answered, failed);
}

/**
 * Attaches `answered` and `failed` to `value`, as `Promise.resolve(value).then`
 * does, with `context` carried for them: they read it with {@link carried}.
 */
export function carry<C, S, T>(
  context: C,
  value: PromiseLike<S>,
  answered: (settled: S) => T,
  failed: (error: unknown) => T,
): Promise<Awaited<T>> {
  pendingValue = value;
  pendingAnswered = answered as (settled: unknown) => unknown;
  pendingFailed = failed;
  return carriedContexts.run(context, attach) as Promise<Awaited<T>>;
}

/** In a continuation {@link carry} attached, the context it carried. */
export function carried<C>(): C {
  return carriedContexts.getStore() as C;
}
