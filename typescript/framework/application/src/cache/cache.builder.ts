import type { CacheStorage } from './cache-storage.interface';
import { DiskCacheStorage } from './disk-cache.storage';
import { InMemoryCacheStorage } from './in-memory-cache.storage';
import { LayeredCacheStorage } from './layered-cache.storage';

// Global cache storage instance (singleton)
// In development mode, use memory-only cache (no disk persistence) so
// changes are reflected immediately on server restart.
// In production, use layered cache with memory (fast) and disk (persistent).
const isDevelopment = process.env.NODE_ENV !== 'production';
let globalCacheStorage: CacheStorage = isDevelopment
  ? new InMemoryCacheStorage()
  : new LayeredCacheStorage([new InMemoryCacheStorage(), new DiskCacheStorage('app')]);

/**
 * Single-flight de-duplication map. Concurrent `fetch()` callers for the same
 * key share one read of the storage and, on a miss, one execution of the
 * loader instead of all stampeding the wrapped origin (DB/upstream). Keyed by
 * the full cache key; the entry is removed once the value is stored. Module-level
 * so it is shared across the per-call builder instances. It is per process:
 * each instance of a service runs the loader once.
 */
const inFlight = new Map<string, Promise<unknown>>();

/**
 * Set the global cache storage implementation
 */
export function setCacheStorage(storage: CacheStorage): void {
  globalCacheStorage = storage;
}

/**
 * Get the global cache storage instance
 */
export function getCacheStorage(): CacheStorage {
  return globalCacheStorage;
}

/**
 * Evict cache entries matching a pattern
 * @param pattern - Glob pattern (e.g., 'user:*', 'Service:method:*')
 * @returns Number of evicted entries
 */
export async function evictCache(pattern: string): Promise<number> {
  return globalCacheStorage.deletePattern(pattern);
}

/**
 * Clear all cache entries
 */
export async function clearCache(): Promise<void> {
  return globalCacheStorage.clear();
}

/**
 * Fluent cache builder interface
 */
export interface CacheBuilder {
  /**
   * Set time-to-live for cached entries
   * @param ms - TTL in milliseconds
   */
  ttl(ms: number): CacheBuilder;

  /**
   * Set the cache key or key generator function
   * @param key - Static key string or function that generates key from arguments
   */
  for(key: string | CacheKeyFn): CacheBuilder;

  /**
   * Keep the entries this builder writes in memory only: a layered storage
   * never writes them to a slower, persistent layer, such as the disk. For a
   * value that belongs to one user, or that is not worth keeping past a
   * restart.
   */
  memoryOnly(): CacheBuilder;

  /**
   * Fetch data, using cache if available
   * @param fn - Function to execute if cache miss
   * @param args - Arguments to pass to the function (and key generator if dynamic)
   * @returns Cached or freshly computed result
   */
  fetch<R, A extends unknown[] = unknown[]>(fn: (...args: A) => Promise<R> | R, ...args: A): Promise<R>;
}

/**
 * A key generator: it receives the arguments `fetch` passes to its function.
 * Its parameters may have any type; `never[]` is the type every parameter list
 * accepts.
 */
export type CacheKeyFn = (...args: never[]) => string;

class CacheBuilderImpl implements CacheBuilder {
  private _ttl?: number;
  private _key?: string | CacheKeyFn;
  private _memoryOnly = false;

  constructor(private readonly _name: string) {}

  ttl(ms: number): CacheBuilder {
    this._ttl = ms;
    return this;
  }

  for(key: string | CacheKeyFn): CacheBuilder {
    this._key = key;
    return this;
  }

  memoryOnly(): CacheBuilder {
    this._memoryOnly = true;
    return this;
  }

  async fetch<R, A extends unknown[] = unknown[]>(fn: (...args: A) => Promise<R> | R, ...args: A): Promise<R> {
    const cacheKey = this.generateKey(args);

    // Single-flight: a caller that finds this key in flight takes its value.
    // The check and the set have no await between them, and the entry covers
    // the read of the storage too: a read that answers a miss after another
    // caller's load completed, such as a disk read under load, would
    // otherwise run the loader a second time.
    const existing = inFlight.get(cacheKey) as Promise<R> | undefined;
    if (existing) {
      return existing;
    }

    const access = this._memoryOnly ? { memoryOnly: true } : undefined;
    const lookup = (async () => {
      const cachedEntry = await globalCacheStorage.get<R>(cacheKey, access);
      if (cachedEntry !== undefined) {
        return cachedEntry.value;
      }
      const result = await fn(...args);
      await globalCacheStorage.set(cacheKey, result, this._ttl, access);
      return result;
    })().finally(() => {
      inFlight.delete(cacheKey);
    });
    inFlight.set(cacheKey, lookup);

    return lookup;
  }

  private generateKey(args: unknown[]): string {
    const prefix = this._name;
    if (!this._key) {
      // Default key based on args
      return args.length > 0 ? `${prefix}:${JSON.stringify(args)}` : prefix;
    }

    if (typeof this._key === 'string') {
      return `${prefix}:${this._key}`;
    }

    // Dynamic key function
    // The generator receives the arguments fetch received for its function.
    return `${prefix}:${(this._key as (...args: unknown[]) => string)(...args)}`;
  }
}

/**
 * Create a fluent cache builder
 *
 * @param name - Cache name identifier (e.g., 'loader', 'page', 'user')
 *
 * @example
 * // Basic usage with static key
 * const data = await cache('loader')
 *   .ttl(60000)
 *   .for('myKey')
 *   .fetch(() => fetchExpensiveData());
 *
 * @example
 * // Dynamic key from arguments
 * const user = await cache('user')
 *   .ttl(300000)
 *   .for((id: string) => `${id}`)
 *   .fetch((id) => fetchUser(id), userId);
 *
 * @example
 * // Without TTL (no expiration)
 * const config = await cache('config')
 *   .for('app')
 *   .fetch(() => loadConfig());
 */
export function cache(name: string): CacheBuilder {
  return new CacheBuilderImpl(name);
}
