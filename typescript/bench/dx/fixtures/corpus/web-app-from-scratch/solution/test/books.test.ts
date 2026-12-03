import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { closeAllDatabases, provision } from '@putnami/database';
import { app } from '../src/main';

describe('reading list', () => {
  let testApp: TestApp;
  let cleanup: () => Promise<void> = async () => {};

  beforeAll(async () => {
    cleanup = (await provision()).cleanup;
    testApp = await createTestApp({ app: app() });
  }, 120_000);

  afterAll(async () => {
    await testApp?.stop();
    await closeAllDatabases().catch(() => {});
    await cleanup();
  });

  const post = async (fields: Record<string, string>) => {
    const page = await testApp.fetch('/books');
    const csrf = page.headers.get('set-cookie')?.match(/_csrf=([^;]+)/)?.[1] ?? '';
    return testApp.fetch('/books', {
      method: 'POST',
      headers: {
        'content-type': 'application/x-www-form-urlencoded',
        cookie: `_csrf=${csrf}`,
        'x-csrf-token': csrf,
      },
      body: new URLSearchParams(fields).toString(),
    });
  };

  it('lists a book it stored', async () => {
    expect((await post({ title: 'Dune', author: 'Frank Herbert' })).status).toBeLessThan(400);
    const html = await (await testApp.fetch('/books')).text();
    expect(html).toContain('Dune');
  });

  it('refuses a blank title', async () => {
    expect((await post({ title: ' ', author: 'Nobody' })).status).toBe(400);
  });
});
