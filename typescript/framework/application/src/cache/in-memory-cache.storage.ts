import { types } from 'node:util';
import type { CacheEntry, CacheStorage } from './cache-storage.interface';

/**
 * Objects verified deeply frozen. A frozen object cannot change, nor can the
 * frozen objects it reaches, so a verification holds for the object's life:
 * a value written once and read on every hit is walked once.
 */
const verifiedImmutable = new WeakSet<object>();

/**
 * Whether `object` is a plain object or array: an object with internal state,
 * such as a Map, a Date, an ArrayBuffer or a typed array, still changes through
 * its methods when frozen, whatever its prototype.
 */
function isPlain(object: object): boolean {
  const prototype = Object.getPrototypeOf(object);
  if (Array.isArray(object)) return prototype === Array.prototype && !types.isProxy(object);
  if (prototype !== Object.prototype && prototype !== null) return false;
  return !(
    types.isProxy(object) ||
    types.isMap(object) ||
    types.isSet(object) ||
    types.isWeakMap(object) ||
    types.isWeakSet(object) ||
    types.isDate(object) ||
    types.isRegExp(object) ||
    types.isAnyArrayBuffer(object) ||
    types.isArrayBufferView(object) ||
    types.isPromise(object) ||
    types.isBoxedPrimitive(object)
  );
}

/**
 * Whether no reader can mutate `value`: a primitive, or a frozen plain object
 * or array whose own properties are data properties with immutable values. A
 * getter can return a mutable object on each read, so an accessor property
 * fails the check. The walk is iterative: a deep value cannot overflow the
 * stack.
 */
function isImmutable(value: unknown): boolean {
  if (value === null || (typeof value !== 'object' && typeof value !== 'function')) return true;
  const seen = new Set<object>();
  const pending: unknown[] = [value];
  while (pending.length > 0) {
    const next = pending.pop();
    if (next === null || (typeof next !== 'object' && typeof next !== 'function')) continue;
    if (verifiedImmutable.has(next) || seen.has(next)) continue;
    if (!Object.isFrozen(next) || !isPlain(next)) return false;
    seen.add(next);
    for (const key of Reflect.ownKeys(next)) {
      const descriptor = Object.getOwnPropertyDescriptor(next, key);
      if (!descriptor || !('value' in descriptor)) return false;
      pending.push(descriptor.value);
    }
  }
  for (const object of seen) verifiedImmutable.add(object);
  return true;
}

/**
 * Deep-clone a cached value so callers cannot mutate the stored copy (and so
 * behavior matches the JSON-isolated disk layer). A value no reader can
 * mutate, a primitive or a deeply frozen plain object, is kept as it is: a copy
 * would protect nothing. Falls back to the original reference for values
 * `structuredClone` cannot handle (e.g. functions).
 */
function isolate<T>(value: T): T {
  try {
    if (isImmutable(value)) return value;
    return structuredClone(value);
  } catch {
    return value;
  }
}

export class InMemoryCacheStorage implements CacheStorage {
  private storage = new Map<string, CacheEntry<unknown>>();
  private readonly maxSize: number;
  private readonly compiledPatterns = new Map<string, RegExp>();
  /** The timer of the sweep steps, while some entry has a TTL. */
  private sweepTimer: ReturnType<typeof setInterval> | undefined;

  constructor(maxSize = 10_000) {
    this.maxSize = maxSize;
  }

  get<T>(key: string): Promise<CacheEntry<T> | undefined> {
    const entry = this.storage.get(key) as CacheEntry<T> | undefined;

    if (!entry) {
      return Promise.resolve(undefined);
    }

    // Check if entry has expired
    if (entry.expiresAt !== null && entry.expiresAt < Date.now()) {
      // Remove expired entry
      this.storage.delete(key);
      return Promise.resolve(undefined);
    }

    // Move to end for LRU ordering (Map preserves insertion order)
    this.storage.delete(key);
    this.storage.set(key, entry);

    // Return an isolated copy so a reader mutating the result cannot corrupt
    // the stored value (or any other reader's view of it).
    return Promise.resolve({ ...entry, value: isolate(entry.value) });
  }

  set<T>(key: string, value: T, ttl?: number): Promise<void> {
    // Delete first so re-insertion moves to end (LRU)
    this.storage.delete(key);

    // Evict oldest entry if at capacity
    if (this.storage.size >= this.maxSize) {
      const oldestKey = this.storage.keys().next().value;
      if (oldestKey !== undefined) {
        this.storage.delete(oldestKey);
      }
    }

    const expiresAt = ttl ? Date.now() + ttl : null;
    // Store an isolated copy so a producer mutating its reference after set()
    // cannot retroactively change the cached value.
    this.storage.set(key, { value: isolate(value), expiresAt });
    if (expiresAt !== null) this.startSweeping();
    return Promise.resolve();
  }

  /**
   * Release expired entries that no read reaches: a get drops an expired
   * entry it reads, but an entry nobody asks for again would otherwise stay
   * until maxSize evicts it. A pass reads every entry once, maxSize at most,
   * and holds no iterator after it: an iterator kept alive while reads move
   * their keys to the end would keep the map's old tables alive.
   * @returns Number of released entries, and of the entries left with a TTL
   */
  sweepExpired(now = Date.now()): { released: number; withTtl: number } {
    let released = 0;
    let withTtl = 0;
    for (const [key, entry] of this.storage) {
      if (entry.expiresAt === null) continue;
      if (entry.expiresAt < now) {
        this.storage.delete(key);
        released++;
      } else {
        withTtl++;
      }
    }
    return { released, withTtl };
  }

  /** Whether a sweep pass is scheduled: while some entry carries a TTL. */
  get sweeping(): boolean {
    return this.sweepTimer !== undefined;
  }

  /** Runs a sweep pass every SWEEP_INTERVAL_MS until no entry carries a TTL. */
  private startSweeping(): void {
    if (this.sweepTimer) return;
    this.sweepTimer = setInterval(() => {
      if (this.sweepExpired().withTtl === 0) {
        clearInterval(this.sweepTimer);
        this.sweepTimer = undefined;
      }
    }, InMemoryCacheStorage.SWEEP_INTERVAL_MS);
    // The sweep never keeps a process alive.
    this.sweepTimer.unref?.();
  }

  delete(key: string): Promise<void> {
    this.storage.delete(key);
    return Promise.resolve();
  }

  clear(): Promise<void> {
    this.storage.clear();
    return Promise.resolve();
  }

  /**
   * Get the number of cached entries (for testing/debugging)
   */
  size(): number {
    return this.storage.size;
  }

  /**
   * Delete all cache entries matching a glob pattern
   * Supports wildcards: * (any characters), ? (single character)
   * @returns Number of deleted entries
   */
  deletePattern(pattern: string): Promise<number> {
    // A pattern without a wildcard names one key: no need to test every key.
    if (!pattern.includes('*') && !pattern.includes('?')) {
      return Promise.resolve(this.storage.delete(pattern) ? 1 : 0);
    }
    const regex = this.globToRegex(pattern);
    let count = 0;

    for (const key of this.storage.keys()) {
      if (regex.test(key)) {
        this.storage.delete(key);
        count++;
      }
    }

    return Promise.resolve(count);
  }

  /**
   * Convert glob pattern to regular expression.
   * Compiled regexes are memoized to avoid recompilation for repeated
   * patterns. The memo is LRU-capped so dynamically built patterns
   * (e.g. derived from request data) cannot grow it without bound for
   * the lifetime of the process.
   */
  private globToRegex(pattern: string): RegExp {
    let re = this.compiledPatterns.get(pattern);
    if (re) {
      // Refresh recency: Map iteration order is insertion order.
      this.compiledPatterns.delete(pattern);
      this.compiledPatterns.set(pattern, re);
      return re;
    }
    const escaped = pattern
      .replace(/[.+^${}()|[\]\\]/g, '\\$&')
      .replace(/\*/g, '.*')
      .replace(/\?/g, '.');
    re = new RegExp(`^${escaped}$`);
    if (this.compiledPatterns.size >= InMemoryCacheStorage.MAX_COMPILED_PATTERNS) {
      const oldest = this.compiledPatterns.keys().next().value;
      if (oldest !== undefined) {
        this.compiledPatterns.delete(oldest);
      }
    }
    this.compiledPatterns.set(pattern, re);
    return re;
  }

  private static readonly MAX_COMPILED_PATTERNS = 256;

  /** Milliseconds between two sweep passes. */
  private static readonly SWEEP_INTERVAL_MS = 1000;
}
