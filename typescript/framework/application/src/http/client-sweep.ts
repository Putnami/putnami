import { useLogger } from '@putnami/runtime';
import type { RequestAbortHooks } from './http-context.builder';

/**
 * One request whose client a {@link ClientSweep} watches while the request
 * holds abort listeners and no listener on its client's signal yet.
 */
export interface SweptClient {
  /** Whether the client left: `req.signal.aborted`, read without a listener. */
  clientLeft(): boolean;
  /** The sweep saw the client leave: the request calls its abort listeners. */
  handleEvent(): void;
  /** The request held its listeners across a whole sweep interval: it listens to its client's signal from now on. */
  follow(): void;
  sweepPrev: SweptClient | undefined;
  sweepNext: SweptClient | undefined;
  /** The sweep tick the entry was added in; meaningful only while {@link swept}. */
  sweepTick: number;
  swept: boolean;
}

/**
 * The interval of the shared client sweep, in milliseconds. While a request
 * is on the sweep, a client that leaves is seen at the next tick: within one
 * interval, and later while the event loop is saturated, since a tick waits
 * for the callbacks ahead of it. The request leaves the sweep for one
 * listener on its client's signal at its second tick, once it held its abort
 * listeners for one to two intervals (5 to 10 ms); a client that leaves after
 * that is seen at once. Under the bench's saturating load a request is in
 * flight for about 1.7 ms, the wait for a pooled connection included, and 58
 * of 251 359 point reads held their statement until their second tick: 5 ms
 * keeps them off the listener. See `@putnami/database`'s ADR 0008.
 */
export const CLIENT_SWEEP_INTERVAL_MS = 5;

/**
 * Watches the clients of requests whose abort listeners are held, with one
 * timer for every request of the process instead of one listener on each
 * request's `req.signal`: in Bun, adding that listener costs about 2.5 µs a
 * request, reading `signal.aborted` about 0.08 µs.
 *
 * Every tick reads `clientLeft()` of each entry: a client that left gets its
 * request's listeners called. An entry still held at its second tick (added
 * before the previous tick, so held one to two intervals) gets the real
 * listener through `follow()`, so a long statement keeps an immediate
 * cancellation; a statement that ends before that never pays for it. The
 * timer runs only while an entry is held, never keeps the process alive, and
 * adding and removing an entry is O(1) and allocates nothing: the request is
 * its own list node.
 */
export class ClientSweep {
  private head: SweptClient | undefined = undefined;
  private tail: SweptClient | undefined = undefined;
  private timer: ReturnType<typeof setTimeout> | undefined = undefined;
  private ticks = 0;
  /**
   * The entry a running tick visits next. {@link remove} moves it on when a
   * listener the tick called removes that entry, so the walk never leaves
   * the list and no entry of the tick misses it.
   */
  private cursor: SweptClient | undefined = undefined;

  constructor(private readonly intervalMs: number = CLIENT_SWEEP_INTERVAL_MS) {}

  /** Watches `entry` from the next tick on. Adding an entry already watched does nothing. */
  add(entry: SweptClient): void {
    if (entry.swept) return;
    entry.swept = true;
    entry.sweepTick = this.ticks;
    entry.sweepPrev = this.tail;
    entry.sweepNext = undefined;
    if (this.tail !== undefined) {
      this.tail.sweepNext = entry;
    } else {
      this.head = entry;
    }
    this.tail = entry;
    if (this.timer === undefined) this.arm();
  }

  /** Stops watching `entry`. Removing it twice does nothing; the timer stops at its next tick once none is left. */
  remove(entry: SweptClient): void {
    if (!entry.swept) return;
    entry.swept = false;
    if (entry === this.cursor) this.cursor = entry.sweepNext;
    if (entry.sweepPrev !== undefined) {
      entry.sweepPrev.sweepNext = entry.sweepNext;
    } else {
      this.head = entry.sweepNext;
    }
    if (entry.sweepNext !== undefined) {
      entry.sweepNext.sweepPrev = entry.sweepPrev;
    } else {
      this.tail = entry.sweepPrev;
    }
    entry.sweepPrev = undefined;
    entry.sweepNext = undefined;
  }

  /** The number of entries watched. */
  get size(): number {
    let size = 0;
    for (let entry = this.head; entry !== undefined; entry = entry.sweepNext) size++;
    return size;
  }

  /** Whether the timer is armed. */
  get armed(): boolean {
    return this.timer !== undefined;
  }

  private arm(): void {
    this.timer = setTimeout(this.tick, this.intervalMs);
    // The server keeps the process alive; the sweep never has to.
    (this.timer as { unref?: () => void }).unref?.();
  }

  private readonly tick = (): void => {
    this.timer = undefined;
    const tick = ++this.ticks;
    try {
      let entry = this.head;
      while (entry !== undefined) {
        // A listener called below may remove or add entries: the cursor
        // follows a removal, and an entry added now goes to the tail.
        this.cursor = entry.sweepNext;
        // An entry added while this tick runs waits for the next one.
        if (entry.sweepTick < tick) {
          try {
            if (entry.clientLeft()) {
              this.remove(entry);
              entry.handleEvent();
            } else if (entry.sweepTick < tick - 1) {
              this.remove(entry);
              entry.follow();
            }
          } catch (error) {
            // One request that fails must not keep the next ones from their sweep.
            this.remove(entry);
            useLogger('http').error('Request client sweep failed', error);
          }
        }
        entry = this.cursor;
      }
    } finally {
      this.cursor = undefined;
      // Whatever threw, the entries left keep a timer, and only one: an entry
      // added by a listener of this tick may have armed it already.
      if (this.timer === undefined && this.head !== undefined) this.arm();
    }
  };
}

/** The sweep every server of the process shares. */
export const clientSweep = new ClientSweep();

/**
 * The abort hooks of one request, which follow its client: the
 * {@link clientSweep} watches the client while the request holds listeners,
 * and the request listens to `req.signal` once it held them for one to two
 * sweep intervals. A request served with no deadline has these hooks alone; a
 * request with a deadline extends them with its timeout.
 */
export class FollowedClient implements RequestAbortHooks, SweptClient {
  sweepPrev: SweptClient | undefined = undefined;
  sweepNext: SweptClient | undefined = undefined;
  sweepTick = 0;
  swept = false;
  /**
   * Whether the request follows its client for its abort listeners: one
   * listener on `req.signal`, added at its second tick of the shared
   * {@link clientSweep}, once it held them for one to two intervals.
   */
  private following = false;
  /**
   * The abort listener while the request holds one alone: the common case, a
   * request whose queries run one at a time, needs no set.
   */
  private listener: (() => void) | undefined = undefined;
  /** The abort listeners, in the order they came, once the request held two at once. */
  private listeners: Set<() => void> | undefined = undefined;
  /**
   * Whether the request read `req.signal`: Bun builds the signal on its first
   * read, about 0.2 µs, and a request whose statements all end within one
   * sweep interval never reads it.
   */
  protected signalRead = false;

  constructor(protected readonly req: Request) {}

  /**
   * Whether the request ended: its client left, as the sweep or the listener
   * on its signal saw. It does not build `req.signal` to look: a client that
   * left before a statement is seen by the {@link clientSweep} within one
   * interval once the statement holds a listener.
   */
  aborted(): boolean {
    return this.signalRead && this.req.signal.aborted;
  }

  /**
   * Calls `listener` once, when the request ends. On the client leaving:
   * within one interval of the shared {@link clientSweep} (later while the
   * event loop is saturated) while the request is on the sweep, which it
   * leaves once it held its listeners for one to two intervals; at once
   * afterwards.
   */
  onAbort(listener: () => void): void {
    // A short statement ends before its second sweep tick: no listener on the
    // client's signal, which costs Bun about 2.5 us a request.
    if (!this.following) clientSweep.add(this);
    if (this.listeners !== undefined) {
      this.listeners.add(listener);
    } else if (this.listener === undefined) {
      this.listener = listener;
    } else {
      this.listeners = new Set([this.listener, listener]);
      this.listener = undefined;
    }
  }

  offAbort(listener: () => void): void {
    if (this.listener === listener) {
      this.listener = undefined;
    } else {
      this.listeners?.delete(listener);
    }
    if (this.swept && this.listener === undefined && (this.listeners === undefined || this.listeners.size === 0)) {
      clientSweep.remove(this);
    }
  }

  /** Whether the client left, read for the {@link clientSweep} without a listener. */
  clientLeft(): boolean {
    this.signalRead = true;
    return this.req.signal.aborted;
  }

  /**
   * The request held its listeners until its second sweep tick: one listener
   * on the client's signal for every later one. A listener that could not be
   * added leaves the request to the sweep for its next statement.
   */
  follow(): void {
    this.signalRead = true;
    this.req.signal.addEventListener('abort', this, { once: true });
    this.following = true;
  }

  /** The client left. */
  handleEvent(): void {
    this.abortListeners();
  }

  /** Calls every abort listener the request holds, once: the request ended. */
  protected abortListeners(): void {
    clientSweep.remove(this);
    const one = this.listener;
    this.listener = undefined;
    const listeners = this.listeners;
    if (one !== undefined) {
      callAbortListener(one);
    }
    if (listeners === undefined || listeners.size === 0) return;
    const called = [...listeners];
    listeners.clear();
    for (const listener of called) {
      callAbortListener(listener);
    }
  }
}

/** Calls one abort listener of a request; what it throws is logged, and the others are still called. */
function callAbortListener(listener: () => void): void {
  try {
    listener();
  } catch (error) {
    useLogger().error('Request abort listener failed', error);
  }
}
