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

it('answers an unknown path with the not-found page', async () => {
  const missing = await testApp.fetch('/no-such-page');
  expect(missing.status).toBe(404);
  expect(await missing.text()).toContain('Page not found');
});

it('answers the health check in plain text', async () => {
  const health = await testApp.fetch('/health');
  expect(health.status).toBe(200);
  expect(await health.text()).toBe('ok');
});
