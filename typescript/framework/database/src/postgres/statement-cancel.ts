/**
 * Cancelling a statement the server may not have read yet.
 *
 * `Bun.SQL`'s `Query.cancel()` sends one CancelRequest, on a connection of its
 * own, and never sends another: a second call returns at once. PostgreSQL
 * drops a CancelRequest that arrives while the backend has not read the
 * statement yet ("Query cancel is supposed to be a no-op when there is no
 * query in progress", postgres.c), and the statement then runs to its end. A
 * request whose client leaves within milliseconds of the statement being sent
 * (the client sweep of `@putnami/application` cancels 5 to 10 ms after it)
 * loses that race on a loaded machine.
 *
 * {@link cancelStatement} cancels a sent driver query and, until the query
 * settles, sends the cancel again, at growing intervals: once the backend
 * runs the statement, the next CancelRequest stops it, and the query settles
 * with SQLSTATE 57014. A CancelRequest that arrives once the backend is idle
 * is a no-op. It allocates only at the cancel: a statement that settles
 * normally pays nothing.
 *
 * A CancelRequest stops what the backend runs, not one statement: on a pool
 * member that other operations share, a re-send could stop the statement of
 * another request queued behind this one. A member's {@link CancelGate}
 * keeps new operations off the member while its statement is being
 * cancelled, and a re-send goes only while that statement is the only
 * operation on it.
 *
 * The first re-send waits {@link CANCEL_RESEND_FIRST_MS}: a call of the
 * handle while the previous CancelRequest's connection is still open makes
 * `Bun.SQL` give the query up unanswered (ERR_POSTGRES_QUERY_CANCELLED), and
 * no later call sends anything. On a local server, a re-send 2 ms after the
 * first cancel did; one 5 ms after it went through. On a loaded machine the
 * event loop can send both at once, and both can reach the backend before it
 * runs the statement. A query given up that way retires its member: see
 * {@link isDriverCancel}.
 *
 * The backend still runs the statement the driver gave up. With a gate that
 * can cancel it from another connection ({@link CancelGate.cancelBackend}),
 * the cancel goes on that way, at the same intervals, until that backend is
 * gone: the retired member closes its connection, so the backend ends once
 * the statement ended.
 *
 * The CancelRequest is sent again through the driver query's native handle,
 * whose `cancel()` sends one each time it is called: `Bun.SQL` keeps it under
 * the query's own `Symbol(handle)` key. A test pins it against `Bun.SQL`
 * itself, counting the CancelRequests a fake server receives; a driver query
 * that holds no such handle is cancelled once, as before.
 */

/** The intervals between two cancels of one statement, in milliseconds: the first re-send, then doubling up to the last. */
export const CANCEL_RESEND_FIRST_MS = 50;
export const CANCEL_RESEND_MAX_MS = 1000;
/** How many times a statement's cancel is sent again, at most: about twelve seconds of re-sends. */
export const CANCEL_RESENDS = 16;

/**
 * What a pool member tells the cancel of one of its statements: `hold` keeps
 * new operations off the member until `release`, and `sole` says whether
 * the statement is the only operation on it.
 */
export interface CancelGate {
  hold(): void;
  release(): void;
  sole(): boolean;
  /**
   * Cancels, from another connection, the statement the backend of the
   * member's connection runs, once the driver gave the statement up and the
   * member retired: true while that backend lives, false once it is gone, or
   * when no cancel can go (another operation uses the member, or its backend
   * is unknown). It never rejects. Absent where the pool cannot do it.
   */
  cancelBackend?(): Promise<boolean>;
}

/** A driver query as {@link cancelStatement} reads it. */
export interface CancellableQuery {
  cancel(): unknown;
  then?: unknown;
}

/** Runs `fn` after `ms` milliseconds; a test seam. The timer never holds the process open. */
export type CancelScheduler = (fn: () => void, ms: number) => void;

const defaultScheduler: CancelScheduler = (fn, ms) => {
  const timer = setTimeout(fn, ms) as { unref?: () => void };
  timer.unref?.();
};

/** The key `Bun.SQL` keeps a query's native handle under, once found. */
let handleKey: symbol | undefined;

/**
 * The function that sends `query`'s cancel again: its native handle's
 * `cancel`, or undefined when the query holds no handle.
 */
export function resendOf(query: object): (() => void) | undefined {
  let key = handleKey;
  if (key === undefined || !Object.hasOwn(query, key)) {
    key = Object.getOwnPropertySymbols(query).find((symbol) => symbol.description === 'handle');
    if (key === undefined) return undefined;
  }
  const handle = (query as Record<symbol, unknown>)[key] as { cancel?: unknown } | null | undefined;
  if (handle === null || typeof handle !== 'object' || typeof handle.cancel !== 'function') return undefined;
  handleKey = key;
  const cancel = handle.cancel as () => void;
  return () => cancel.call(handle);
}

/**
 * Cancels `query`, a driver query that was sent, and sends its cancel again
 * while it has not settled: after {@link CANCEL_RESEND_FIRST_MS}, then at
 * doubling intervals up to {@link CANCEL_RESEND_MAX_MS}, at most
 * {@link CANCEL_RESENDS} times. With the `gate` of the member it runs on, the
 * member takes no new operation until the re-sends end, and a re-send due
 * while another operation shares the member is skipped. Once the driver gave
 * the query up, the remaining re-sends go through the gate's
 * {@link CancelGate.cancelBackend}, until it answers false. Without a way to
 * send it again, or a promise to tell when it settled, the query is
 * cancelled once. It never throws.
 */
export function cancelStatement(
  query: CancellableQuery | undefined,
  gate?: CancelGate,
  schedule: CancelScheduler = defaultScheduler,
  resend: (() => void) | undefined = query === undefined ? undefined : resendOf(query),
): void {
  if (query === undefined) return;
  try {
    query.cancel();
  } catch {
    // A driver that cannot cancel leaves the statement to settle on its own.
    return;
  }
  if (resend === undefined || typeof query.then !== 'function') return;
  let settled = false;
  let held = false;
  /** Whether the driver gave the query up: the backend may still run the statement. */
  let dropped = false;
  const stop = (): void => {
    settled = true;
    if (held) {
      held = false;
      gate?.release();
    }
  };
  const failed = (error: unknown): void => {
    if (gate?.cancelBackend !== undefined && isDriverCancel(error)) dropped = true;
    else stop();
  };
  try {
    (query.then as (onfulfilled: () => void, onrejected: (error: unknown) => void) => unknown).call(
      query,
      stop,
      failed,
    );
  } catch {
    return;
  }
  if (gate !== undefined && !settled) {
    gate.hold();
    held = true;
  }
  let attempts = 0;
  let delay = CANCEL_RESEND_FIRST_MS;
  const next = (): void => {
    if (attempts < CANCEL_RESENDS) {
      delay = Math.min(delay * 2, CANCEL_RESEND_MAX_MS);
      schedule(again, delay);
    } else {
      // The budget is spent: the member takes operations again.
      stop();
    }
  };
  const again = (): void => {
    if (settled) return;
    attempts++;
    if (dropped) {
      // The driver gave the query up: the cancel goes from another
      // connection, until the backend that ran the statement is gone.
      let alive: Promise<boolean>;
      try {
        alive = (gate as Required<CancelGate>).cancelBackend();
      } catch {
        stop();
        return;
      }
      alive.then((running) => (running ? next() : stop()), stop);
      return;
    }
    try {
      // Another operation on the member: its statement may be the one the
      // backend runs, so this re-send waits for the next interval.
      if (gate === undefined || gate.sole()) resend();
    } catch {
      // The handle refused: the statement settles, if ever, on its own.
      attempts = CANCEL_RESENDS;
    }
    next();
  };
  schedule(again, delay);
}

/**
 * Whether `error` is the driver's own cancel, which `Bun.SQL` gives once it
 * dropped a query without the server's answer: the server may still run the
 * statement on that connection.
 */
export function isDriverCancel(error: unknown): boolean {
  return (
    typeof error === 'object' && error !== null && (error as { code?: unknown }).code === 'ERR_POSTGRES_QUERY_CANCELLED'
  );
}
