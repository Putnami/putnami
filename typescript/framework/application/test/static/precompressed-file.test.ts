import { gunzipSync, gzipSync } from 'bun';
import { afterEach, describe, expect } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { type Application, application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import { precompressedFile } from '../../src/static/precompressed-file';

const PLAIN = 'export const answer = 42;\n'.repeat(10);

let app: Application | undefined;
let dir: string | undefined;

afterEach(async () => {
  await app?.stop();
  app = undefined;
  if (dir) rmSync(dir, { recursive: true, force: true });
  dir = undefined;
});

describe('precompressedFile', () => {
  specTest(
    'answers the gzip file only to a request whose Accept-Encoding accepts gzip, and decompresses it for any other',
    {
      feature: 'typescript/http-services',
      requirement: 'precompressed-files',
      check: 'precompressed-file-answers-gzip-only-to-a-request-that-accepts-it',
    },
    async () => {
      dir = mkdtempSync(join(tmpdir(), 'putnami-precompressed-'));
      // The build ships the gzip copy alone.
      const gzipPath = join(dir, 'entry.js.gz');
      writeFileSync(gzipPath, gzipSync(Buffer.from(PLAIN)));
      const httpPlugin = http({ port: 0 });
      httpPlugin.get(
        '/entry.js',
        precompressedFile(gzipPath, { 'Content-Type': 'application/javascript', 'Cache-Control': 'no-cache' }),
      );
      app = application().use(httpPlugin);
      await app.start();
      const url = `http://localhost:${httpPlugin.getServer()?.port}/entry.js`;

      const cases: [string | undefined, boolean][] = [
        [undefined, false],
        ['identity', false],
        ['gzip', true],
        ['gzip;q=0', false],
        ['br, gzip', true],
      ];
      for (const [acceptEncoding, gzipped] of cases) {
        const res = await fetch(url, {
          headers: acceptEncoding === undefined ? {} : { 'Accept-Encoding': acceptEncoding },
          decompress: false,
        });
        const body = new Uint8Array(await res.arrayBuffer());
        expect([acceptEncoding, res.status]).toEqual([acceptEncoding, 200]);
        expect([acceptEncoding, res.headers.get('Content-Encoding')]).toEqual([
          acceptEncoding,
          gzipped ? 'gzip' : null,
        ]);
        expect([acceptEncoding, res.headers.get('Vary')]).toEqual([acceptEncoding, 'Accept-Encoding']);
        expect(res.headers.get('Content-Type')).toContain('application/javascript');
        expect(res.headers.get('Cache-Control')).toBe('no-cache');
        expect(new TextDecoder().decode(gzipped ? gunzipSync(body) : body)).toBe(PLAIN);
      }
    },
  );
});
