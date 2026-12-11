import { useLogger } from '@putnami/runtime';

/**
 * One request whose client a {@link ClientSweep} watches while the request
 * holds abort listeners and no listener on its client's signal yet.
 */
/*
 * The members a swept entry holds under symbols: the request context is an
 * entry, and its string keys are the handler's to write.
 */
export const CLIENT_LEFT: unique symbol = Symbol('clientLeft');
export const CLIENT_GONE: unique symbol = Symbol('clientGone');
export const CLIENT_FOLLOW: unique symbol = Symbol('clientFollow');
export const SWEEP_PREV: unique symbol = Symbol('sweepPrev');
export const SWEEP_NEXT: unique symbol = Symbol('sweepNext');
export const SWEEP_TICK: unique symbol = Symbol('sweepTick');

/** The {@link SWEEP_TICK} of an entry no sweep watches. */
export const NOT_SWEPT = -1;

export interface SweptClient {
  /** Whether the client left: `req.signal.aborted`, read without a listener. */
  [CLIENT_LEFT](): boolean;
  /** The sweep saw the client leave: the request calls its abort listeners. */
  [CLIENT_GONE](): void;
  /** The request held its listeners across a whole sweep interval: it listens to its client's signal from now on. */
  [CLIENT_FOLLOW](): void;
  [SWEEP_PREV]: SweptClient | undefined;
  [SWEEP_NEXT]: SweptClient | undefined;
  /** The sweep tick the entry was added in, or {@link NOT_SWEPT} while no sweep watches it. */
  [SWEEP_TICK]: number;
}

/** Whether a sweep watches `entry`. */
export function isSwept(entry: SweptClient): boolean {
  return entry[SWEEP_TICK] !== NOT_SWEPT;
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
 * keeps them off the listener.
 */
export const CLIENT_SWEEP_INTERVAL_MS = 5;

/**
 * Watches the clients of requests whose abort listeners are held, with one
 * timer for every request of the process instead of one listener on each
 * request's `req.signal`: in Bun, adding that listener costs about 2.5 µs a
 * request, reading `signal.aborted` about 0.08 µs.
 *
 * Every tick reads `[CLIENT_LEFT]()` of each entry: a client that left gets its
 * request's listeners called. An entry still held at its second tick (added
 * before the previous tick, so held one to two intervals) gets the real
 * listener through `[CLIENT_FOLLOW]()`, so a long statement keeps an immediate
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
    if (entry[SWEEP_TICK] !== NOT_SWEPT) return;
    entry[SWEEP_TICK] = this.ticks;
    entry[SWEEP_PREV] = this.tail;
    entry[SWEEP_NEXT] = undefined;
    if (this.tail !== undefined) {
      this.tail[SWEEP_NEXT] = entry;
    } else {
      this.head = entry;
    }
    this.tail = entry;
    if (this.timer === undefined) this.arm();
  }

  /** Stops watching `entry`. Removing it twice does nothing; the timer stops at its next tick once none is left. */
  remove(entry: SweptClient): void {
    if (entry[SWEEP_TICK] === NOT_SWEPT) return;
    entry[SWEEP_TICK] = NOT_SWEPT;
    if (entry === this.cursor) this.cursor = entry[SWEEP_NEXT];
    if (entry[SWEEP_PREV] !== undefined) {
      entry[SWEEP_PREV][SWEEP_NEXT] = entry[SWEEP_NEXT];
    } else {
      this.head = entry[SWEEP_NEXT];
    }
    if (entry[SWEEP_NEXT] !== undefined) {
      entry[SWEEP_NEXT][SWEEP_PREV] = entry[SWEEP_PREV];
    } else {
      this.tail = entry[SWEEP_PREV];
    }
    entry[SWEEP_PREV] = undefined;
    entry[SWEEP_NEXT] = undefined;
  }

  /** The number of entries watched. */
  get size(): number {
    let size = 0;
    for (let entry = this.head; entry !== undefined; entry = entry[SWEEP_NEXT]) size++;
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
        this.cursor = entry[SWEEP_NEXT];
        // An entry added while this tick runs waits for the next one.
        if (entry[SWEEP_TICK] < tick) {
          try {
            if (entry[CLIENT_LEFT]()) {
              this.remove(entry);
              entry[CLIENT_GONE]();
            } else if (entry[SWEEP_TICK] < tick - 1) {
              this.remove(entry);
              entry[CLIENT_FOLLOW]();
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
