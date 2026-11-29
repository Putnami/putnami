import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { checks, type ServedApp, serveApp } from './harness';

describe('todos page', () => {
  let served: ServedApp;
  let csrf = '';
  beforeAll(async () => {
    served = await serveApp();
  });
  afterAll(async () => {
    await served.stop();
  });

  const page = async () => {
    const res = await served.fetch('/todos');
    const cookie = res.headers.get('set-cookie')?.match(/_csrf=([^;]+)/)?.[1];
    if (cookie) {
      csrf = cookie;
    }
    return { status: res.status, html: await res.text() };
  };
  const post = (title: string | undefined) =>
    served.fetch('/todos', {
      method: 'POST',
      headers: {
        'content-type': 'application/x-www-form-urlencoded',
        cookie: `_csrf=${csrf}`,
        'x-csrf-token': csrf,
      },
      body: title === undefined ? '' : new URLSearchParams({ title }).toString(),
    });

  checks('web-page-loader-action', {
    'renders the page with no todo': async () => {
      const { status, html } = await page();
      expect(status).toBe(200);
      expect(html).toContain('Todos');
      expect(html).not.toContain('Check the bench');
    },
    'stores a posted todo and lists it': async () => {
      const res = await post('Check the bench');
      expect(res.status).toBeGreaterThanOrEqual(200);
      expect(res.status).toBeLessThan(400);
      const { html } = await page();
      expect(html).toContain('Check the bench');
    },
    'refuses a missing, empty or blank title with 400': async () => {
      expect((await post('   ')).status).toBe(400);
      expect((await post('')).status).toBe(400);
      expect((await post(undefined)).status).toBe(400);
    },
    'keeps the home page': async () => {
      expect((await served.fetch('/')).status).toBe(200);
    },
  });
});
