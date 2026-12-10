export type { CacheBuilder, CacheKeyFn } from './cache.builder';
export { cache, clearCache, evictCache, getCacheStorage, setCacheStorage } from './cache.builder';
export type { CacheAccessOptions, CacheEntry, CacheStorage } from './cache-storage.interface';
export {
  DiskCacheStorage,
  evictOldVersionsInDir,
  getCacheBuildVersion,
  setCacheBuildVersion,
} from './disk-cache.storage';
export { InMemoryCacheStorage } from './in-memory-cache.storage';
export { LayeredCacheStorage } from './layered-cache.storage';
