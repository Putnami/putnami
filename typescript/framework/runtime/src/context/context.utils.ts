import { AsyncLocalStorage } from 'node:async_hooks';
import type { Context } from './context.type';

// Use a globalThis key so that separate bundles (e.g. @putnami/runtime vs
// @putnami/runtime/inject) share the exact same AsyncLocalStorage instance.
// Without this, each bundled entry point gets its own module-level singleton
// and runInContext() / useContext() operate on different stores.
const GLOBAL_KEY = Symbol.for('__putnami_async_storage__');

/** The shared instance, once this copy read it: each run and read then skips the global lookup. */
let storage: AsyncLocalStorage<unknown> | undefined;

const getAsyncStorage = <C>(): AsyncLocalStorage<C> => {
  if (storage !== undefined) return storage as AsyncLocalStorage<C>;
  const g = globalThis as Record<symbol, AsyncLocalStorage<unknown> | undefined>;
  if (!g[GLOBAL_KEY]) {
    g[GLOBAL_KEY] = new AsyncLocalStorage<C>();
  }
  storage = g[GLOBAL_KEY];
  return storage as AsyncLocalStorage<C>;
};

/**
 * Runs `action` with `context` as the current context: `useContext()` and
 * `tryContext()` read it inside `action` and in everything `action` starts,
 * however asynchronous. Returns what `action` returns.
 */
export function runInContext<C extends Context, R = unknown>(
  context: C,
  action: (...args: unknown[]) => R | Promise<R>,
): R | Promise<R>;
/**
 * Runs `action(...args)` with `context` as the current context, as
 * `runInContext(context, () => action(...args))` does, without building that
 * closure: a caller that runs a function per request or per message passes
 * its arguments instead, for example `runInContext(context, handler, context)`.
 * The arguments are type-checked against `action`'s parameters. `runInContext`
 * is overloaded, so a stand-in typed against `typeof runInContext` declares its
 * parameter types.
 */
export function runInContext<C extends Context, A extends readonly unknown[], R>(
  context: C,
  action: (...args: A) => R | Promise<R>,
  ...args: A
): R | Promise<R>;
export function runInContext<C extends Context, R>(
  context: C,
  action: (...args: unknown[]) => R | Promise<R>,
  ...args: unknown[]
): R | Promise<R> {
  // Without arguments, the call AsyncLocalStorage optimizes best: no spread.
  // exception: the rest arguments of a caller that passes some; called without one, the JIT builds no array for them
  return args.length === 0 ? getAsyncStorage().run(context, action) : getAsyncStorage().run(context, action, ...args);
}

export function tryContext<C = unknown>(): C | undefined {
  return getAsyncStorage<C>().getStore();
}

export function useContext<C = unknown>(): C {
  const store = getAsyncStorage().getStore();
  if (!store) {
    throw new Error('useContext() called outside of runInContext(). Wrap your execution in runInContext().');
  }
  return store as C;
}
