import { useLogger } from '@putnami/runtime';

/** One request waiting on its deadline in a {@link RequestDeadlines} queue. */
export interface RequestDeadline {
  /** When the request expires, on the `performance.now()` clock; set when it is queued. */
  expiresAt: number;
  /** Called, as a method of the entry, when the deadline passes first. */
  expire(): void;
  deadlinePrev: RequestDeadline | undefined;
  deadlineNext: RequestDeadline | undefined;
  deadlineQueued: boolean;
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
    entry.expiresAt = tail !== undefined && tail.expiresAt > at ? tail.expiresAt : at;
    entry.deadlinePrev = tail;
    entry.deadlineNext = undefined;
    entry.deadlineQueued = true;
    if (tail) {
      tail.deadlineNext = entry;
    } else {
      this.head = entry;
    }
    this.tail = entry;
    if (this.timer === undefined) {
      this.arm(entry.expiresAt);
    }
  }

  /** Removes a request that answered before its deadline. Removing it twice does nothing. */
  remove(entry: RequestDeadline): void {
    if (!entry.deadlineQueued) return;
    entry.deadlineQueued = false;
    if (entry.deadlinePrev) {
      entry.deadlinePrev.deadlineNext = entry.deadlineNext;
    } else {
      this.head = entry.deadlineNext;
    }
    if (entry.deadlineNext) {
      entry.deadlineNext.deadlinePrev = entry.deadlinePrev;
    } else {
      this.tail = entry.deadlinePrev;
    }
    entry.deadlinePrev = undefined;
    entry.deadlineNext = undefined;
  }

  /** The number of requests still waiting on their deadline. */
  get size(): number {
    let size = 0;
    for (let entry = this.head; entry; entry = entry.deadlineNext) size++;
    return size;
  }

  private arm(at: number): void {
    // A removed head leaves the timer armed for its deadline: when it fires,
    // the sweep finds the next live head and arms again for it.
    this.timer = setTimeout(this.sweep, Math.max(1, Math.ceil(at - performance.now())));
    // The server keeps the process alive; the timer never has to.
    (this.timer as { unref?: () => void }).unref?.();
  }

  private readonly sweep = (): void => {
    this.timer = undefined;
    const now = performance.now();
    while (this.head !== undefined && this.head.expiresAt <= now) {
      const entry = this.head;
      this.remove(entry);
      try {
        entry.expire();
      } catch (error) {
        // One expiry that fails must not keep the next requests from theirs.
        useLogger('http').error('Request deadline expiry failed', error);
      }
    }
    if (this.head !== undefined) {
      this.arm(this.head.expiresAt);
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
