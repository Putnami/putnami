import { describe, expect, test } from 'bun:test';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

// `@putnami/web`'s doc/build-a-web-app.md teaches the common path of a
// server-rendered app from the code of this sample: each of its blocks that
// opens with the path of a file, as `// src/main.ts` or `# conf/.env.yaml`,
// is that file of this project, byte for byte, so the page shows code that
// builds and passes these tests. An agent reads the page once, whole: it stays
// a quick read.
const PAGE = join(import.meta.dir, '..', '..', '..', 'framework', 'web', 'doc', 'build-a-web-app.md');
const PROJECT = join(import.meta.dir, '..');
const TEMPLATE = join(PROJECT, '..', '..', 'templates', 'typescript-web-database');
const MAX_BYTES = 14 * 1024;

/** The fenced blocks of `text` whose first line names a file, by that path. */
export function fileBlocks(text: string): Map<string, string> {
  const files = new Map<string, string>();
  for (const match of text.matchAll(/^```\w*\n([\s\S]*?)^```$/gm)) {
    const body = match[1] as string;
    const path = /^(?:\/\/|#) ((?:src|conf|test)\/\S+)\n/.exec(body)?.[1];
    if (path) files.set(path, body);
  }
  return files;
}

describe('the build-a-web-app page', () => {
  const page = readFileSync(PAGE, 'utf8');
  const files = fileBlocks(page);

  test('is at most 14 KB', () => {
    expect(Buffer.byteLength(page)).toBeLessThanOrEqual(MAX_BYTES);
  });

  test('shows each file the reader writes', () => {
    expect([...files.keys()].sort()).toEqual([
      'conf/.env.yaml',
      'src/api/health/get.ts',
      'src/app/action.ts',
      'src/app/books/[id]/action.ts',
      'src/app/books/[id]/loader.ts',
      'src/app/books/[id]/page.tsx',
      'src/app/layout.tsx',
      'src/app/loader.ts',
      'src/app/page.tsx',
      'src/books/books.service.ts',
      'src/books/books.table.ts',
      'src/main.ts',
      'test/app.test.ts',
    ]);
  });

  test('shows each file as this sample holds it', () => {
    for (const [path, body] of files) {
      const file = join(PROJECT, path);
      expect(existsSync(file)).toBe(true);
      expect({ path, body }).toEqual({ path, body: readFileSync(file, 'utf8') });
    }
  });

  test('keeps the not-found page the template ships, which the page points to', () => {
    const notFound = join('src', 'app', 'not-found.tsx');
    expect(readFileSync(join(PROJECT, notFound), 'utf8')).toBe(readFileSync(join(TEMPLATE, notFound), 'utf8'));
  });

  test('reads the path of a block from its first line only', () => {
    const blocks = fileBlocks('```ts\n// src/a.ts\nx\n```\n\n```ts\nconst y = 1; // src/b.ts\n```\n');
    expect([...blocks.keys()]).toEqual(['src/a.ts']);
  });
});
