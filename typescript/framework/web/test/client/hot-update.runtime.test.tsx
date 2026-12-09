/**
 * The client update runtime of putnami-dev: what it does with an updated
 * route module and with each event of the dev server's channel.
 */
import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { Window } from 'happy-dom';
import { renderToString } from 'react-dom/server';
import { createMemoryRouter, Outlet, RouterProvider } from 'react-router';
import { toReactRouterRoutes } from '../../src/shared/react-router.types';
import {
  applyDevEvent,
  bunOverlayVisible,
  componentOf,
  createHotRuntime,
  DEV_EVENTS_PATH,
  DEV_OVERLAY_ID,
  type DevChannelActions,
  type DevEvent,
  closeDevChannel,
  openDevChannel,
  pageActions,
  type RefreshRuntime,
} from '../../src/client/dev/hot-update.dev';

const SPEC = { feature: 'typescript/web-application-delivery', requirement: 'dev-hot-update' } as const;

/** A refresh runtime that records what it was asked. */
function fakeRefresh(): RefreshRuntime & { registered: [unknown, string][]; refreshed: number } {
  const fake = {
    registered: [] as [unknown, string][],
    refreshed: 0,
    register(type: unknown, id: string) {
      fake.registered.push([type, id]);
    },
    performReactRefresh() {
      fake.refreshed++;
      return null;
    },
  };
  return fake;
}

/** Actions that record what the channel asked of the page. */
function recordedActions(): DevChannelActions & { calls: string[] } {
  const calls: string[] = [];
  return {
    calls,
    revalidate: () => calls.push('revalidate'),
    showError: (error) => calls.push(`error ${error.message}`),
    clearError: () => calls.push('clear'),
    reloadStylesheet: (href, previous) => calls.push(`stylesheet ${previous ? `${previous} -> ` : ''}${href}`),
    reload: () => calls.push('reload'),
  };
}

describe('componentOf', () => {
  it('reads the component of a builder, a plain default export, or nothing', () => {
    const Page = () => null;
    expect(componentOf({ default: { component: Page } })).toBe(Page);
    expect(componentOf({ default: Page })).toBe(Page);
    expect(componentOf({ default: { loader: true } })).toBeUndefined();
    expect(componentOf(undefined)).toBeUndefined();
  });
});

describe('the hot update runtime', () => {
  specTest(
    'refreshes the component of an updated page module under the id of its first version',
    { ...SPEC, check: 'a-page-module-update-refreshes-its-component' },
    () => {
      const refresh = fakeRefresh();
      const actions = recordedActions();
      const hot = createHotRuntime(refresh, actions);
      const First = () => null;
      const Second = () => null;
      hot.register('../src/app/page', { default: { component: First } });
      hot.update('../src/app/page', { default: { component: Second } });
      expect(refresh.registered).toEqual([
        [First, 'putnami-route:../src/app/page'],
        [Second, 'putnami-route:../src/app/page'],
      ]);
      expect(refresh.refreshed).toBe(1);
      expect(actions.calls).toEqual([]);
    },
  );

  specTest(
    'reloads the page for an update it cannot apply in place, and waits on one that does not build',
    { ...SPEC, check: 'a-page-module-update-refreshes-its-component' },
    () => {
      const refresh = fakeRefresh();
      const actions = recordedActions();
      const hot = createHotRuntime(refresh, actions);
      // Bun hands no module when the edit does not build: its overlay shows the error.
      hot.update('../src/app/page', undefined);
      expect(actions.calls).toEqual([]);
      hot.update('../src/app/page', { default: { notAComponent: true } });
      expect(actions.calls).toEqual(['reload']);
      // Without the project's react-refresh, no update applies in place.
      const bare = createHotRuntime(undefined, actions);
      bare.update('../src/app/page', { default: () => null });
      expect(actions.calls).toEqual(['reload', 'reload']);
      expect(refresh.refreshed).toBe(0);
    },
  );
});

describe('the events channel', () => {
  specTest(
    'revalidates the loaders of the open page once the restarted server answers',
    { ...SPEC, check: 'a-server-update-revalidates-the-loaders' },
    async () => {
      let loads = 0;
      const loader = () => ({ loads: ++loads });
      const hot = createHotRuntime(fakeRefresh(), pageActions({} as Document));
      const routes = hot.routes([
        {
          path: '/',
          id: 'root',
          children: [{ index: true, id: 'page', loader, Component: () => <p>page</p> }],
        },
      ]);
      const router = createMemoryRouter(toReactRouterRoutes(routes));
      while (!router.state.initialized) await Bun.sleep(5);
      expect(loads).toBe(1);
      // The dev channel sits at the root, and renders the page through an outlet.
      expect(renderToString(<RouterProvider router={router} />)).toContain('<p>page</p>');
      applyDevEvent({ type: 'server' }, pageActions({} as Document));
      while (router.state.revalidation !== 'idle' || loads < 2) await Bun.sleep(5);
      expect(loads).toBe(2);
      router.dispose();
    },
  );

  it('keeps a root layout and puts the channel beside it', async () => {
    const Layout = () => (
      <main>
        <Outlet />
      </main>
    );
    const hot = createHotRuntime(fakeRefresh(), recordedActions());
    const routes = hot.routes([
      {
        path: '/',
        id: 'root-layout',
        lazy: async () => ({ Component: Layout }),
        children: [{ index: true, id: 'page', Component: () => <p>page</p> }],
      },
    ]);
    const router = createMemoryRouter(toReactRouterRoutes(routes));
    while (!router.state.initialized) await Bun.sleep(5);
    expect(renderToString(<RouterProvider router={router} />)).toContain('<main><p>page</p></main>');
    router.dispose();
  });

  it('opens the events channel once and applies what it carries', () => {
    const opened: string[] = [];
    class FakeEventSource {
      onmessage: ((message: { data: string }) => void) | null = null;
      constructor(readonly url: string) {
        opened.push(url);
      }
      close(): void {}
    }
    const globals = globalThis as { EventSource?: unknown };
    const saved = globals.EventSource;
    globals.EventSource = FakeEventSource;
    try {
      const actions = recordedActions();
      const channel = openDevChannel(actions) as unknown as FakeEventSource;
      expect(openDevChannel(actions) as unknown).toBe(channel);
      expect(opened).toEqual([DEV_EVENTS_PATH]);
      channel.onmessage?.({ data: JSON.stringify({ type: 'server' }) });
      channel.onmessage?.({ data: 'not json' });
      expect(actions.calls).toEqual(['revalidate']);
    } finally {
      closeDevChannel();
      globals.EventSource = saved;
    }
  });

  it("does not count Bun's overlay as shown once Bun hid it, whatever text it keeps", () => {
    const window = new Window({ url: 'http://localhost:3000/' });
    const doc = window.document as unknown as Document;
    const host = doc.createElement('bun-hmr');
    const root = host.attachShadow({ mode: 'open' });
    root.innerHTML = '<div style="display:none">Build failed: src/app/page.tsx</div>';
    doc.body.append(host);
    expect(bunOverlayVisible(doc)).toBe(false);
    window.close();
  });

  it('maps each event to its action', () => {
    const actions = recordedActions();
    const events: DevEvent[] = [
      { type: 'server' },
      { type: 'error', error: { message: 'boom' } },
      { type: 'recovered' },
      { type: 'stylesheet', href: '/app.css' },
      { type: 'reload' },
    ];
    for (const event of events) applyDevEvent(event, actions);
    expect(actions.calls).toEqual(['revalidate', 'error boom', 'clear', 'stylesheet /app.css', 'reload']);
  });

  specTest(
    'shows an error with its file, line and fix, and clears it once fixed',
    { ...SPEC, check: 'an-error-event-shows-file-and-line-and-clears' },
    () => {
      const window = new Window({ url: 'http://localhost:3000/' });
      const doc = window.document as unknown as Document;
      const actions = pageActions(doc);
      applyDevEvent(
        {
          type: 'error',
          error: {
            message: 'Unexpected token',
            file: 'src/app/guestbook/loader.ts',
            line: 12,
            column: 3,
            fix: 'Close the object literal.',
            docs: 'https://putnami.dev/docs/errors',
            code: 'dev.syntax-error',
            also: [{ message: 'A second slip', file: 'src/app/page.tsx', line: 4, fix: 'Close the tag.' }],
          },
        },
        actions,
      );
      const overlay = doc.getElementById(DEV_OVERLAY_ID);
      expect(overlay?.textContent).toContain('dev.syntax-error');
      expect(overlay?.textContent).toContain('Unexpected token');
      expect(overlay?.textContent).toContain('src/app/guestbook/loader.ts:12:3');
      expect(overlay?.textContent).toContain('Fix: Close the object literal.');
      expect(overlay?.textContent).toContain('See https://putnami.dev/docs/errors');
      expect(overlay?.textContent).toContain('Also: A second slip (src/app/page.tsx:4)');
      expect(overlay?.textContent).toContain('Fix: Close the tag.');
      applyDevEvent({ type: 'recovered' }, actions);
      expect(doc.getElementById(DEV_OVERLAY_ID)).toBeNull();
      window.close();
    },
  );

  it('reloads the stylesheet the event names and keeps the others', () => {
    const window = new Window({ url: 'http://localhost:3000/' });
    const doc = window.document as unknown as Document;
    doc.head.innerHTML =
      '<link rel="stylesheet" href="/assets/app.css"><link rel="stylesheet" href="/assets/other.css">';
    applyDevEvent({ type: 'stylesheet', href: '/assets/app.css' }, pageActions(doc));
    const hrefs = Array.from(doc.querySelectorAll('link[rel="stylesheet"]')).map((link) => link.getAttribute('href'));
    expect(hrefs[0]).toBe('/assets/app.css');
    expect(hrefs[1]).toMatch(/^\/assets\/app\.css\?putnami-dev=\d+$/);
    expect(hrefs[2]).toBe('/assets/other.css');
    applyDevEvent(
      { type: 'stylesheet', href: '/assets/other.b2.css', previous: '/assets/other.css' },
      pageActions(doc),
    );
    const swapped = Array.from(doc.querySelectorAll('link[rel="stylesheet"]')).map((link) => link.getAttribute('href'));
    expect(swapped.some((h) => /^\/assets\/other\.b2\.css\?putnami-dev=\d+$/.test(h ?? ''))).toBe(true);
    window.close();
  });
});
