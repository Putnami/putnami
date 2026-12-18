import { afterAll, beforeAll, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { provision } from '@putnami/database';
import { app } from '../src/main';

let db: Awaited<ReturnType<typeof provision>>;
let testApp: TestApp;

// provision() creates an isolated, migrated database; without the Putnami CLI,
// the first run also generates the pages and the migration bundle: leave it room.
beforeAll(async () => {
  db = await provision();
  testApp = await createTestApp({ app });
}, 120_000);

afterAll(async () => {
  await testApp?.stop();
  await db?.cleanup();
});

/** Posts the form as a browser without JavaScript does: the CSRF cookie and its hidden field. */
async function postForm(path: string, fields: Record<string, string>) {
  const page = await testApp.fetch(path);
  const token = /name="_csrf" value="([^"]+)"/.exec(await page.text())?.[1] ?? '';
  return testApp.fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded', Cookie: `_csrf=${token}` },
    body: new URLSearchParams({ ...fields, _csrf: token }),
    redirect: 'manual',
  });
}

it('adds an item and lists it', async () => {
  const added = await postForm('/', { title: 'Write the first page' });
  expect(added.status).toBe(303);

  const html = await (await testApp.fetch('/')).text();
  expect(html).toContain('<li>Write the first page</li>');
});

it('answers an empty title with the form and its message', async () => {
  const refused = await postForm('/', { title: ' ' });
  expect(refused.status).toBe(422);
  expect(await refused.text()).toContain('A title is required.');
});

it('adds a tag and lists it', async () => {
  const added = await postForm('/tags', { name: 'reading' });
  expect(added.status).toBe(303);

  const html = await (await testApp.fetch('/tags')).text();
  expect(html).toContain('<li>reading</li>');
});

it('answers an empty tag name with the form and its message', async () => {
  const refused = await postForm('/tags', { name: '' });
  expect(refused.status).toBe(422);
  expect(await refused.text()).toContain('A name is required.');
});

it('answers an unknown path with the not-found page', async () => {
  const missing = await testApp.fetch('/no-such-page');
  expect(missing.status).toBe(404);
  expect(await missing.text()).toContain('Page not found');
});
