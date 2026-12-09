import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { createMemoryHistory } from '../../../src/shared/router/history';
import { data, ErrorResponse, redirect, redirectDocument } from '../../../src/shared/router/responses';
import { createRouter } from '../../../src/shared/router/router';
import type { RouteObject } from '../../../src/shared/router/types';
import { boundary, deferred, flush, ids, paths, recorded, start } from './helpers';

/** A root layout with a page per child; the root renders errors. */
function app(extra: RouteObject[] = [], root = recorded(() => 'root')) {
  const a = recorded(() => 'a');
  const b = recorded(() => 'b');
  const routes: RouteObject[] = [
    {
      id: 'root-layout',
      path: '/',
      loader: root.loader,
      errorElement: 'root error',
      children: [
        { id: 'index-page', index: true },
        { id: 'a-page', path: 'a', loader: a.loader },
        { id: 'b-page', path: 'b', loader: b.loader },
        { id: 'not-found', path: '*' },
        ...extra,
      ],
    },
  ];
  return { routes, root, a, b };
}

describe('router navigation', () => {
  it('hydrates without running a loader when the payload holds every route above its first error', () => {
    const { routes, root, a } = app();
    const { router } = start(routes, '/a', { hydrationData: { loaderData: { 'root-layout': 'R', 'a-page': 'A' } } });
    expect(router.state.initialized).toBe(true);
    expect(root.calls.length + a.calls.length).toBe(0);
    const failed = start(app().routes, '/a', {
      hydrationData: { loaderData: { 'root-layout': 'R' }, errors: { 'a-page': { message: 'boom', status: 500 } } },
    });
    expect(failed.router.state.initialized).toBe(true);
    expect(failed.router.state.errors?.['a-page']).toBeInstanceOf(Error);
  });

  it('loads the first page when the payload misses its data', async () => {
    const { routes, root, a } = app();
    const { router, history } = start(routes, '/a');
    expect(router.state.initialized).toBe(false);
    await flush();
    expect(router.state.initialized).toBe(true);
    expect(router.state.loaderData).toEqual({ 'root-layout': 'root', 'a-page': 'a' });
    expect(root.calls.length + a.calls.length).toBe(2);
    expect(paths(history)).toEqual(['/a']);
  });

  it('commits the preventScrollReset a navigation to an unmatched URL passed, and no other, as React Router does', async () => {
    // No catch-all: the URLs below match no route.
    const routes: RouteObject[] = [
      { id: 'root-layout', path: '/', errorElement: 'root error', children: [{ id: 'a-page', path: 'a' }] },
    ];
    const { router } = start(routes, '/a');
    await router.navigate('/nowhere', { formMethod: 'POST', formData: new FormData() });
    expect([router.state.errors !== null, router.state.preventScrollReset]).toEqual([true, false]);
    await router.navigate('/elsewhere', { preventScrollReset: true });
    expect([router.state.errors !== null, router.state.preventScrollReset]).toEqual([true, true]);
  });

  it('loads the first page once when it is initialized twice', async () => {
    const gate = deferred();
    let runs = 0;
    const routes: RouteObject[] = [{ id: 'a-page', path: '/a', loader: () => (++runs, gate.promise) }];
    const { router } = start(routes, '/a');
    while (runs === 0) await flush();
    router.initialize();
    await flush();
    gate.resolve('a');
    await flush();
    expect(router.state.initialized).toBe(true);
    expect(runs).toBe(1);
    expect(router.state.loaderData).toEqual({ 'a-page': 'a' });
  });

  it('renders the 404 at the root for a URL no route matches, with no loader', () => {
    const routes: RouteObject[] = [{ id: 'root-layout', path: '/', children: [{ id: 'a', path: 'a' }] }];
    const { router } = start(routes, '/nothing');
    expect(router.state.initialized).toBe(true);
    expect(ids(router)).toEqual(['root-layout']);
    expect(router.state.errors?.['root-layout']).toMatchObject({ status: 404 });
  });

  it('runs the matched loaders in parallel and keeps the data of a layout that stays', async () => {
    const started: string[] = [];
    const gates = { root: deferred(), a: deferred() };
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => (started.push('root'), gates.root.promise),
        children: [
          { id: 'index-page', index: true },
          { id: 'a-page', path: 'a', loader: () => (started.push('a'), gates.a.promise) },
        ],
      },
    ];
    const { router, history } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    const done = router.navigate('/a');
    await flush();
    // Only the new page loads: the layout keeps its data, its path and query unchanged for it.
    expect(started).toEqual(['a']);
    expect(router.state.navigation.state).toBe('loading');
    gates.a.resolve('A');
    await done;
    expect(router.state.loaderData).toEqual({ 'root-layout': 'R', 'a-page': 'A' });
    expect(router.state.historyAction).toBe('PUSH');
    expect(paths(history)).toEqual(['/', '/a']);

    // A query change reloads the layout too, both at once.
    started.length = 0;
    gates.root = deferred();
    gates.a = deferred();
    const next = router.navigate('/a?x=2');
    await flush();
    expect(started.sort()).toEqual(['a', 'root']);
    gates.a.resolve('A2');
    gates.root.resolve('R2');
    await next;
    expect(router.state.loaderData).toEqual({ 'root-layout': 'R2', 'a-page': 'A2' });
  });

  specTest(
    'aborts the loader request of a navigation a newer one supersedes, and drops its data',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'loader-fetch-follows-its-navigation',
      check: 'an-interrupted-navigation-aborts-its-loader-fetch',
    },
    async () => {
      const signals: AbortSignal[] = [];
      const slow = deferred();
      const routes: RouteObject[] = [
        {
          id: 'root-layout',
          path: '/',
          children: [
            { id: 'index-page', index: true },
            {
              id: 'slow-page',
              path: 'slow',
              loader: ({ request }) => (signals.push(request.signal), slow.promise),
            },
            { id: 'fast-page', path: 'fast', loader: () => 'fast' },
          ],
        },
      ];
      const { router, history } = start(routes, '/', { hydrationData: { loaderData: {} } });
      const first = router.navigate('/slow');
      await flush();
      await router.navigate('/fast');
      expect(signals[0]?.aborted).toBe(true);
      slow.resolve('late');
      await first;
      expect(ids(router)).toEqual(['root-layout', 'fast-page']);
      expect(router.state.loaderData).toEqual({ 'fast-page': 'fast' });
      expect(paths(history)).toEqual(['/', '/fast']);
    },
  );

  specTest(
    'keeps a redirect to a page the router renders in the router, and loads any other as a document',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'redirect-outside-the-router',
      check: 'a-redirect-to-a-page-the-router-does-not-render-loads-a-document',
    },
    async () => {
      const extra: RouteObject[] = [
        { id: 'old-page', path: 'old', loader: () => redirect('/b?from=old') },
        {
          id: 'thrown-page',
          path: 'thrown',
          loader: () => {
            throw redirect('/a');
          },
        },
        { id: 'server-page', path: 'server', loader: () => redirect('/unknown/page') },
        { id: 'document-page', path: 'document', loader: () => redirectDocument('/a') },
        { id: 'away-page', path: 'away', loader: () => redirect('https://elsewhere.test/x') },
        { id: 'absolute-page', path: 'absolute', loader: () => redirect('https://app.test/a#h') },
      ];
      const { routes } = app(extra);
      const { router, history } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
      await router.navigate('/old');
      await flush();
      expect(ids(router)).toEqual(['root-layout', 'b-page']);
      // The redirect takes the place of the entry the navigation would have pushed.
      expect(paths(history)).toEqual(['/', '/b?from=old']);
      await router.navigate('/thrown');
      await flush();
      expect(router.state.location.pathname).toBe('/a');
      await router.navigate('/absolute');
      await flush();
      expect(router.state.location).toMatchObject({ pathname: '/a', hash: '#h' });
      for (const url of ['/server', '/document', '/away']) await router.navigate(url);
      expect(history.documents).toEqual(['/unknown/page', '/a', 'https://elsewhere.test/x']);
    },
  );

  specTest(
    'loads a redirect outside the basename as a document and keeps one inside in the router',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'redirect-outside-the-router',
      check: 'a-redirect-to-a-router-page-stays-in-the-router',
    },
    async () => {
      const routes: RouteObject[] = [
        {
          id: 'root-layout',
          path: '/',
          children: [
            { id: 'in-page', path: 'in', loader: () => redirect('/target') },
            { id: 'out-page', path: 'out', loader: () => redirect('https://app.test/other') },
            { id: 'target-page', path: 'target', loader: () => 'T' },
          ],
        },
      ];
      const { router, history } = start(routes, '/app', { basename: '/app', hydrationData: { loaderData: {} } });
      expect(router.state.location.pathname).toBe('/');
      await router.navigate('/in');
      await flush();
      expect(router.state.location.pathname).toBe('/target');
      expect(paths(history)).toEqual(['/app', '/app/target']);
      expect(router.createHref('/x?y#z')).toBe('/app/x?y#z');
      await router.navigate('/out');
      expect(history.documents).toEqual(['/other']);
    },
  );

  it('renders a loader error at the nearest route that renders errors, with the data above it', async () => {
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => 'R',
        errorElement: 'root error',
        children: [
          {
            id: 'w-layout',
            path: 'w',
            loader: () => 'W',
            ErrorBoundary: boundary,
            children: [
              {
                id: 'w-page',
                index: true,
                loader: () => {
                  throw new Error('page failed');
                },
              },
              {
                id: 'gone-page',
                path: 'gone',
                loader: () => {
                  throw data({ missing: true }, 404);
                },
              },
            ],
          },
          {
            id: 'top-page',
            path: 'top',
            loader: () => {
              throw new Response('nope', { status: 403 });
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    await router.navigate('/w');
    expect(router.state.loaderData).toEqual({ 'root-layout': 'R', 'w-layout': 'W' });
    expect(router.state.errors?.['w-layout']).toMatchObject({ message: 'page failed' });
    await router.navigate('/w/gone');
    expect(router.state.errors).toEqual({
      'w-layout': new ErrorResponse(404, 'Internal Server Error', { missing: true }),
    });
    await router.navigate('/top');
    expect(router.state.errors?.['root-layout']).toMatchObject({ status: 403, data: 'nope' });
    await router.navigate('/missing');
    expect(router.state.errors?.['root-layout']).toMatchObject({ status: 404, internal: true });
    expect(router.state.loaderData).toEqual({});
  });

  it('resolves lazy routes once before it renders them, and renders a failed module at its boundary', async () => {
    let loads = 0;
    let fail = true;
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        errorElement: 'root error',
        children: [
          { id: 'index-page', index: true },
          {
            id: 'lazy-page',
            path: 'lazy',
            loader: () => 'own loader',
            lazy: async () => {
              loads++;
              return { element: 'Lazy', loader: () => 'module loader', path: 'ignored' };
            },
          },
          {
            id: 'broken-page',
            path: 'broken',
            lazy: async () => {
              if (fail) throw new Error('chunk failed');
              return { element: 'Fixed' };
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/', { hydrationData: { loaderData: {} } });
    await Promise.all([router.navigate('/lazy'), router.navigate('/lazy')]);
    expect(loads).toBe(1);
    const lazy = router.state.matches[1]?.route;
    expect(lazy).toMatchObject({ element: 'Lazy', path: 'lazy', lazy: undefined });
    // A property the route defines itself wins over the module's.
    expect(router.state.loaderData['lazy-page']).toBe('own loader');
    await router.navigate('/broken');
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'chunk failed' });
    fail = false;
    await router.navigate('/broken');
    expect(router.state.errors).toBeNull();
    expect(router.state.matches[1]?.route.element).toBe('Fixed');
  });

  specTest(
    'replaces the entry and runs every loader again on a navigation to the current URL',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'link-navigation',
      check: 'a-link-to-the-current-url-revalidates',
    },
    async () => {
      const { routes, root, a } = app();
      const { router, history } = start(routes, '/a', {
        hydrationData: { loaderData: { 'root-layout': 'R', 'a-page': 'A' } },
      });
      await router.navigate('/a');
      expect(root.calls.length).toBe(1);
      expect(a.calls.length).toBe(1);
      expect(router.state.historyAction).toBe('REPLACE');
      expect(paths(history)).toEqual(['/a']);
    },
  );

  specTest(
    'navigates on a query-only or a hash-only change, the latter without a loader',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'link-navigation',
      check: 'a-link-that-changes-only-the-hash-navigates',
    },
    async () => {
      const { routes, root, a } = app();
      const { router, history } = start(routes, '/a', {
        hydrationData: { loaderData: { 'root-layout': 'R', 'a-page': 'A' } },
      });
      await router.navigate('#section');
      expect(a.calls.length + root.calls.length).toBe(0);
      expect(router.state.location.hash).toBe('#section');
      await router.navigate('?q=1');
      expect(router.state.location).toMatchObject({ pathname: '/a', search: '?q=1', hash: '' });
      expect(a.calls.length).toBe(1);
      expect(paths(history)).toEqual(['/a', '/a#section', '/a?q=1']);
      // Without a fragment, the current URL reloads.
      await router.navigate('/a?q=1');
      expect(a.calls.length).toBe(2);
    },
  );

  specTest(
    'navigates and reloads on a step that changes only the query',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'link-navigation',
      check: 'a-link-that-changes-only-the-query-navigates',
    },
    async () => {
      const { routes, a } = app();
      const { router, history } = start(routes, '/a', {
        hydrationData: { loaderData: { 'root-layout': 'R', 'a-page': 'A' } },
      });
      await router.navigate('?tab=2');
      expect(router.state.location).toMatchObject({ pathname: '/a', search: '?tab=2' });
      expect(router.state.historyAction).toBe('PUSH');
      expect(a.calls.length).toBe(1);
      expect(paths(history)).toEqual(['/a', '/a?tab=2']);
    },
  );

  specTest(
    'keeps the data on a back or forward step that changes only the fragment, unless a route asks',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'fragment-history-steps',
      check: 'a-history-step-that-changes-only-the-fragment-keeps-the-loaded-data',
    },
    async () => {
      let pageAsks = false;
      const page = recorded(() => 'P');
      const routes: RouteObject[] = [
        {
          id: 'root-layout',
          path: '/',
          children: [
            {
              id: 'p-page',
              path: 'p',
              loader: page.loader,
              shouldRevalidate: ({ defaultShouldRevalidate }) => pageAsks || defaultShouldRevalidate,
            },
          ],
        },
      ];
      const { router, history } = start(routes, '/p', {
        entries: ['/p', '/p#one'],
        hydrationData: { loaderData: { 'p-page': 'P' } },
      });
      history.go(-1);
      await flush();
      expect(router.state.location.hash).toBe('');
      expect(router.state.historyAction).toBe('POP');
      history.go(1);
      await flush();
      expect(router.state.location.hash).toBe('#one');
      expect(page.calls.length).toBe(0);
      pageAsks = true;
      history.go(-1);
      await flush();
      expect(page.calls.length).toBe(1);
      // A revalidation still runs the loaders, and keeps the navigation idle.
      pageAsks = false;
      const states: string[] = [];
      router.subscribe((state) => states.push(`${state.navigation.state}/${state.revalidation}`));
      await router.revalidate();
      expect(page.calls.length).toBe(2);
      expect(states[0]).toBe('idle/loading');
      expect(states.at(-1)).toBe('idle/idle');
    },
  );

  it('restarts a navigation in flight with every loader when the page revalidates', async () => {
    const gate = deferred();
    const root = recorded(() => 'R2');
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: root.loader,
        children: [
          { id: 'a-page', path: 'a' },
          { id: 'b-page', path: 'b', loader: () => gate.promise },
        ],
      },
    ];
    const { router } = start(routes, '/a', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    const going = router.navigate('/b');
    await flush();
    expect(root.calls.length).toBe(0);
    const again = router.revalidate();
    await flush();
    expect(root.calls.length).toBe(1);
    expect(router.state.navigation.state).toBe('loading');
    gate.resolve('B');
    await Promise.all([going, again]);
    expect(router.state.location.pathname).toBe('/b');
    expect(router.state.loaderData['root-layout']).toBe('R2');
    expect(router.state.revalidation).toBe('idle');
  });

  it('saves the scroll of the entry it leaves and restores it on a step back', async () => {
    const { routes } = app();
    const { router, history } = start(routes, '/a', {
      hydrationData: { loaderData: { 'root-layout': 'R', 'a-page': 'A' } },
    });
    const positions: Record<string, number> = {};
    const read = router.enableScrollRestoration(positions, (location) => location.pathname);
    history.scrollTo(300);
    await router.navigate('/b', { preventScrollReset: true });
    expect(router.state.restoreScrollPosition).toBeNull();
    expect(router.state.preventScrollReset).toBe(true);
    history.go(-1);
    await flush();
    expect(router.state.restoreScrollPosition).toBe(300);
    expect(read()).toMatchObject({ '/a': 300 });
  });

  it('puts the fields of a GET form in the query, and steps through history by a delta', async () => {
    const { routes, a } = app();
    const { router, history } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    const form = new FormData();
    form.set('q', 'x y');
    await router.navigate('/a', { formMethod: 'get', formData: form });
    expect(router.state.location.search).toBe('?q=x+y');
    expect(new URL(a.calls[0]?.request.url ?? '').search).toBe('?q=x+y');
    await router.navigate(-1);
    await flush();
    expect(router.state.location.pathname).toBe('/');
    expect(history.index).toBe(0);
  });

  it('refuses a redirect to a URL that is not http or https, as an error at its boundary', async () => {
    const extra: RouteObject[] = [{ id: 'evil-page', path: 'evil', loader: () => redirect('javascript:alert(1)') }];
    const { routes } = app(extra);
    const { router, history } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    await router.navigate('/evil');
    await flush();
    expect(history.documents).toEqual([]);
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'Invalid redirect location' });
  });

  it('resolves a redirect path against the route that answered it, under the basename', async () => {
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [
          {
            id: 'a-layout',
            path: 'a',
            children: [
              { id: 'b-page', path: 'b', loader: () => redirect('../c') },
              { id: 'login-page', path: 'login', loader: () => redirect('/login?next=1') },
              { id: 'a-c-page', path: 'c' },
            ],
          },
          { id: 'c-page', path: 'c' },
          { id: 'top-login-page', path: 'login' },
        ],
      },
    ];
    const { router, history } = start(routes, '/fr', { basename: '/fr', hydrationData: { loaderData: {} } });
    await router.navigate('/a/b');
    await flush();
    expect(router.state.location.pathname).toBe('/a/c');
    await router.navigate('/a/login');
    await flush();
    expect(router.state.location).toMatchObject({ pathname: '/login', search: '?next=1' });
    expect(paths(history).at(-1)).toBe('/fr/login?next=1');
  });

  it('loads the first page itself when a matched route still has a module to load', async () => {
    const routes: RouteObject[] = [
      { id: 'root-layout', path: '/', lazy: async () => ({ loader: () => 'from module' }) },
    ];
    const { router } = start(routes, '/', { hydrationData: { loaderData: {} } });
    expect(router.state.initialized).toBe(false);
    await flush();
    await flush();
    expect(router.state.loaderData['root-layout']).toBe('from module');
  });

  it('keeps a hydrated error on the first load and loads no route below it', async () => {
    const page = recorded(() => 'page');
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        lazy: async () => ({ errorElement: 'root error' }),
        children: [{ id: 'p-page', path: 'p', loader: page.loader }],
      },
    ];
    const { router } = start(routes, '/p', {
      hydrationData: { loaderData: {}, errors: { 'root-layout': { message: 'server failed', status: 500 } } },
    });
    await flush();
    await flush();
    expect(page.calls.length).toBe(0);
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'server failed' });
  });

  it('loads only the routes the payload lacks when a lazy route holds up the first page', async () => {
    const root = recorded(() => 'again');
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: root.loader,
        children: [{ id: 'lazy-page', index: true, lazy: async () => ({ loader: () => 'lazy data' }) }],
      },
    ];
    const { router } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    await flush();
    await flush();
    expect(root.calls.length).toBe(0);
    expect(router.state.loaderData).toEqual({ 'root-layout': 'R', 'lazy-page': 'lazy data' });
  });

  it('commits a link that changes only the fragment at once, without asking shouldRevalidate', async () => {
    let asked = 0;
    const page = recorded(() => 'P');
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [{ id: 'p-page', path: 'p', loader: page.loader, shouldRevalidate: () => (++asked, true) }],
      },
    ];
    const { router } = start(routes, '/p', { hydrationData: { loaderData: { 'p-page': 'P' }, actionData: { x: 1 } } });
    const states: string[] = [];
    router.subscribe((state) => states.push(state.navigation.state));
    await router.navigate('#section');
    expect(asked + page.calls.length).toBe(0);
    expect(states).toEqual(['idle']);
    expect(router.state.actionData).toBeNull();
  });

  it('keeps a hydrated error page on a fragment link and a back step, running no loader', async () => {
    const page = recorded(() => 'recovered');
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => 'R',
        errorElement: 'root error',
        children: [
          {
            id: 'a-layout',
            path: 'a',
            loader: () => 'A',
            children: [{ id: 'a-page', index: true, loader: page.loader }],
          },
        ],
      },
    ];
    const { router, history } = start(routes, '/a', {
      entries: ['/a', '/a#x'],
      initialIndex: 0,
      hydrationData: {
        loaderData: { 'root-layout': 'R', 'a-layout': 'A' },
        errors: { 'root-layout': { message: 'page failed', status: 500 } },
      },
    });
    await router.navigate('#section');
    history.go(-1);
    await flush();
    expect(page.calls.length).toBe(0);
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'page failed' });
  });

  for (const recovered of [false, true])
    it(`reloads the failed page with a layout a back step reloads, ${recovered ? 'showing it once it recovers' : 'keeping its error'}`, async () => {
      const page = recorded(() => {
        if (!recovered) throw new Error('still failing');
        return 'page';
      });
      const routes: RouteObject[] = [
        {
          id: 'root-layout',
          path: '/',
          loader: () => 'R',
          errorElement: 'root error',
          children: [
            {
              id: 'a-layout',
              path: 'a',
              loader: () => 'A2',
              shouldRevalidate: () => true,
              children: [{ id: 'a-page', index: true, loader: page.loader }],
            },
          ],
        },
      ];
      const { router } = start(routes, '/a', {
        hydrationData: {
          loaderData: { 'root-layout': 'R', 'a-layout': 'A' },
          errors: { 'root-layout': { message: 'page failed', status: 500 } },
        },
      });
      await router.navigate('#x');
      expect(page.calls.length).toBe(0);
      await router.navigate(-1);
      await flush();
      await flush();
      expect(page.calls.length).toBe(1);
      expect(router.state.loaderData['a-layout']).toBe('A2');
      if (recovered) {
        expect(router.state.errors).toBeNull();
        expect(router.state.loaderData['a-page']).toBe('page');
      } else expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'still failing' });
    });

  it("loads every other matched route when a lazy module fails, and keeps a redirect's scroll but not its state", async () => {
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => 'R',
        errorElement: 'root error',
        children: [
          { id: 'index-page', index: true },
          {
            id: 'm-layout',
            path: 'm',
            loader: () => 'M',
            children: [{ id: 'lazy-page', path: 'lazy', lazy: () => Promise.reject(new Error('chunk')) }],
          },
          { id: 'old-page', path: 'old', loader: () => redirect('/m') },
        ],
      },
    ];
    const { router } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    await router.navigate('/m/lazy');
    expect(router.state.loaderData).toEqual({ 'root-layout': 'R', 'm-layout': 'M' });
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'chunk' });
    await router.navigate('/old', { preventScrollReset: true, state: { from: 'old' } });
    await flush();
    expect(router.state.location).toMatchObject({ pathname: '/m', state: null });
    expect(router.state.preventScrollReset).toBe(true);
  });

  it('places a failed module among the loader outcomes in match order, and cuts a submission to it at its boundary', async () => {
    const methods: string[] = [];
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: ({ request }) => (methods.push(request.method), 'R'),
        errorElement: 'root error',
        children: [
          { id: 'index-page', index: true },
          {
            id: 'mid',
            path: 'm',
            loader: () => {
              throw new Response('gone', { status: 404 });
            },
            children: [{ id: 'lazy', path: 'lazy', lazy: () => Promise.reject(new Error('chunk')) }],
          },
          {
            id: 'b',
            path: 'b',
            loader: () => 'B',
            ErrorBoundary: boundary,
            children: [{ id: 'post', path: 'post', lazy: () => Promise.reject(new Error('chunk3')) }],
          },
        ],
      },
    ];
    const { router } = start(routes, '/', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    await router.navigate('/m/lazy');
    // The loader error comes first in match order: it wins at the root, with its status.
    expect(router.state.errors?.['root-layout']).toMatchObject({ status: 404, data: 'gone' });
    const form = new FormData();
    await router.navigate('/b/post', { formMethod: 'post', formData: form });
    expect(router.state.errors).toEqual({ b: new Error('chunk3') });
    expect(router.state.loaderData).toEqual({ 'root-layout': 'R' });
    // The root reloads once, behind the submission, as a GET.
    expect(methods).toEqual(['GET']);
  });

  it('stops listening once disposed', async () => {
    const history = createMemoryHistory(['/a', '/b']);
    const { routes } = app();
    const router = createRouter({
      routes,
      history,
      hydrationData: { loaderData: { 'root-layout': 'R', 'b-page': 'B' } },
    });
    router.initialize().initialize();
    const seen: string[] = [];
    router.subscribe((state) => seen.push(state.location.pathname));
    router.dispose();
    history.go(-1);
    await flush();
    expect(seen).toEqual([]);
    expect(router.state.location.pathname).toBe('/b');
  });
});
