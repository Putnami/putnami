/** A cached value along with its expiration timestamp. */
export interface CacheEntry<T> {
  value: T;
  expiresAt: number | null; // null means no expiration
}

/**
 * How a read or a write reaches a storage made of layers. A single storage
 * ignores it.
 */
export interface CacheAccessOptions {
  /**
   * Keep the entry in memory only: a layered storage reads and writes its
   * first, fastest layer alone, so the entry never reaches a slower,
   * persistent one, such as the disk; the write removes the key from the
   * slower layers.
   */
  memoryOnly?: boolean;
}

/** Backend-agnostic interface for key-value cache operations with TTL and pattern-based deletion. */
export interface CacheStorage {
  get<T>(key: string, options?: CacheAccessOptions): Promise<CacheEntry<T> | undefined>;
  set<T>(key: string, value: T, ttl?: number, options?: CacheAccessOptions): Promise<void>;
  delete(key: string): Promise<void>;
  deletePattern(pattern: string): Promise<number>; // Returns count of deleted entries
  clear(): Promise<void>;
}
