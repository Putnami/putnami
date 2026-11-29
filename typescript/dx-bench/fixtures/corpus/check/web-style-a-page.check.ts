import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { checks, type ServedApp, serveApp } from './harness';

describe('pricing page styles', () => {
  let served: ServedApp;
  let html = '';
  let css = '';
  beforeAll(async () => {
    served = await serveApp();
    const res = await served.fetch('/pricing');
    html = res.status === 200 ? await res.text() : '';
    // The stylesheets the page links in its head, as a browser loads them.
    const head = html.slice(0, Math.max(0, html.indexOf('</head>')));
    const hrefs = [...head.matchAll(/<link[^>]*rel="stylesheet"[^>]*href="([^"]+)"/g)].map((m) => m[1] ?? '');
    for (const href of hrefs) {
      const sheet = await served.fetch(href);
      if (sheet.ok) {
        css += await sheet.text();
      }
    }
  });
  afterAll(async () => {
    await served.stop();
  });

  checks('web-style-a-page', {
    'renders the pricing page': async () => {
      expect(html).toMatch(/<h1[^>]*>Pricing<\/h1>/);
      expect(html).toContain('Pro plan');
    },
    'styles the heading with Tailwind classes compiled at build time': async () => {
      const heading = html.match(/<h1[^>]*class="([^"]*)"[^>]*>Pricing<\/h1>/)?.[1] ?? '';
      expect(heading.split(/\s+/)).toEqual(expect.arrayContaining(['text-3xl', 'font-bold']));
      // Tailwind's own output, which a hand-written rule does not reproduce: its theme variables.
      expect(css).toMatch(/\.text-3xl\s*\{[^}]*var\(--text-3xl\)/);
      expect(css).toMatch(/\.font-bold\s*\{[^}]*--tw-font-weight/);
    },
    'styles the card with a scoped CSS Module class': async () => {
      const card = html.match(/<[a-z]+[^>]*class="([^"]*)"[^>]*>Pro plan</)?.[1] ?? '';
      const scoped = card.split(/\s+/).find((name) => /^card_[\w-]+$/.test(name));
      expect(scoped).toBeDefined();
      expect(css).toMatch(new RegExp(`\\.${scoped}\\s*\\{[^}]*border`));
    },
    'keeps the home page': async () => {
      expect((await served.fetch('/')).status).toBe(200);
    },
  });
});
