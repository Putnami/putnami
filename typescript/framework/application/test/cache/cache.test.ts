import { mkdirSync, readdirSync, rmSync, utimesSync, writeFileSync } from 'node:fs';
import { specTest } from '@putnami/runtime/spectest';
import { joinPath } from '@putnami/utils';
import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import {
  cache,
  clearCache,
  DiskCacheStorage,
  evictCache,
  evictOldVersionsInDir,
  getCacheStorage,
  InMemoryCacheStorage,
  LayeredCacheStorage,
  setCacheStorage,
} from '../../src';

describe('Fluent Cache API', () => {
  beforeEach(() => {
    // Reset cache storage before each test
    setCacheStorage(new InMemoryCacheStorage());
  });

  specTest(
    'should cache function results with static key',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'cache-aside-fetch',
      check: 'a-cached-key-skips-the-loader',
    },
    async () => {
      let callCount = 0;

      const getData = async () => {
        callCount++;
        return 'data';
      };

      // First call - should execute function
      const result1 = await cache('test').ttl(60_000).for('myKey').fetch(getData);
      expect(result1).toBe('data');
      expect(callCount).toBe(1);

      // Second call - should return cached result
      const result2 = await cache('test').ttl(60_000).for('myKey').fetch(getData);
      expect(result2).toBe('data');
      expect(callCount).toBe(1); // Still 1, not called again
    },
  );

  specTest(
    'should de-duplicate concurrent misses on the same cold key (single-flight)',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'single-flight',
      check: 'concurrent-misses-on-a-cold-key-run-the-loader-once',
    },
    async () => {
      let callCount = 0;
      const slowLoader = async () => {
        callCount++;
        await new Promise((resolve) => setTimeout(resolve, 30));
        return 'value';
      };

      // Fire N concurrent fetches for the same cold key before any set() lands.
      const results = await Promise.all(
        Array.from({ length: 8 }, () => cache('stampede').ttl(60_000).for('hot').fetch(slowLoader)),
      );

      expect(results).toEqual(Array(8).fill('value'));
      // The loader must run exactly once despite 8 concurrent callers.
      expect(callCount).toBe(1);
    },
  );

  specTest(
    'runs the loader once when a storage read answers a miss after another caller loaded the key',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'single-flight',
      check: 'a-late-miss-takes-the-value-in-flight',
    },
    async () => {
      // Each read answers a miss when the test releases it, as a disk read
      // under load does after the value it missed was written.
      const pendingReads: (() => void)[] = [];
      const stored = new Map<string, unknown>();
      setCacheStorage({
        get: () => new Promise((resolve) => pendingReads.push(() => resolve(undefined))),
        set: async (key, value) => {
          stored.set(key, value);
        },
        delete: async () => {},
        deletePattern: async () => 0,
        clear: async () => {},
      });
      let callCount = 0;
      const load = () =>
        cache('late')
          .for('page')
          .fetch(async () => ++callCount);

      const first = load();
      const second = load();
      // The first read answers: the loader runs and its value is stored.
      pendingReads.shift()?.();
      expect(await first).toBe(1);
      // Any later read answers the miss it saw before the value was stored.
      for (const release of pendingReads.splice(0)) release();

      expect(await second).toBe(1);
      expect(callCount).toBe(1);
      expect(stored.get('late:page')).toBe(1);
    },
  );

  specTest(
    'in-memory storage isolates cached values from caller mutation',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'value-isolation',
      check: 'in-memory-values-are-isolated-from-caller-mutation',
    },
    async () => {
      const storage = new InMemoryCacheStorage();

      // Mutating after set() must not change the stored value.
      const original = { n: 1 };
      await storage.set('k1', original);
      original.n = 999;
      const afterSet = await storage.get<{ n: number }>('k1');
      expect(afterSet?.value.n).toBe(1);

      // Mutating a read result must not corrupt future readers.
      await storage.set('k2', { list: [1, 2] });
      const first = await storage.get<{ list: number[] }>('k2');
      first?.value.list.push(99);
      const second = await storage.get<{ list: number[] }>('k2');
      expect(second?.value.list).toEqual([1, 2]);
    },
  );

  specTest(
    'in-memory storage keeps a deeply frozen value as it is and still copies a mutable one',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'value-isolation',
      check: 'in-memory-values-are-isolated-from-caller-mutation',
    },
    async () => {
      const storage = new InMemoryCacheStorage();

      // No reader can change a deeply frozen value: the storage hands it back without a copy.
      const page = Object.freeze({ html: '<p>x</p>', hashes: Object.freeze(['a']) });
      await storage.set('frozen', page);
      expect((await storage.get('frozen'))?.value).toBe(page);

      // A frozen object that reaches a mutable one is still copied.
      const shallow = Object.freeze({ list: [1, 2] });
      await storage.set('shallow', shallow);
      const read = await storage.get<{ list: number[] }>('shallow');
      expect(read?.value).not.toBe(shallow);
      read?.value.list.push(99);
      expect((await storage.get<{ list: number[] }>('shallow'))?.value.list).toEqual([1, 2]);

      // A frozen cycle ends the check, and the value is kept as it is.
      const cycle: { self?: unknown } = {};
      cycle.self = cycle;
      Object.freeze(cycle);
      await storage.set('cycle', cycle);
      expect((await storage.get('cycle'))?.value).toBe(cycle);

      // A getter can hand out a mutable object: the value is copied.
      const shared = [1];
      const withGetter = Object.freeze({
        get list() {
          return shared;
        },
      });
      await storage.set('getter', withGetter);
      expect((await storage.get('getter'))?.value).not.toBe(withGetter);

      // A frozen array whose prototype carries a mutable member is copied.
      const prototype = Object.create(Array.prototype) as { extra: string[] };
      prototype.extra = [];
      const array = Object.freeze(Object.setPrototypeOf(['x'], prototype) as string[]);
      await storage.set('array', array);
      expect((await storage.get('array'))?.value).not.toBe(array);

      // A frozen null-prototype object is plain: kept as it is, and a write to it throws.
      const bare = Object.freeze(Object.assign(Object.create(null) as { n: number }, { n: 1 }));
      await storage.set('bare', bare);
      const readBare = (await storage.get<{ n: number }>('bare'))?.value;
      expect(readBare).toBe(bare);
      expect(() => {
        (readBare as { n: number }).n = 2;
      }).toThrow(TypeError);

      // Objects with internal state are copied, even frozen and re-prototyped as plain objects.
      for (const branded of [new Date(0), new Set([1]), Object.setPrototypeOf(new Map([['k', 1]]), null)]) {
        Object.freeze(branded);
        await storage.set('branded', branded);
        expect((await storage.get('branded'))?.value).not.toBe(branded);
      }

      // A deep frozen chain is walked without overflowing the stack.
      let deep: object = Object.freeze({});
      for (let i = 0; i < 100_000; i++) deep = Object.freeze({ next: deep });
      await storage.set('deep', deep);
      expect((await storage.get('deep'))?.value).toBe(deep);

      // A frozen Map still changes through its methods: it is copied too.
      const map = Object.freeze(new Map([['k', 1]]));
      await storage.set('map', map);
      const readMap = await storage.get<Map<string, number>>('map');
      expect(readMap?.value).not.toBe(map);
      readMap?.value.set('k', 2);
      expect((await storage.get<Map<string, number>>('map'))?.value.get('k')).toBe(1);
    },
  );

  specTest(
    'should cache function results with dynamic key',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'cache-aside-fetch',
      check: 'a-key-function-separates-arguments',
    },
    async () => {
      let callCount = 0;

      const fetchUser = async (id: string) => {
        callCount++;
        return { id, name: `User ${id}` };
      };

      // First call for user 1
      const user1 = await cache('user')
        .ttl(60_000)
        .for((id: string) => id)
        .fetch(fetchUser, '1');
      expect(user1).toEqual({ id: '1', name: 'User 1' });
      expect(callCount).toBe(1);

      // Second call for user 1 - cached
      const user1Again = await cache('user')
        .ttl(60_000)
        .for((id: string) => id)
        .fetch(fetchUser, '1');
      expect(user1Again).toEqual({ id: '1', name: 'User 1' });
      expect(callCount).toBe(1);

      // Call for user 2 - different key
      const user2 = await cache('user')
        .ttl(60_000)
        .for((id: string) => id)
        .fetch(fetchUser, '2');
      expect(user2).toEqual({ id: '2', name: 'User 2' });
      expect(callCount).toBe(2);
    },
  );

  specTest(
    'should expire cached entries after TTL',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'expiration',
      check: 'a-fetch-after-the-ttl-runs-the-loader-again',
    },
    async () => {
      let callCount = 0;

      const getData = async () => {
        callCount++;
        return 'data';
      };

      // First call
      await cache('test').ttl(200).for('expiring').fetch(getData);
      expect(callCount).toBe(1);

      // Second call immediately - should be cached
      await cache('test').ttl(200).for('expiring').fetch(getData);
      expect(callCount).toBe(1);

      // Wait for TTL to expire
      await new Promise((resolve) => setTimeout(resolve, 400));

      // Third call after TTL - should execute again
      await cache('test').ttl(200).for('expiring').fetch(getData);
      expect(callCount).toBe(2);
    },
  );

  specTest(
    'should work without TTL (no expiration)',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'expiration',
      check: 'an-entry-without-ttl-does-not-expire',
    },
    async () => {
      let callCount = 0;

      const getData = async () => {
        callCount++;
        return 'data';
      };

      // First call - no TTL specified
      await cache('test').for('permanent').fetch(getData);
      expect(callCount).toBe(1);

      // Should remain cached indefinitely
      await cache('test').for('permanent').fetch(getData);
      expect(callCount).toBe(1);
    },
  );

  specTest(
    'should use default key when .for() not called',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'cache-aside-fetch',
      check: 'the-arguments-key-a-cache-without-for',
    },
    async () => {
      let callCount = 0;

      const getData = async (value: string) => {
        callCount++;
        return value;
      };

      // First call with arg 'a'
      const result1 = await cache('test').ttl(60_000).fetch(getData, 'a');
      expect(result1).toBe('a');
      expect(callCount).toBe(1);

      // Same arg - should be cached
      const result2 = await cache('test').ttl(60_000).fetch(getData, 'a');
      expect(result2).toBe('a');
      expect(callCount).toBe(1);

      // Different arg - different default key
      const result3 = await cache('test').ttl(60_000).fetch(getData, 'b');
      expect(result3).toBe('b');
      expect(callCount).toBe(2);
    },
  );

  specTest(
    'should support synchronous functions',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'cache-aside-fetch',
      check: 'a-synchronous-loader-is-cached',
    },
    async () => {
      let callCount = 0;

      const computeSync = (a: number, b: number) => {
        callCount++;
        return a + b;
      };

      const result1 = await cache('compute')
        .ttl(60_000)
        .for((a: number, b: number) => `${a}:${b}`)
        .fetch(computeSync, 2, 3);
      expect(result1).toBe(5);
      expect(callCount).toBe(1);

      // Cached
      const result2 = await cache('compute')
        .ttl(60_000)
        .for((a: number, b: number) => `${a}:${b}`)
        .fetch(computeSync, 2, 3);
      expect(result2).toBe(5);
      expect(callCount).toBe(1);
    },
  );
});

describe('Cache Eviction', () => {
  beforeEach(() => {
    setCacheStorage(new InMemoryCacheStorage());
  });

  specTest(
    'evictCache should remove entries matching pattern',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'eviction',
      check: 'evict-cache-deletes-only-matching-keys',
    },
    async () => {
      const storage = getCacheStorage();

      await storage.set('user:1', 'value1');
      await storage.set('user:2', 'value2');
      await storage.set('product:1', 'value3');

      // Evict all user caches
      const count = await evictCache('user:*');
      expect(count).toBe(2);

      // Verify only user caches were deleted
      expect(await storage.get('user:1')).toBeUndefined();
      expect(await storage.get('user:2')).toBeUndefined();
      expect(await storage.get('product:1')).toBeDefined();
    },
  );

  specTest(
    'clearCache should remove all entries',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'eviction',
      check: 'clear-cache-deletes-every-key',
    },
    async () => {
      const storage = getCacheStorage();

      await storage.set('key1', 'value1');
      await storage.set('key2', 'value2');
      await storage.set('key3', 'value3');

      await clearCache();

      expect(await storage.get('key1')).toBeUndefined();
      expect(await storage.get('key2')).toBeUndefined();
      expect(await storage.get('key3')).toBeUndefined();
    },
  );

  specTest(
    'should evict and refetch',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'eviction',
      check: 'an-evicted-key-is-loaded-again',
    },
    async () => {
      let callCount = 0;
      let currentValue = 'initial';

      const getValue = async () => {
        callCount++;
        return currentValue;
      };

      // First fetch
      const result1 = await cache('test').ttl(60_000).for('mutable').fetch(getValue);
      expect(result1).toBe('initial');
      expect(callCount).toBe(1);

      // Change underlying value
      currentValue = 'updated';

      // Still cached
      const result2 = await cache('test').ttl(60_000).for('mutable').fetch(getValue);
      expect(result2).toBe('initial');
      expect(callCount).toBe(1);

      // Evict (cache key is now prefixed with cache name)
      await evictCache('test:mutable');

      // Now gets new value
      const result3 = await cache('test').ttl(60_000).for('mutable').fetch(getValue);
      expect(result3).toBe('updated');
      expect(callCount).toBe(2);
    },
  );
});

describe('InMemoryCacheStorage', () => {
  specTest(
    'should get and set values',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'expiration',
      check: 'an-entry-without-ttl-does-not-expire',
    },
    async () => {
      const storage = new InMemoryCacheStorage();

      await storage.set('key1', 'value1');
      const entry = await storage.get('key1');

      expect(entry).toBeDefined();
      expect(entry?.value).toBe('value1');
      expect(entry?.expiresAt).toBeNull();
    },
  );

  specTest(
    'should handle TTL',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'expiration',
      check: 'an-in-memory-entry-expires-after-its-ttl',
    },
    async () => {
      const storage = new InMemoryCacheStorage();

      await storage.set('key1', 'value1', 200); // 200ms TTL

      const entry1 = await storage.get('key1');
      expect(entry1).toBeDefined();

      await new Promise((resolve) => setTimeout(resolve, 400));

      const entry2 = await storage.get('key1');
      expect(entry2).toBeUndefined(); // Expired
    },
  );

  specTest(
    'releases an expired entry nobody reads, with bounded work per step',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'expiration',
      check: 'an-expired-in-memory-entry-is-released-unread',
    },
    async () => {
      const storage = new InMemoryCacheStorage(10);
      for (let i = 0; i < 5; i++) await storage.set(`short${i}`, 'value', 50);
      await storage.set('long', 'value', 60_000);
      await storage.set('forever', 'value');
      const later = Date.now() + 100;

      // A pass reads each entry once, at most maxSize, and releases the expired ones.
      expect(storage.sweepExpired(later)).toEqual({ released: 5, withTtl: 1 });
      expect(storage.size()).toBe(2);
      expect(storage.sweepExpired(later)).toEqual({ released: 0, withTtl: 1 });

      // The storage sweeps on its own, without a read, within seconds.
      const timed = new InMemoryCacheStorage();
      await timed.set('short', 'value', 50);
      await timed.set('forever', 'value');
      expect(timed.sweeping).toBe(true);
      await new Promise((resolve) => setTimeout(resolve, 1300));
      expect(timed.size()).toBe(1);
      expect((await timed.get('forever'))?.value).toBe('value');
      // No entry carries a TTL any more: the sweep stops, whatever entries remain.
      expect(timed.sweeping).toBe(false);
    },
  );

  test('should delete values', async () => {
    const storage = new InMemoryCacheStorage();

    await storage.set('key1', 'value1');
    await storage.delete('key1');

    const entry = await storage.get('key1');
    expect(entry).toBeUndefined();
  });

  test('should clear all values', async () => {
    const storage = new InMemoryCacheStorage();

    await storage.set('key1', 'value1');
    await storage.set('key2', 'value2');
    await storage.clear();

    expect(await storage.get('key1')).toBeUndefined();
    expect(await storage.get('key2')).toBeUndefined();
    expect(storage.size()).toBe(0);
  });

  test('should delete pattern', async () => {
    const storage = new InMemoryCacheStorage();

    await storage.set('Service:method1:[]', 'value1');
    await storage.set('Service:method2:[]', 'value2');
    await storage.set('Other:method:[]', 'value3');

    const count = await storage.deletePattern('Service:*');
    expect(count).toBe(2);

    expect(await storage.get('Service:method1:[]')).toBeUndefined();
    expect(await storage.get('Other:method:[]')).toBeDefined();
  });

  test('deletes the one key a pattern without a wildcard names, regex characters included', async () => {
    const storage = new InMemoryCacheStorage();
    await storage.set('web-static:/tagged:/tagged', 'page');
    await storage.set('web-static:/tagged:/tagged/more', 'other');
    await storage.set('a.b', 'dot');
    await storage.set('axb', 'x');

    expect(await storage.deletePattern('web-static:/tagged:/tagged')).toBe(1);
    expect(await storage.deletePattern('web-static:/tagged:/tagged')).toBe(0);
    expect(await storage.get('web-static:/tagged:/tagged/more')).toBeDefined();
    expect(await storage.deletePattern('a.b')).toBe(1);
    expect(await storage.get('axb')).toBeDefined();
  });
});

describe('DiskCacheStorage', () => {
  const testCacheDir = '.putnami/test-cache';

  afterEach(() => {
    try {
      rmSync(testCacheDir, { recursive: true, force: true });
    } catch {
      // Ignore cleanup errors
    }
  });

  test('should get and set values', async () => {
    const storage = new DiskCacheStorage('test', undefined, testCacheDir);

    await storage.set('key1', 'value1');
    const entry = await storage.get('key1');

    expect(entry).toBeDefined();
    expect(entry?.value).toBe('value1');
    expect(entry?.expiresAt).toBeNull();
  });

  specTest(
    'should handle TTL',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'expiration',
      check: 'a-disk-entry-expires-after-its-ttl',
    },
    async () => {
      const storage = new DiskCacheStorage('test', undefined, testCacheDir);

      await storage.set('key1', 'value1', 200);

      const entry1 = await storage.get('key1');
      expect(entry1).toBeDefined();

      await new Promise((resolve) => setTimeout(resolve, 400));

      const entry2 = await storage.get('key1');
      expect(entry2).toBeUndefined();
    },
  );

  specTest(
    'should persist values across instances',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'disk-storage',
      check: 'a-disk-value-survives-a-new-instance',
    },
    async () => {
      const storage1 = new DiskCacheStorage('test', undefined, testCacheDir);
      await storage1.set('key1', { data: 'complex value' });

      const storage2 = new DiskCacheStorage('test', undefined, testCacheDir);
      const entry = await storage2.get<{ data: string }>('key1');

      expect(entry).toBeDefined();
      expect(entry?.value.data).toBe('complex value');
    },
  );
});

describe('Cache Version Eviction', () => {
  const testBaseDir = '.putnami/test-eviction-cache';

  afterEach(() => {
    try {
      rmSync(testBaseDir, { recursive: true, force: true });
    } catch {
      // Ignore cleanup errors
    }
  });

  specTest(
    'should evict old versions keeping only last 5',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'build-version-retention',
      check: 'only-the-five-newest-build-versions-remain',
    },
    async () => {
      // Simulate 7 version directories with different timestamps
      const versionDirs = ['v1', 'v2', 'v3', 'v4', 'v5', 'v6', 'v7'];
      const baseTime = Date.now() - 10_000;

      for (let i = 0; i < versionDirs.length; i++) {
        const versionDir = joinPath(testBaseDir, versionDirs[i], 'test-cache');
        mkdirSync(versionDir, { recursive: true });
        writeFileSync(joinPath(versionDir, 'test.json'), '{}');

        // Set mtime to simulate age (v1 oldest, v7 newest)
        const mtime = new Date(baseTime + i * 1000);
        utimesSync(joinPath(testBaseDir, versionDirs[i]), mtime, mtime);
      }

      // Verify all 7 versions exist
      expect(readdirSync(testBaseDir).length).toBe(7);

      // Create a new version (v8) which should trigger eviction
      const newVersionDir = joinPath(testBaseDir, 'v8', 'test-cache');
      mkdirSync(newVersionDir, { recursive: true });
      writeFileSync(joinPath(newVersionDir, 'test.json'), '{}');

      // Call eviction (simulating what happens during cache init)
      await evictOldVersionsInDir(testBaseDir);

      // Verify only 5 versions remain
      const remainingVersions = readdirSync(testBaseDir);
      expect(remainingVersions.length).toBe(5);

      // Verify the oldest versions (v1, v2, v3) were removed and newest (v4-v8) kept
      expect(remainingVersions).not.toContain('v1');
      expect(remainingVersions).not.toContain('v2');
      expect(remainingVersions).not.toContain('v3');
      expect(remainingVersions).toContain('v8');
    },
  );

  specTest(
    'should not evict when fewer than 5 versions',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'build-version-retention',
      check: 'five-or-fewer-build-versions-are-kept',
    },
    async () => {
      // Create only 3 versions
      for (const version of ['v1', 'v2', 'v3']) {
        const versionDir = joinPath(testBaseDir, version, 'test-cache');
        mkdirSync(versionDir, { recursive: true });
      }

      await evictOldVersionsInDir(testBaseDir);

      // All 3 should remain
      expect(readdirSync(testBaseDir).length).toBe(3);
    },
  );

  specTest(
    'should handle non-existent directory gracefully',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'build-version-retention',
      check: 'a-missing-cache-directory-is-ignored',
    },
    async () => {
      // Should not throw
      await expect(evictOldVersionsInDir('/non/existent/path')).resolves.toBeUndefined();
    },
  );
});

describe('LayeredCacheStorage', () => {
  specTest(
    'should require at least one layer',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'layered-storage',
      check: 'an-empty-layer-list-is-refused',
    },
    () => {
      expect(() => new LayeredCacheStorage([])).toThrow('LayeredCacheStorage requires at least one layer');
    },
  );

  specTest(
    'should read from fastest layer first',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'layered-storage',
      check: 'the-first-layer-answers-first',
    },
    async () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();

      const layered = new LayeredCacheStorage([memory, disk]);

      await memory.set('key1', 'from-memory');

      const entry = await layered.get('key1');
      expect(entry?.value).toBe('from-memory');
    },
  );

  specTest(
    'should write to all layers (write-through)',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'layered-storage',
      check: 'a-write-reaches-every-layer',
    },
    async () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();

      const layered = new LayeredCacheStorage([memory, disk]);

      await layered.set('key1', 'value1');

      expect((await memory.get('key1'))?.value).toBe('value1');
      expect((await disk.get('key1'))?.value).toBe('value1');
    },
  );

  specTest(
    'should populate faster layers on cache hit in slower layer',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'layered-storage',
      check: 'a-slower-layer-hit-fills-the-faster-layers',
    },
    async () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();

      const layered = new LayeredCacheStorage([memory, disk]);

      // Set only in disk (slower layer)
      await disk.set('key1', 'from-disk');

      expect(await memory.get('key1')).toBeUndefined();

      // Get through layered cache
      const entry = await layered.get('key1');
      expect(entry?.value).toBe('from-disk');

      // Now memory should be populated
      expect((await memory.get('key1'))?.value).toBe('from-disk');
    },
  );

  specTest(
    'should preserve TTL when populating faster layers',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'layered-storage',
      check: 'a-fill-keeps-the-remaining-ttl',
    },
    async () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();

      const layered = new LayeredCacheStorage([memory, disk]);

      await disk.set('key1', 'value1', 200);

      await new Promise((resolve) => setTimeout(resolve, 50));

      await layered.get('key1');

      const memEntry = await memory.get('key1');
      expect(memEntry?.value).toBe('value1');
      expect(memEntry?.expiresAt).toBeDefined();
      if (memEntry?.expiresAt) {
        expect(memEntry.expiresAt).toBeLessThan(Date.now() + 200);
      }
    },
  );

  specTest(
    'removes an older copy of a memory-only key from the slower layers',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'layered-storage',
      check: 'a-memory-only-write-removes-an-older-slower-copy',
    },
    async () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();
      const layered = new LayeredCacheStorage([memory, disk]);

      // A file an earlier build wrote before the key was memory-only.
      await disk.set('page:user-a', 'old');
      await layered.set('page:user-a', 'new', 60_000, { memoryOnly: true });

      expect(await disk.get('page:user-a')).toBeUndefined();
      expect((await memory.get('page:user-a'))?.value).toBe('new');
    },
  );

  specTest(
    'keeps a memory-only entry in the first layer, read and written',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'layered-storage',
      check: 'a-memory-only-entry-stays-in-the-first-layer',
    },
    async () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();
      const layered = new LayeredCacheStorage([memory, disk]);

      await layered.set('private', 'one-user', 60_000, { memoryOnly: true });
      expect((await memory.get('private'))?.value).toBe('one-user');
      expect(await disk.get('private')).toBeUndefined();

      // A memory-only read never reaches the slower layer, nor fills the first from it.
      await disk.set('only-on-disk', 'persisted');
      expect(await layered.get('only-on-disk', { memoryOnly: true })).toBeUndefined();
      expect(await memory.get('only-on-disk')).toBeUndefined();

      // Through the fluent API: the loader runs once, and the entry never reaches the disk.
      setCacheStorage(layered);
      let calls = 0;
      const load = () => {
        calls++;
        return 'page';
      };
      expect(await cache('page').ttl(60_000).for('user-a').memoryOnly().fetch(load)).toBe('page');
      expect(await cache('page').ttl(60_000).for('user-a').memoryOnly().fetch(load)).toBe('page');
      expect(calls).toBe(1);
      expect((await memory.get('page:user-a'))?.value).toBe('page');
      expect(await disk.get('page:user-a')).toBeUndefined();

      // A first layer that is itself layered keeps the entry in its own first layer.
      const innerMemory = new InMemoryCacheStorage();
      const innerDisk = new InMemoryCacheStorage();
      const nested = new LayeredCacheStorage([new LayeredCacheStorage([innerMemory, innerDisk]), disk]);
      await nested.set('nested', 'one-user', 60_000, { memoryOnly: true });
      expect((await nested.get('nested', { memoryOnly: true }))?.value).toBe('one-user');
      expect(await innerDisk.get('nested')).toBeUndefined();
      expect(await disk.get('nested')).toBeUndefined();
    },
  );

  specTest(
    'should work with fluent cache API',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'cache-aside-fetch',
      check: 'the-cache-name-prefixes-the-stored-key',
    },
    async () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();

      setCacheStorage(new LayeredCacheStorage([memory, disk]));

      let callCount = 0;

      const fetchData = async (id: string) => {
        callCount++;
        return `data-${id}`;
      };

      // First call - executes function, caches in both layers
      const result = await cache('data')
        .ttl(60_000)
        .for((id: string) => id)
        .fetch(fetchData, '1');
      expect(result).toBe('data-1');
      expect(callCount).toBe(1);

      // Cache key is now 'data:1' (cache name + key)
      expect((await memory.get('data:1'))?.value).toBe('data-1');
      expect((await disk.get('data:1'))?.value).toBe('data-1');

      // Second call - returns from cache
      await cache('data')
        .ttl(60_000)
        .for((id: string) => id)
        .fetch(fetchData, '1');
      expect(callCount).toBe(1);
    },
  );
});
