import { tryContext } from '@putnami/runtime';
import type { QuerySpan } from './observability/database-tracing';
import type { MemberSharer, SharedMember } from './postgres/driver-pool';
import { normalizeError, type RunNow, type RunSettle } from './postgres/sql-query';
import { cancelStatement, isDriverCancel } from './postgres/statement-cancel';
import type { SqlQuery, SqlResult } from './sql-client';

/**
 * Error thrown when a SQL query is aborted due to a cancelled request.
 * Maps to PostgreSQL error code 57014 ("canceling statement due to user request").
 */
export class QueryAbortError extends Error {
  readonly code = '57014';

  constructor(message = 'Query aborted') {
    super(message);
    this.name = 'QueryAbortError';
  }
}

/**
 * The key an HTTP request context holds its abort hooks under, as
 * `@putnami/application` sets it (`REQUEST_ABORT_HOOKS`): whether the
 * request ended, and a listener called when it ends, without building the
 * request's AbortSignal.
 */
const REQUEST_ABORT_HOOKS = Symbol.for('putnami.request.abortHooks.v2');
// The key carries the version of the hooks' shape: a copy of
// `@putnami/application` that sets another shape (the string-named hooks under
// `putnami.request.abortHooks`) leaves this key unset, and a query follows the
// context's signal instead.

/*
 * The members of the hooks, under the `Symbol.for` keys
 * `@putnami/application` defines them with: the hooks are the request's
 * context, whose string keys are the handler's to write.
 */
const ABORTED: unique symbol = Symbol.for('putnami.request.aborted');
const ON_ABORT: unique symbol = Symbol.for('putnami.request.onAbort');
const OFF_ABORT: unique symbol = Symbol.for('putnami.request.offAbort');

interface RequestAbortHooks {
  [ABORTED](): boolean;
  [ON_ABORT](listener: () => void): void;
  [OFF_ABORT](listener: () => void): void;
}

/**
 * Whether the SQL layer follows the end of the request: `sql({ requestAbort })`,
 * true by default. Off, no helper of this module reads the request's signal.
 */
let requestAbort = true;

/** Sets whether the SQL layer follows the end of the request; `sql()` sets it at warmup. */
export function setRequestAbort(follow: boolean): void {
  requestAbort = follow;
}

/** What the abort helpers read of a context: its own signal, or the HTTP request's abort hooks. */
export type AbortContext = { signal?: AbortSignal; [REQUEST_ABORT_HOOKS]?: RequestAbortHooks };

/**
 * The request's abort hooks, unless the context carries a signal of its own:
 * a context derived with its own `signal` is governed by that signal, as the
 * ambient abort signal always governs cancellation. The HTTP request context
 * reads its signal through a getter, never an own property.
 */
function requestHooksOf(context: AbortContext | undefined): RequestAbortHooks | undefined {
  if (context === undefined || Object.hasOwn(context, 'signal')) return undefined;
  return context[REQUEST_ABORT_HOOKS];
}

/**
 * Read the AbortSignal from the current async context.
 * Returns `undefined` outside a context or when no signal was set.
 */
export function useAbortSignal(): AbortSignal | undefined {
  const context = tryContext<{ signal?: AbortSignal }>();
  return context?.signal;
}

/**
 * Throw a `QueryAbortError` if the context signal is already aborted.
 * Safe to call at the start of any operation that should not begin after cancellation.
 * With `sql({ requestAbort: false })`, it reads no context and never throws.
 */
export function throwIfAborted(): void {
  if (requestAbort) throwIfAbortedIn(tryContext<AbortContext>());
}

/** The context of code that runs outside any: it carries no signal, no request and no transaction. */
const NO_CONTEXT: AbortContext = Object.freeze({});

/**
 * The async context, read once, for a caller that hands it on to the helpers
 * that take one (`throwIfAbortedIn`, `abortableQueryIn`, the query log):
 * outside any context, an empty one, so none of them reads it again.
 */
export function currentContext(): AbortContext {
  return tryContext<AbortContext>() ?? NO_CONTEXT;
}

/** {@link throwIfAborted} on a context its caller already read. */
export function throwIfAbortedIn(context: AbortContext | undefined): void {
  if (!requestAbort) return;
  const hooks = requestHooksOf(context);
  if (hooks !== undefined ? hooks[ABORTED]() : context?.signal?.aborted) {
    throw new QueryAbortError();
  }
}

/**
 * Wrap a pending query so it is cancelled when the context signal fires.
 *
 * - If the signal is already aborted, rejects without starting the query: a
 *   query runs only once something awaits it, so nothing is sent.
 * - Otherwise, on abort it calls `pending.cancel()`, which drops a query still
 *   waiting for a connection or sends a PostgreSQL protocol-level cancel
 *   request for a running one, sent again until it settles (see
 *   `cancelStatement`), and rejects at once with a `QueryAbortError`:
 *   the caller unwinds even when the connection is dead and the driver never
 *   settles the query.
 * - The listener is cleaned up once the query settles.
 *
 * Pass-through when there is no signal in the context, and with
 * `sql({ requestAbort: false })`.
 *
 * It starts the query in the call and adds no async frame: the promise it
 * returns is settled by the query, or rejected at the abort. It never throws;
 * every failure rejects.
 */
export function abortableQuery<T extends readonly any[]>(pending: SqlQuery<T>): Promise<SqlResult<T>> {
  return abortableQueryIn(pending, requestAbort ? tryContext<AbortContext>() : undefined);
}

/**
 * {@link abortableQuery} governed by `context`, the caller's `tryContext()`:
 * it reads no async context itself.
 */
export function abortableQueryIn<T extends readonly any[]>(
  pending: SqlQuery<T>,
  context: AbortContext | undefined,
): Promise<SqlResult<T>> {
  try {
    if (!requestAbort) context = undefined;
    const hooks = requestHooksOf(context);
    if (hooks !== undefined) {
      // Never await nor cancel a query refused here: cancel() on a query
      // nobody awaits rejects a promise without a reader, an unhandled rejection.
      if (hooks[ABORTED]()) return Promise.reject(new QueryAbortError());
      return hookedQuery(pending, hooks);
    }
    const signal = context?.signal;
    if (!signal) {
      return pending.then() as Promise<SqlResult<T>>;
    }
    if (signal.aborted) return Promise.reject(new QueryAbortError());
    return signalledQuery(pending, signal);
  } catch (error) {
    return Promise.reject(error);
  }
}

/**
 * `pending`, governed by `context` (the caller's `tryContext()`): at the
 * request's abort, it rejects at once with a `QueryAbortError` and calls
 * `cancel`; one listener, removed once `pending` settles. `pending` itself
 * when nothing governs it, and a rejection without waiting when the request
 * already ended. What `pending` settles with later is dropped.
 */
export function followAbort<T>(pending: Promise<T>, context: AbortContext | undefined, cancel: () => void): Promise<T> {
  const watched = requestAbort ? context : undefined;
  const hooks = requestHooksOf(watched);
  const signal = hooks === undefined ? watched?.signal : undefined;
  if (hooks === undefined && signal === undefined) return pending;
  if (hooks !== undefined ? hooks[ABORTED]() : signal?.aborted) {
    pending.catch(() => {});
    cancel();
    return Promise.reject(new QueryAbortError());
  }
  return new Promise<T>((resolve, reject) => {
    const settled = (): void => {
      if (hooks !== undefined) hooks[OFF_ABORT](onAbort);
      else signal?.removeEventListener('abort', onAbort);
    };
    const onAbort = (): void => {
      settled();
      reject(new QueryAbortError());
      cancel();
    };
    if (hooks !== undefined) hooks[ON_ABORT](onAbort);
    else signal?.addEventListener('abort', onAbort, { once: true });
    pending.then(
      (value) => {
        settled();
        resolve(value);
      },
      (error: unknown) => {
        settled();
        reject(error);
      },
    );
  });
}

/**
 * Runs `pending` under a request's abort hooks: one listener, removed once the
 * query settles, and no AbortSignal.
 */
function hookedQuery<T extends readonly any[]>(pending: SqlQuery<T>, hooks: RequestAbortHooks): Promise<SqlResult<T>> {
  let resolve!: (result: SqlResult<T>) => void;
  let reject!: (reason: unknown) => void;
  const answer = new Promise<SqlResult<T>>((resolveAnswer, rejectAnswer) => {
    resolve = resolveAnswer;
    reject = rejectAnswer;
  });
  const onAbort = (): void => {
    // Rejects before the cancel can settle the query, so the caller always
    // sees the abort. The query settles later, if ever, into the handlers below.
    reject(new QueryAbortError());
    pending.cancel();
  };
  pending.then(
    (result) => {
      hooks[OFF_ABORT](onAbort);
      resolve(result);
    },
    (error: unknown) => {
      hooks[OFF_ABORT](onAbort);
      reject(error);
    },
  );
  try {
    hooks[ON_ABORT](onAbort);
  } catch (error) {
    // The query runs already: the caller reads the failure through the answer,
    // and the query is stopped; it settles, if ever, into the handlers above.
    reject(error);
    pending.cancel();
  }
  return answer;
}

/** {@link hookedQuery} on the context's own signal. */
function signalledQuery<T extends readonly any[]>(pending: SqlQuery<T>, signal: AbortSignal): Promise<SqlResult<T>> {
  let resolve!: (result: SqlResult<T>) => void;
  let reject!: (reason: unknown) => void;
  const answer = new Promise<SqlResult<T>>((resolveAnswer, rejectAnswer) => {
    resolve = resolveAnswer;
    reject = rejectAnswer;
  });
  const onAbort = (): void => {
    reject(new QueryAbortError());
    pending.cancel();
  };
  pending.then(
    (result) => {
      signal.removeEventListener('abort', onAbort);
      resolve(result);
    },
    (error: unknown) => {
      signal.removeEventListener('abort', onAbort);
      reject(error);
    },
  );
  try {
    signal.addEventListener('abort', onAbort, { once: true });
  } catch (error) {
    reject(error);
    pending.cancel();
  }
  return answer;
}

/**
 * The resolving functions of the promise {@link AbortableStatement.answer}
 * builds, which it takes at once: one executor serves every statement, so
 * building the promise costs no closure.
 */
let capturedResolve: ((value: unknown) => void) | undefined;
let capturedReject: ((reason: unknown) => void) | undefined;
function captureResolvers(resolve: (value: unknown) => void, reject: (reason: unknown) => void): void {
  capturedResolve = resolve;
  capturedReject = reject;
}

/** What the answer of `statement` rejects with: `error`, or what its `failed` throws when it sees it. */
function failure(statement: { failed(error: unknown): void }, error: unknown): unknown {
  try {
    statement.failed(error);
  } catch (thrown) {
    return thrown;
  }
  return error;
}

/**
 * One statement sent through {@link RunNow} under the cancellation of
 * {@link abortableQuery}, in one object: the member it was sent on, which it
 * gives back once the driver settled, its settlement, its answer, its abort
 * listener and the driver's two continuations (the three functions it
 * makes), and what its caller makes of its result in {@link read} and sees of
 * its failure in {@link failed}. A caller extends it with those two, so a
 * statement and its reading are one object: no closure per statement.
 */
export abstract class AbortableStatement<R> implements RunSettle {
  query: { cancel(): unknown } | undefined = undefined;
  private done = false;
  /** The member the statement was sent on, its sharer and its span: see {@link hold}. */
  private sharer: MemberSharer | undefined = undefined;
  private member: SharedMember | undefined = undefined;
  private span: QuerySpan | undefined = undefined;
  private resolve: ((value: R) => void) | undefined = undefined;
  private reject: ((reason: unknown) => void) | undefined = undefined;
  /** The request's abort hooks, or the context's own signal, that {@link abortableRun} found. */
  private hooks: RequestAbortHooks | undefined = undefined;
  private signal: AbortSignal | undefined = undefined;
  /** The abort listener: rejects at once, then cancels the statement. */
  readonly onAbort = (): void => {
    if (this.done) return;
    this.done = true;
    // Rejects before the cancel can settle the statement, so the caller
    // always sees the abort. The cancel goes again until the statement settled.
    this.reject?.(failure(this, new QueryAbortError()));
    cancelStatement(this.query, this.member?.session.cancelGate);
  };

  /** What the answer settles with, made of the driver's result; what it throws rejects the answer. */
  abstract read(result: unknown): R;

  /**
   * Sees every error the answer rejects with, once, before it rejects: a
   * throw from {@link read}, the driver's error, the abort. What it throws
   * rejects instead.
   */
  abstract failed(error: unknown): void;

  /** The driver's result: the member goes back, then the answer settles. */
  readonly onResult = (result: unknown): void => {
    this.span?.end(result);
    if (this.gaveBack()) this.result(result);
  };

  /** The driver's error, normalized: the member goes back, then the answer rejects. */
  readonly onError = (error: unknown): void => {
    // A statement the driver dropped unanswered may still run on the
    // connection: its member never serves another statement.
    const discard = isDriverCancel(error);
    const reason = normalizeError(error);
    this.span?.fail(reason);
    if (this.gaveBack(discard)) this.error(reason);
  };

  hold(sharer: MemberSharer, member: SharedMember, span: QuerySpan | undefined): void {
    this.sharer = sharer;
    this.member = member;
    this.span = span;
  }

  /**
   * Gives back the member the statement was sent on. A release that throws
   * settles the answer with what it threw, in place of the outcome: false.
   */
  private gaveBack(discard = false): boolean {
    const sharer = this.sharer;
    // Given back once, whatever calls the continuations.
    this.sharer = undefined;
    try {
      sharer?.release(this.member as SharedMember, discard);
    } catch (releaseError) {
      this.error(normalizeError(releaseError));
      return false;
    }
    return true;
  }

  /** Governs the statement by `hooks`, else by `signal`. */
  governBy(hooks: RequestAbortHooks | undefined, signal: AbortSignal | undefined): void {
    this.hooks = hooks;
    this.signal = signal;
  }

  /** The promise the caller reads the statement through. */
  answer(): Promise<R> {
    const answer = new Promise<R>(captureResolvers as never);
    this.resolve = capturedResolve as (value: R) => void;
    this.reject = capturedReject;
    capturedResolve = undefined;
    capturedReject = undefined;
    return answer;
  }

  /** Listens to the request for the statement; a listener that cannot be added stops the statement. */
  listen(): void {
    try {
      if (this.hooks !== undefined) this.hooks[ON_ABORT](this.onAbort);
      else this.signal?.addEventListener('abort', this.onAbort, { once: true });
    } catch (error) {
      // The statement runs already: the caller reads the failure through the
      // answer, and the statement is stopped; its result, if any, is dropped.
      this.done = true;
      this.reject?.(failure(this, error));
      cancelStatement(this.query, this.member?.session.cancelGate);
    }
  }

  /** Settles the answer with what {@link read} makes of the driver's result. */
  private result(result: unknown): void {
    if (this.settled()) return;
    let value: R;
    try {
      value = this.read(result);
    } catch (error) {
      this.reject?.(failure(this, error));
      return;
    }
    this.resolve?.(value);
  }

  /** Rejects the answer with `error`. */
  private error(error: unknown): void {
    if (this.settled()) return;
    this.reject?.(failure(this, error));
  }

  /** The statement settled: its listener goes, and whether the answer was settled already. */
  private settled(): boolean {
    if (this.hooks !== undefined) this.hooks[OFF_ABORT](this.onAbort);
    else this.signal?.removeEventListener('abort', this.onAbort);
    if (this.done) return true;
    this.done = true;
    return false;
  }
}

/**
 * Sends a template statement through a datasource client's {@link RunNow}
 * under the cancellation {@link abortableQuery} gives a query, governed by
 * `context` (the caller's {@link tryContext}), and settles with what
 * `statement.read` makes of the driver's result: `undefined` when the client
 * sends nothing at once (the caller then takes the client's own path), else a
 * promise that adds no frame between the statement's result and `read`.
 *
 * - An aborted request rejects without sending anything.
 * - At the abort, it rejects at once with a `QueryAbortError` and cancels the
 *   statement; a result that comes later is dropped.
 * - One listener per statement, removed once the statement settled.
 *
 * `statement.failed` sees every error the promise rejects with, once, before
 * it rejects: a throw from `read`, the driver's error, the abort; what it
 * throws rejects instead. It never throws; every failure rejects. A statement
 * is sent once.
 */
export function abortableRun<R>(
  run: RunNow,
  strings: TemplateStringsArray,
  values: readonly unknown[],
  statement: AbortableStatement<R>,
  context: AbortContext | undefined,
): Promise<R> | undefined {
  try {
    const watched = requestAbort ? context : undefined;
    const hooks = requestHooksOf(watched);
    const signal = hooks === undefined ? watched?.signal : undefined;
    if (hooks !== undefined ? hooks[ABORTED]() : signal?.aborted) {
      return Promise.reject(failure(statement, new QueryAbortError()));
    }
    statement.governBy(hooks, signal);
    statement.query = run(strings, values, statement);
  } catch (error) {
    return Promise.reject(failure(statement, error));
  }
  if (statement.query === undefined) return undefined;
  const answer = statement.answer();
  statement.listen();
  return answer;
}
