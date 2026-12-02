import { describe, expect, it } from 'bun:test';
import { createHash } from 'node:crypto';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CSP_SCRIPT_HASHES_CONTEXT_KEY, type HttpRequestContext } from '@putnami/application';
import { SsrDocumentHelper } from '../../src/client/document/document-ssr.helper';
import { prerenderStaticRoutes } from '../../src/ssr/generator/static-prerender';
import type { ReactApplication } from '../../src/ssr/react-application';
import {
  readStaticScriptHashes,
  STATIC_SCRIPT_HASHES_FILE,
  scriptHashSource,
  writeStaticScriptHashes,
} from '../../src/ssr/static-script-hashes';
import { staticServeHandler } from '../../src/ssr/static-serve.utils';

const sha256 = (text: string) => `'sha256-${createHash('sha256').update(text).digest('base64')}'`;

function withDir(run: (dir: string) => Promise<void> | void) {
  return async () => {
    const dir = mkdtempSync(join(tmpdir(), 'putnami-script-hashes-'));
    try {
      await run(dir);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  };
}

describe('the hash of an inline script', () => {
  it('is taken from the text the HTML parser reads: CR and CRLF become LF, NUL becomes U+FFFD', () => {
    expect(scriptHashSource('a\r\nb\rc\0d')).toBe(sha256('a\nb\nc\uFFFDd'));
    expect(scriptHashSource('plain')).toBe(sha256('plain'));
  });

  it('covers the head scripts that run, and no data block', () => {
    const helper = new SsrDocumentHelper({
      scripts: [
        { children: 'classic()' },
        { type: 'module', children: 'module()' },
        { type: ' Text/JavaScript ', children: 'typed()' },
        { type: 'importmap', children: '{"imports":{}}' },
        { type: 'text/javascript; charset=utf-8', children: 'withParameters()' },
        { type: 'application/ld+json', children: '{"@type":"Thing"}' },
        { type: 'text/template', children: '<p>' },
        { src: '/external.js' },
      ],
    });

    expect(helper.inlineScripts).toEqual(['classic()', 'module()', 'typed()', '{"imports":{}}']);
  });
});

describe('the script hashes record', () => {
  it(
    'keeps the hashes of each prerendered page by its file',
    withDir(async (dir) => {
      const app = {
        localizedPathnames: (pathname: string) => [pathname],
        prerender: async (pathname: string) => ({
          html: `<html>${pathname}</html>`,
          status: 200,
          scriptHashes: pathname === '/' ? ["'sha256-home='"] : [],
        }),
      } as unknown as ReactApplication;

      await prerenderStaticRoutes(
        app,
        [
          { route: '/', staticConfig: { mode: 'ssg' } },
          { route: '/about', staticConfig: { mode: 'ssg' } },
        ],
        dir,
      );

      expect(JSON.parse(readFileSync(join(dir, STATIC_SCRIPT_HASHES_FILE), 'utf8'))).toEqual({
        'index.html': ["'sha256-home='"],
      });
      expect(readStaticScriptHashes(dir)).toEqual({ 'index.html': ["'sha256-home='"] });
    }),
  );

  it(
    'removes a stale record when no page has an inline head script',
    withDir((dir) => {
      writeStaticScriptHashes(dir, { 'index.html': ["'sha256-old='"] });
      writeStaticScriptHashes(dir, {});

      expect(existsSync(join(dir, STATIC_SCRIPT_HASHES_FILE))).toBe(false);
      expect(readStaticScriptHashes(dir)).toEqual({});
    }),
  );

  it(
    'reads no hash from a record that is not a map of lists of strings',
    withDir((dir) => {
      const record = join(dir, STATIC_SCRIPT_HASHES_FILE);
      for (const content of ['not json', '[]', 'null']) {
        writeFileSync(record, content);
        expect(readStaticScriptHashes(dir)).toEqual({});
      }
      writeFileSync(record, JSON.stringify({ 'a.html': ["'sha256-a='", 1], 'b.html': 'x' }));
      expect(readStaticScriptHashes(dir)).toEqual({ 'a.html': ["'sha256-a='"] });
    }),
  );
});

describe('the hashes of a served page', () => {
  it(
    'are those of the file the build wrote, read under another letter case',
    withDir(async (dir) => {
      writeFileSync(join(dir, 'about.html'), '<html>about</html>');
      writeStaticScriptHashes(dir, { 'about.html': ["'sha256-about='"] });
      // A case-sensitive file system has no About.html: the page then renders, with its hashes.
      const handler = staticServeHandler({
        route: '/about',
        staticConfig: { mode: 'ssg' },
        staticDir: dir,
        render: async () => ({ html: '<html>about</html>', status: 200, scriptHashes: ["'sha256-about='"] }),
      });
      const ctx = { url: 'http://localhost/About', params: {} } as unknown as HttpRequestContext;

      await handler(ctx);

      expect((ctx as unknown as Record<string, unknown>)[CSP_SCRIPT_HASHES_CONTEXT_KEY]).toEqual(["'sha256-about='"]);
    }),
  );
});
