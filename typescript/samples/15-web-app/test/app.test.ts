// test/app.test.ts
import { afterAll, beforeAll, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { provision } from '@putnami/database';
import { app } from '../src/main';

let db: Awaited<ReturnType<typeof provision>>;
let testApp: TestApp;

beforeAll(async () => {
  db = await provision();
  testApp = await createTestApp({ app });
}, 120_000);

afterAll(async () => {
  await testApp?.stop();
  await db?.cleanup();
});

it('adds a book and lists it', async () => {
  const added = await testApp.submitForm('/', { title: 'The Left Hand of Darkness', author: 'Ursula K. Le Guin' });
  expect(added.status).toBe(303);

  const html = await (await testApp.fetch('/')).text();
  expect(html).toContain('<title>Reading list</title>');
  expect(html).toContain('<html lang="en"');
  expect(html).toContain('The Left Hand of Darkness');
  expect(html).toContain('<td>no</td>');
});

it('answers an empty title with the form and its message', async () => {
  const refused = await testApp.submitForm('/', { title: ' ', author: 'Anonymous' });
  expect(refused.status).toBe(422);
  expect(await refused.text()).toContain('A title is required.');
});

it('marks a book read and renames it from its page', async () => {
  await testApp.submitForm('/', { title: 'Kindred', author: 'Octavia E. Butler' });
  const id = /href="\/books\/([^"]+)"/.exec(await (await testApp.fetch('/')).text())?.[1];
  expect((await testApp.submitForm(`/books/${id}`, { intent: 'toggle' })).status).toBe(303);
  await testApp.submitForm(`/books/${id}`, { intent: 'rename', title: 'Kindred (1979)' });
  const html = await (await testApp.fetch(`/books/${id}`)).text();
  expect(html).toContain('Mark unread');
  expect(html).toContain('<h1>Kindred (1979)</h1>');
});

it('answers an unknown path or book with the not-found page, a malformed id with 400', async () => {
  for (const path of ['/no-such-page', `/books/${crypto.randomUUID()}`]) {
    const missing = await testApp.fetch(path);
    expect(missing.status).toBe(404);
    expect(await missing.text()).toContain('Page not found');
  }
  expect((await testApp.fetch('/books/not-a-uuid')).status).toBe(400);
});

it('answers the health check in plain text', async () => {
  const health = await testApp.fetch('/health');
  expect(health.status).toBe(200);
  expect(await health.text()).toBe('ok');
});
