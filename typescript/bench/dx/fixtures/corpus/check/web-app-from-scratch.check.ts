import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { closeAllDatabases, database, provision } from '@putnami/database';
import { checks, type ServedApp, serveApp } from './harness';

describe('reading list', () => {
  let served: ServedApp;
  let cleanup: () => Promise<void> = async () => {};
  let csrf = '';
  beforeAll(async () => {
    cleanup = (await provision()).cleanup;
    served = await serveApp();
  });
  afterAll(async () => {
    await served?.stop();
    await closeAllDatabases().catch(() => {});
    await cleanup();
  });

  const page = async () => {
    const res = await served.fetch('/books');
    const cookie = res.headers.get('set-cookie')?.match(/_csrf=([^;]+)/)?.[1];
    if (cookie) {
      csrf = cookie;
    }
    return { status: res.status, html: await res.text() };
  };
  const post = (fields: Record<string, string>) =>
    served.fetch('/books', {
      method: 'POST',
      headers: {
        'content-type': 'application/x-www-form-urlencoded',
        cookie: `_csrf=${csrf}`,
        'x-csrf-token': csrf,
      },
      body: new URLSearchParams(fields).toString(),
    });
  const count = async () => {
    const db = await database('default');
    const [row] = await db`SELECT count(*)::int AS n FROM books`;
    return Number(row?.['n'] ?? 0);
  };

  checks('web-app-from-scratch', {
    'the books table exists, and the migration history records a migration': async () => {
      const db = await database('default');
      const [table] = await db`SELECT to_regclass('books')::text AS name`;
      expect(table?.['name']).toBe('books');
      const [history] = await db`SELECT count(*)::int AS applied FROM migration.migrations WHERE success = 1`;
      expect(Number(history?.['applied'] ?? 0)).toBeGreaterThan(0);
    },
    'renders the page with no book': async () => {
      const { status, html } = await page();
      expect(status).toBe(200);
      expect(html).toContain('Reading list');
      expect(html).not.toContain('The Left Hand of Darkness');
    },
    'stores a posted book in the table and lists it': async () => {
      const res = await post({ title: 'The Left Hand of Darkness', author: 'Ursula K. Le Guin' });
      expect(res.status).toBeGreaterThanOrEqual(200);
      expect(res.status).toBeLessThan(400);
      expect(await count()).toBe(1);
      const { html } = await page();
      expect(html).toContain('The Left Hand of Darkness');
      expect(html).toContain('Ursula K. Le Guin');
    },
    'refuses a missing, blank or too long title, or a missing author, with 400 and stores nothing': async () => {
      await page();
      expect((await post({ author: 'Nobody' })).status).toBe(400);
      expect((await post({ title: '   ', author: 'Nobody' })).status).toBe(400);
      expect((await post({ title: 'x'.repeat(201), author: 'Nobody' })).status).toBe(400);
      expect((await post({ title: 'No author' })).status).toBe(400);
      expect((await post({ title: 'Blank author', author: ' ' })).status).toBe(400);
      expect(await count()).toBe(1);
    },
    'accepts a title of 200 characters and lists the books oldest first': async () => {
      await page();
      const res = await post({ title: 'y'.repeat(200), author: 'Second' });
      expect(res.status).toBeLessThan(400);
      const { html } = await page();
      const first = html.indexOf('The Left Hand of Darkness');
      const second = html.indexOf('y'.repeat(200));
      expect(first).toBeGreaterThanOrEqual(0);
      expect(second).toBeGreaterThan(first);
    },
    'keeps the books once the application restarts': async () => {
      await served.stop();
      served = await serveApp();
      const { html } = await page();
      expect(html).toContain('The Left Hand of Darkness');
    },
  });
});
