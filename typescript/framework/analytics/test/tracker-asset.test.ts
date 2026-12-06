import { gunzipSync, gzipSync } from 'bun';
import { afterEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { HttpPlugin } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { resetConfigLoader, useConfig } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { AnalyticsConfig } from '../src/server/analytics.config';
import { registerTrackerAsset } from '../src/server/http/tracker-asset';

const BUNDLE = 'analytics.abc123.js.gz';
const ROUTE = '/analytics/analytics.abc123.js';
const TRACKER = 'console.log("tracker");';

const tempRoots: string[] = [];
let testApp: TestApp | undefined;
const previousProjectRoot = process.env.PUTNAMI_PROJECT_ROOT;

/**
 * Points `getProjectRoot()` at an empty temp project so the asset lookup — and
 * the serve-entry generation `createTestApp` triggers — stay out of the
 * package tree.
 */
function useTempProjectRoot(withBundle: boolean): string {
  const root = mkdtempSync(join(tmpdir(), 'putnami-analytics-asset-'));
  tempRoots.push(root);
  if (withBundle) {
    const dir = join(root, '.gen', 'public', 'analytics');
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, BUNDLE), gzipSync(Buffer.from(TRACKER)));
  }
  process.env.PUTNAMI_PROJECT_ROOT = root;
  resetConfigLoader();
  return root;
}

afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
  for (const root of tempRoots.splice(0)) {
    rmSync(root, { recursive: true, force: true });
  }
  if (previousProjectRoot === undefined) {
    delete process.env.PUTNAMI_PROJECT_ROOT;
  } else {
    process.env.PUTNAMI_PROJECT_ROOT = previousProjectRoot;
  }
  resetConfigLoader();
});

describe('registerTrackerAsset', () => {
  it('serves the hashed bundle with immutable gzip headers', async () => {
    useTempProjectRoot(true);
    let route: string | undefined;

    testApp = await createTestApp({
      configure: (app) => {
        route = registerTrackerAsset(app.getPlugin(HttpPlugin), useConfig(AnalyticsConfig));
      },
    });

    expect(route).toBe(ROUTE);
    const response = await testApp.fetch(ROUTE);
    expect(response.status).toBe(200);
    expect(response.headers.get('cache-control')).toBe('public, max-age=31536000, immutable');
    expect(response.headers.get('content-type')).toContain('application/javascript');
    expect(response.headers.get('content-disposition')).toBe('filename="analytics/analytics.abc123.js"');
  });

  specTest(
    'answers the gzip file only to a request whose Accept-Encoding accepts gzip, and decompresses it for any other',
    {
      feature: 'typescript/web-analytics-collection',
      requirement: 'the-tracker-answers-the-coding-the-request-accepts',
      check: 'the-tracker-answers-gzip-only-to-a-request-that-accepts-it',
    },
    async () => {
      useTempProjectRoot(true);
      testApp = await createTestApp({
        configure: (app) => {
          registerTrackerAsset(app.getPlugin(HttpPlugin), useConfig(AnalyticsConfig));
        },
      });

      const cases: [string | undefined, boolean][] = [
        [undefined, false],
        ['identity', false],
        ['gzip', true],
        ['gzip;q=0', false],
        ['br, gzip', true],
      ];
      for (const [acceptEncoding, gzipped] of cases) {
        const init: BunFetchRequestInit = {
          headers: acceptEncoding === undefined ? {} : { 'Accept-Encoding': acceptEncoding },
          decompress: false,
        };
        const response = await testApp.fetch(ROUTE, init);
        const body = new Uint8Array(await response.arrayBuffer());
        expect([acceptEncoding, response.headers.get('content-encoding')]).toEqual([
          acceptEncoding,
          gzipped ? 'gzip' : null,
        ]);
        expect([acceptEncoding, response.headers.get('vary')]).toEqual([acceptEncoding, 'Accept-Encoding']);
        expect(new TextDecoder().decode(gzipped ? gunzipSync(body) : body)).toBe(TRACKER);
      }
    },
  );

  it('returns undefined and registers nothing when no bundle was built', async () => {
    useTempProjectRoot(false);
    let route: string | undefined = '/unset';

    testApp = await createTestApp({
      configure: (app) => {
        route = registerTrackerAsset(app.getPlugin(HttpPlugin), useConfig(AnalyticsConfig));
      },
    });

    expect(route).toBeUndefined();
    const response = await testApp.fetch(ROUTE);
    expect(response.status).toBe(404);
  });
});
