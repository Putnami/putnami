import { AsyncResource } from 'node:async_hooks';
import { useLogger } from '@putnami/runtime';

/** One request waiting on its deadline in a {@link RequestDeadlines} queue. */
/*
 * The members a queued entry holds under symbols: the request context is an
 * entry, and its string keys are the handler's to write.
 */
export const DEADLINE_AT: unique symbol = Symbol('deadlineAt');
export const DEADLINE_EXPIRE: unique symbol = Symbol('deadlineExpire');
export const DEADLINE_PREV: unique symbol = Symbol('deadlinePrev');
export const DEADLINE_NEXT: unique symbol = Symbol('deadlineNext');
export const DEADLINE_QUEUED: unique symbol = Symbol('deadlineQueued');

export interface RequestDeadline {
  /**
   * When the request expires, on the `performance.now()` clock; set when it is
   * queued. A generated route's context holds its arrival there until then.
   */
  [DEADLINE_AT]: number;
  /** Called, as a method of the entry, when the deadline passes first. */
  [DEADLINE_EXPIRE](): void;
  [DEADLINE_PREV]: RequestDeadline | undefined;
  [DEADLINE_NEXT]: RequestDeadline | undefined;
  [DEADLINE_QUEUED]: boolean;
}

/**
 * The deadlines of the requests one server serves. Every request gets the same
 * timeout, so the deadlines expire in the order the requests arrived: a list
 * kept in arrival order is kept in deadline order, and one timer, armed for its
 * head, serves every request. Adding and removing a request is O(1) and costs
 * no timer of its own.
 */
export class RequestDeadlines {
  private head: RequestDeadline | undefined;
  private tail: RequestDeadline | undefined;
  private timer: ReturnType<typeof setTimeout> | undefined;

  constructor(readonly timeoutMs: number) {}

  /**
   * Queues an entry the caller owns, such as the request itself, so queuing
   * allocates nothing: it expires `timeoutMs` after `from` (now by default,
   * or when the request arrived, on the `performance.now()` clock) unless
   * removed first. An entry never expires before the one queued ahead of it,
   * so the queue stays in deadline order.
   */
  enqueue(entry: RequestDeadline, from: number = performance.now()): void {
    const at = from + this.timeoutMs;
    const tail = this.tail;
    entry[DEADLINE_AT] = tail !== undefined && tail[DEADLINE_AT] > at ? tail[DEADLINE_AT] : at;
    entry[DEADLINE_PREV] = tail;
    entry[DEADLINE_NEXT] = undefined;
    entry[DEADLINE_QUEUED] = true;
    if (tail) {
      tail[DEADLINE_NEXT] = entry;
    } else {
      this.head = entry;
    }
    this.tail = entry;
    if (this.timer === undefined) {
      this.arm(entry[DEADLINE_AT]);
    }
  }

  /** Removes a request that answered before its deadline. Removing it twice does nothing. */
  remove(entry: RequestDeadline): void {
    if (!entry[DEADLINE_QUEUED]) return;
    entry[DEADLINE_QUEUED] = false;
    if (entry[DEADLINE_PREV]) {
      entry[DEADLINE_PREV][DEADLINE_NEXT] = entry[DEADLINE_NEXT];
    } else {
      this.head = entry[DEADLINE_NEXT];
    }
    if (entry[DEADLINE_NEXT]) {
      entry[DEADLINE_NEXT][DEADLINE_PREV] = entry[DEADLINE_PREV];
    } else {
      this.tail = entry[DEADLINE_PREV];
    }
    entry[DEADLINE_PREV] = undefined;
    entry[DEADLINE_NEXT] = undefined;
  }

  /** The number of requests still waiting on their deadline. */
  get size(): number {
    let size = 0;
    for (let entry = this.head; entry; entry = entry[DEADLINE_NEXT]) size++;
    return size;
  }

  /**
   * Arms the timer in the async context the queue was built in, never in the
   * context of the request that queued: a request's 408 teardown must not
   * run in another request's context, nor the timer keep that context alive.
   */
  private readonly arm = AsyncResource.bind((at: number): void => {
    // A removed head leaves the timer armed for its deadline: when it fires,
    // the sweep finds the next live head and arms again for it.
    this.timer = setTimeout(this.sweep, Math.max(1, Math.ceil(at - performance.now())));
    // The server keeps the process alive; the timer never has to.
    (this.timer as { unref?: () => void }).unref?.();
  });

  private readonly sweep = (): void => {
    this.timer = undefined;
    const now = performance.now();
    while (this.head !== undefined && this.head[DEADLINE_AT] <= now) {
      const entry = this.head;
      this.remove(entry);
      try {
        entry[DEADLINE_EXPIRE]();
      } catch (error) {
        // One expiry that fails must not keep the next requests from theirs.
        useLogger('http').error('Request deadline expiry failed', error);
      }
    }
    if (this.head !== undefined) {
      this.arm(this.head[DEADLINE_AT]);
    }
  };
}

/**
 * A controller that also aborts when its source signal aborts, with the
 * source's reason. It listens to the source as an event listener object
 * (`handleEvent`), so following the source costs no closure and no listener
 * options: the cheapest form Bun offers for a signal that ends on either cause.
 * It never needs releasing: it follows a served request for that request's
 * whole life. `SignalLink` (`./signal-link.ts`) is its form for work that
 * settles before its sources end.
 */
export class LinkedAbortController extends AbortController {
  private readonly source: AbortSignal;

  constructor(source: AbortSignal) {
    super();
    this.source = source;
  }

  /** Starts following the source: aborts now when it already aborted. */
  follow(): void {
    if (this.source.aborted) {
      this.abort(this.source.reason);
    } else {
      this.source.addEventListener('abort', this);
    }
  }

  /** The source aborted: abort with its reason. */
  handleEvent(): void {
    this.abort(this.source.reason);
  }
}
