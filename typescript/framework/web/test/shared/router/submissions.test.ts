import { describe, expect, it } from 'bun:test';
import { createMemoryHistory } from '../../../src/shared/router/history';
import { data, redirect } from '../../../src/shared/router/responses';
import { createRouter } from '../../../src/shared/router/router';
import type { LoaderArgs, RouteObject } from '../../../src/shared/router/types';
import { boundary, deferred, flush, ids, paths, recorded, start } from './helpers';

const form = (fields: Record<string, string>) => {
  const body = new FormData();
  for (const [key, value] of Object.entries(fields)) body.set(key, value);
  return body;
};

/** A page whose loader reads a counter its action changes, under a layout that counts its own loads. */
function app(action: (args: LoaderArgs) => unknown = () => 'saved') {
  const store = { count: 0 };
  const layout = recorded(() => `layout ${store.count}`);
  const page = recorded(() => store.count);
  const actions: LoaderArgs[] = [];
  const routes: RouteObject[] = [
    {
      id: 'root-layout',
      path: '/',
      loader: layout.loader,
      errorElement: 'root error',
      children: [
        { id: 'index-page', index: true },
        {
          id: 'c-page',
          path: 'c',
          loader: page.loader,
          action: async (args) => {
            actions.push(args);
            store.count++;
            return action(args);
          },
        },
        { id: 'r-page', path: 'r', loader: () => 'R' },
        {
          id: 'w-layout',
          path: 'w',
          children: [{ id: 'w-index-page', index: true, action: () => 'index action' }],
        },
        { id: 'readonly-page', path: 'readonly' },
      ],
    },
  ];
  const hydrationData = { loaderData: { 'root-layout': 'layout 0', 'c-page': 0 } };
  return { routes, store, layout, page, actions, hydrationData };
}

describe('router submissions', () => {
  it('tells a submission its action redirected back to the page it left, and no other', async () => {
    for (const [target, returns] of [
      ['/c', 1],
      ['/c#new', 1],
      ['/c?page=2', 0],
      ['/r', 0],
    ] as const) {
      const { routes, hydrationData } = app(() => redirect(target));
      const { router } = start(routes, '/c', { hydrationData });
      const shown: unknown[] = [];
      await router.navigate('/c', {
        formMethod: 'post',
        formData: form({}),
        // The fresh page is committed by then.
        onReturn: () => shown.push(router.state.loaderData['c-page']),
      });
      expect({ target, shown }).toEqual({ target, shown: returns ? [1] : [] });
    }
    const { routes, hydrationData } = app(() => 'saved');
    const { router } = start(routes, '/c', { hydrationData });
    let returned = false;
    await router.navigate('/c', { formMethod: 'post', formData: form({}), onReturn: () => (returned = true) });
    expect(returned).toBe(false);
  });

  it('submits to the action, then runs the loaders again with its data', async () => {
    const { routes, layout, page, actions, hydrationData } = app();
    const { router, history } = start(routes, '/c', { hydrationData });
    const states: string[] = [];
    router.subscribe((state) => states.push(state.navigation.state));
    await router.navigate('/c', { formMethod: 'post', formData: form({ name: 'x' }) });
    expect(actions[0]?.request.method).toBe('POST');
    expect((await actions[0]?.request.formData())?.get('name')).toBe('x');
    expect(states).toEqual(['submitting', 'loading', 'idle']);
    expect(router.state.actionData).toEqual({ 'c-page': 'saved' });
    expect(router.state.loaderData).toEqual({ 'root-layout': 'layout 1', 'c-page': 1 });
    expect(layout.calls.length + page.calls.length).toBe(2);
    expect(paths(history)).toEqual(['/c', '/c']);
    // The next navigation clears the action data.
    await router.navigate('/r');
    expect(router.state.actionData).toBeNull();
  });

  it('reloads only new routes after a submission that says it changes nothing the page shows', async () => {
    const { routes, layout, page, hydrationData } = app();
    const { router } = start(routes, '/c', { hydrationData });
    await router.navigate('/c', { formMethod: 'post', formData: form({}), defaultShouldRevalidate: false });
    expect(layout.calls.length + page.calls.length).toBe(0);
    expect(router.state.loaderData['c-page']).toBe(0);
  });

  it('reloads nothing after an action that answers a status of 400 or more', async () => {
    const { routes, page, hydrationData } = app(() => data({ invalid: true }, 422));
    const { router } = start(routes, '/c', { hydrationData });
    await router.navigate('/c', { formMethod: 'post', formData: form({}) });
    expect(router.state.actionData).toEqual({ 'c-page': { invalid: true } });
    expect(page.calls.length).toBe(0);
  });

  it('renders an action error at its boundary and runs the loaders above it only', async () => {
    const page = recorded(() => 'P');
    const layout = recorded(() => 'L');
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: layout.loader,
        children: [
          {
            id: 'c-page',
            path: 'c',
            loader: page.loader,
            ErrorBoundary: boundary,
            action: () => {
              throw new Error('rejected');
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/c', { hydrationData: { loaderData: { 'root-layout': 'L0', 'c-page': 'P0' } } });
    await router.navigate('/c', { formMethod: 'post', formData: form({}) });
    expect(router.state.errors).toEqual({ 'c-page': new Error('rejected') });
    expect(layout.calls.length).toBe(1);
    expect(page.calls.length).toBe(0);
    expect(router.state.loaderData['root-layout']).toBe('L');
  });

  it('lets the call site revalidate after an action status of 400 or more', async () => {
    const { routes, page, hydrationData } = app(() => data({ invalid: true }, 422));
    const { router } = start(routes, '/c', { hydrationData });
    await router.navigate('/c', { formMethod: 'post', formData: form({}), defaultShouldRevalidate: true });
    expect(page.calls.length).toBe(1);
  });

  it('reads every loader again on a step that interrupts a submission', async () => {
    const gate = deferred();
    const { routes, layout, hydrationData } = app(() => gate.promise);
    const { router } = start(routes, '/c', { hydrationData });
    const submitting = router.navigate('/c', { formMethod: 'post', formData: form({}) });
    await flush();
    await router.navigate('/r');
    expect(layout.calls.length).toBe(1);
    expect(router.state.loaderData['root-layout']).toBe('layout 1');
    gate.resolve('late');
    await submitting;
    expect(router.state.location.pathname).toBe('/r');
  });

  it('answers 405 for a route without an action, and sends a post to a layout to its index action', async () => {
    const { routes, hydrationData } = app();
    const { router } = start(routes, '/c', { hydrationData });
    await router.navigate('/readonly', { formMethod: 'post', formData: form({}) });
    expect(router.state.errors?.['root-layout']).toMatchObject({ status: 405 });
    await router.navigate('/w', { formMethod: 'post', formData: form({}) });
    expect(router.state.actionData).toEqual({ 'w-index-page': 'index action' });
  });

  it('follows an action redirect and runs every loader of its target', async () => {
    const { routes, layout, hydrationData } = app(() => redirect('/r'));
    const { router, history } = start(routes, '/c', { hydrationData });
    await router.navigate('/c', { formMethod: 'post', formData: form({}) });
    await flush();
    expect(ids(router)).toEqual(['root-layout', 'r-page']);
    expect(router.state.loaderData['root-layout']).toBe('layout 1');
    expect(layout.calls.length).toBe(1);
    expect(paths(history)).toEqual(['/c', '/r']);
  });
});

describe('router fetchers', () => {
  it('loads a route through a keyed fetcher, and a newer call on the key aborts the older', async () => {
    const gates = [deferred(), deferred()];
    const signals: AbortSignal[] = [];
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        errorElement: 'root error',
        children: [
          { id: 'index-page', index: true },
          {
            id: 'search-page',
            path: 'search',
            loader: ({ request }) => {
              signals.push(request.signal);
              return gates[signals.length - 1]?.promise;
            },
          },
          {
            id: 'bad-page',
            path: 'bad',
            loader: () => {
              throw new Error('bad');
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/', { hydrationData: { loaderData: {} } });
    const first = router.fetch('k', undefined, '/search?q=a');
    await flush();
    expect(router.getFetcher('k').state).toBe('loading');
    const second = router.fetch('k', undefined, '/search?q=ab');
    await flush();
    expect(signals[0]?.aborted).toBe(true);
    gates[0]?.resolve('a');
    gates[1]?.resolve('ab');
    await Promise.all([first, second]);
    expect(router.getFetcher('k')).toEqual({ state: 'idle', data: 'ab' });
    await router.fetch('e', undefined, '/bad');
    expect(router.getFetcher('e')).toEqual({ state: 'idle', data: undefined });
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'bad' });
    await router.fetch('n', undefined, '/nowhere');
    expect(router.state.errors?.['root-layout']).toMatchObject({ status: 404 });
    expect(router.getFetcher('unknown')).toEqual({ state: 'idle' });
  });

  it('submits through a fetcher, then reloads the page and the loaded fetchers', async () => {
    const { routes, page, hydrationData } = app();
    const { router } = start(routes, '/c', { hydrationData });
    await router.fetch('reader', undefined, '/c');
    expect(router.getFetcher('reader').data).toBe(0);
    const states: string[] = [];
    router.subscribe((state) => {
      const fetcher = state.fetchers.get('writer');
      if (fetcher && states.at(-1) !== fetcher.state) states.push(fetcher.state);
    });
    await router.fetch('writer', undefined, '/c', { formMethod: 'post', formData: form({}) });
    await flush();
    expect(states).toEqual(['submitting', 'loading', 'idle']);
    expect(router.getFetcher('writer').data).toBe('saved');
    expect(router.state.loaderData['c-page']).toBe(1);
    expect(router.getFetcher('reader').data).toBe(1);
    // A fetcher submission leaves the navigation idle.
    expect(router.state.navigation.state).toBe('idle');
    expect(page.calls.length).toBeGreaterThanOrEqual(3);
  });

  it('reloads nothing after a fetcher submission without revalidation, or one that failed', async () => {
    const { routes, page, hydrationData } = app();
    const { router } = start(routes, '/c', { hydrationData });
    await router.fetch('w', undefined, '/c', {
      formMethod: 'post',
      formData: form({}),
      defaultShouldRevalidate: false,
    });
    expect(page.calls.length).toBe(0);
    expect(router.getFetcher('w')).toMatchObject({ state: 'idle', data: 'saved' });
    await router.fetch('x', undefined, '/readonly', { formMethod: 'post', formData: form({}) });
    expect(router.state.errors?.['root-layout']).toMatchObject({ status: 405 });
    expect(page.calls.length).toBe(0);
  });

  it('keeps a submission whose action still runs when the page revalidates, and sends it once', async () => {
    const gate = deferred();
    const { routes, actions, page, hydrationData } = app(() => gate.promise);
    const { router } = start(routes, '/c', { hydrationData });
    const submitting = router.navigate('/c', { formMethod: 'post', formData: form({}) });
    await flush();
    const revalidating = router.revalidate();
    gate.resolve({ ok: 1 });
    await Promise.all([submitting, revalidating]);
    await flush();
    expect(actions.length).toBe(1);
    expect(router.state.actionData).toEqual({ 'c-page': { ok: 1 } });
    expect(page.calls.length).toBe(1);
  });

  it('restarts the loaders of a submission when the page revalidates after its action answered', async () => {
    const gate = deferred();
    const { routes, actions, hydrationData } = app();
    const slow = routes[0]?.children?.find((r) => r.id === 'c-page') as RouteObject;
    let reads = 0;
    slow.loader = () => (++reads === 1 ? gate.promise : 'fresh');
    const { router } = start(routes, '/c', { hydrationData });
    const submitting = router.navigate('/c', { formMethod: 'post', formData: form({}) });
    await flush();
    expect(router.state.navigation.state).toBe('loading');
    await router.revalidate();
    gate.resolve('stale');
    await submitting;
    expect(actions.length).toBe(1);
    expect(router.state.actionData).toEqual({ 'c-page': 'saved' });
    expect(router.state.loaderData['c-page']).toBe('fresh');
  });

  it('hands the loaders of a navigation to the framework seam in one call', async () => {
    const calls: string[][] = [];
    const { routes, hydrationData } = app();
    const history = createMemoryHistory(['/c']);
    const router = createRouter({
      routes,
      history,
      hydrationData,
      loadMatches: async ({ request, matches }) => {
        calls.push(matches.map((m) => m.route.id));
        expect(request.method).toBe('GET');
        return matches.map((m) => ({ status: 'fulfilled', value: `batched ${m.route.id}` }));
      },
    }).initialize();
    await router.navigate('/c', { formMethod: 'post', formData: form({}) });
    expect(calls).toEqual([['root-layout', 'c-page']]);
    expect(router.state.loaderData).toEqual({ 'root-layout': 'batched root-layout', 'c-page': 'batched c-page' });
    await router.revalidate();
    expect(calls.length).toBe(2);
  });

  it('settles a navigation whose loading seam throws, with the error at each boundary', async () => {
    const { routes, hydrationData } = app();
    const router = createRouter({
      routes,
      history: createMemoryHistory(['/c']),
      hydrationData,
      loadMatches: async () => {
        throw new Error('seam down');
      },
    }).initialize();
    await router.navigate('/r');
    expect(router.state.navigation.state).toBe('idle');
    expect(router.state.location.pathname).toBe('/r');
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'seam down' });
    await router.revalidate();
    expect(router.state.revalidation).toBe('idle');
  });

  it("asks a fetcher route's shouldRevalidate on every step with the page's URLs, and reloads behind an interrupted revalidation", async () => {
    const seen: { next: string; fallback: boolean }[] = [];
    let reads = 0;
    const gate = deferred();
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => gate.promise,
        children: [
          { id: 'p-page', path: 'p' },
          { id: 'q-page', path: 'q' },
          {
            id: 'f-page',
            path: 'f',
            loader: () => ++reads,
            shouldRevalidate: ({ nextUrl, defaultShouldRevalidate }) => {
              seen.push({ next: nextUrl.pathname, fallback: defaultShouldRevalidate });
              return defaultShouldRevalidate;
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/p', { hydrationData: { loaderData: { 'root-layout': 'R' } } });
    await router.fetch('k', undefined, '/f');
    gate.resolve('R');
    await router.navigate('/q');
    await flush();
    expect(seen[0]).toEqual({ next: '/q', fallback: false });
    expect(reads).toBe(1);
    const revalidating = router.revalidate();
    await router.navigate('/p');
    await revalidating;
    await flush();
    expect(reads).toBe(2);
  });

  it("puts a fetcher's error at the boundary of the route that owns it, and forgets the fetcher", async () => {
    let fail = false;
    let reads = 0;
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [
          {
            id: 'w-layout',
            path: 'w',
            loader: () => 'W',
            ErrorBoundary: boundary,
            children: [{ id: 'p-page', path: 'p', loader: () => 'P', ErrorBoundary: boundary }],
          },
          {
            id: 'api',
            path: 'api',
            loader: () => {
              reads++;
              if (fail) throw new Error('api down');
              return 'ok';
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/w/p', {
      hydrationData: { loaderData: { 'w-layout': 'W' }, errors: { 'p-page': { message: 'old' } } },
    });
    await router.fetch('k', 'w-layout', '/api');
    expect(router.getFetcher('k').data).toBe('ok');
    fail = true;
    await router.fetch('k', 'w-layout', '/api');
    expect(router.state.errors).toEqual({ 'w-layout': new Error('api down') });
    expect(router.state.fetchers.has('k')).toBe(false);
    // A forgotten fetcher no longer reloads with the page.
    await router.revalidate();
    await flush();
    expect(reads).toBe(2);
  });

  it("runs a fetcher's target past a module that failed above it", async () => {
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [
          { id: 'here', path: 'here' },
          {
            id: 'pl',
            path: 'pl',
            lazy: () => Promise.reject(new Error('chunk-parent')),
            children: [{ id: 'leaf', path: 'leaf', loader: () => 'leaf' }],
          },
        ],
      },
    ];
    const { router } = start(routes, '/here', { hydrationData: { loaderData: {} } });
    await router.fetch('k', 'here', '/pl/leaf');
    expect(router.getFetcher('k')).toEqual({ state: 'idle', data: 'leaf' });
    expect(router.state.errors).toBeNull();
  });

  it('answers the module error of a layout that failed to load, without running its index route', async () => {
    const ran: string[] = [];
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        errorElement: 'root error',
        children: [
          { id: 'w', path: 'w', ErrorBoundary: boundary, children: [{ id: 'page', path: 'p' }] },
          {
            id: 'lay',
            path: 'lay',
            lazy: () => Promise.reject(new Error('chunk-lay')),
            children: [
              {
                id: 'idx',
                index: true,
                loader: () => (ran.push('idx:loader'), 'idx'),
                action: () => (ran.push('idx:action'), 'done'),
              },
            ],
          },
        ],
      },
    ];
    for (const formMethod of ['get', 'post']) {
      const { router } = start(routes, '/w/p', { hydrationData: { loaderData: {} } });
      await router.fetch('k', 'page', '/lay', formMethod === 'post' ? { formMethod, formData: form({}) } : {});
      expect(router.state.errors).toEqual({ w: new Error('chunk-lay') });
      expect(router.state.fetchers.has('k')).toBe(false);
    }
    const { router } = start(routes, '/w/p', { hydrationData: { loaderData: {} } });
    await router.navigate('/lay', { formMethod: 'post', formData: form({}) });
    expect(router.state.errors).toEqual({ 'root-layout': new Error('chunk-lay') });
    expect(router.state.actionData).toBeNull();
    expect(ran).toEqual([]);
  });

  it('reloads the loaded fetchers on a revalidation', async () => {
    const { routes, page, hydrationData } = app();
    const { router } = start(routes, '/c', { hydrationData });
    await router.fetch('reader', undefined, '/c');
    await router.revalidate();
    await flush();
    // The page's loader and the fetcher's each ran once more.
    expect(page.calls.length).toBe(3);
  });

  it("asks a fetcher route's shouldRevalidate, and leaves fetchers alone on a link to the current URL", async () => {
    let reads = 0;
    let allow = false;
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [
          { id: 'p-page', path: 'p', loader: () => 'P' },
          { id: 'f-page', path: 'f', loader: () => ++reads, shouldRevalidate: () => allow },
        ],
      },
    ];
    const { router } = start(routes, '/p', { hydrationData: { loaderData: { 'p-page': 'P' } } });
    await router.fetch('k', undefined, '/f');
    await router.revalidate();
    await router.navigate('/p');
    await flush();
    expect(reads).toBe(1);
    allow = true;
    await router.revalidate();
    await flush();
    expect(reads).toBe(2);
  });

  it('reloads the loaded fetchers once after a submission that redirects', async () => {
    const { routes, page, hydrationData } = app(() => redirect('/c'));
    const { router } = start(routes, '/c', { hydrationData });
    await router.fetch('reader', undefined, '/c');
    const before = page.calls.length;
    await router.navigate('/c', { formMethod: 'post', formData: form({}) });
    await flush();
    await flush();
    // The page's own loader once, and the fetcher once.
    expect(page.calls.length - before).toBe(2);
  });

  it('drops a stale fetcher load redirect and does not load it again', async () => {
    const gate = deferred();
    let loads = 0;
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [
          { id: 'a-page', path: 'a' },
          { id: 'b-page', path: 'b' },
          { id: 'login-page', path: 'login' },
          { id: 'guard-page', path: 'guard', loader: () => (++loads, gate.promise.then(() => redirect('/login'))) },
        ],
      },
    ];
    const { router } = start(routes, '/a', { hydrationData: { loaderData: {} } });
    const loading = router.fetch('k', undefined, '/guard');
    await flush();
    await router.navigate('/b');
    gate.resolve(undefined);
    await loading;
    await flush();
    expect(router.state.location.pathname).toBe('/b');
    expect(loads).toBe(1);
    expect(router.getFetcher('k').data).toBeUndefined();
  });

  it('reloads the routes above the boundary after an action that throws data with a 4xx status', async () => {
    const layout = recorded(() => 'L');
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: layout.loader,
        children: [
          {
            id: 'c-page',
            path: 'c',
            ErrorBoundary: boundary,
            action: () => {
              throw data('conflict', 409);
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/c', { hydrationData: { loaderData: { 'root-layout': 'L0' } } });
    await router.navigate('/c', { formMethod: 'post', formData: form({}) });
    expect(layout.calls.length).toBe(1);
    expect(router.state.errors?.['c-page']).toMatchObject({ status: 409, data: 'conflict' });
  });

  it('clears a page error once a fetcher revalidation reads the page without it', async () => {
    let fail = true;
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        errorElement: 'root error',
        children: [
          {
            id: 'c-page',
            path: 'c',
            loader: () => {
              if (fail) throw new Error('down');
              return 'up';
            },
            action: () => {
              fail = false;
              return 'fixed';
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/c', { hydrationData: { loaderData: {} } });
    await flush();
    expect(router.state.errors?.['root-layout']).toMatchObject({ message: 'down' });
    await router.fetch('f', undefined, '/c', { formMethod: 'post', formData: form({}) });
    expect(router.state.errors).toBeNull();
    expect(router.state.loaderData['c-page']).toBe('up');
  });

  it('drops a fetcher redirect that lands after a newer navigation started', async () => {
    const gate = deferred();
    const { routes, layout, hydrationData } = app(() => gate.promise.then(() => redirect('/c')));
    const { router } = start(routes, '/c', { hydrationData });
    const writing = router.fetch('f', undefined, '/c', { formMethod: 'post', formData: form({}) });
    await flush();
    await router.navigate('/r');
    gate.resolve(undefined);
    await writing;
    await flush();
    expect(router.state.location.pathname).toBe('/r');
    expect(router.getFetcher('f').state).toBe('idle');
    // The action changed the data: the page it left the user on reads it again.
    expect(router.state.loaderData['root-layout']).toBe('layout 1');
    expect(layout.calls.length).toBeGreaterThanOrEqual(1);
  });

  it('finishes the submission of a fetcher whose component unmounted, then forgets it', async () => {
    const gate = deferred();
    const { routes, hydrationData } = app(() => gate.promise);
    const { router } = start(routes, '/c', { hydrationData });
    router.retainFetcher('f');
    router.retainFetcher('f');
    const running = router.fetch('f', undefined, '/c', { formMethod: 'post', formData: form({}) });
    await flush();
    router.deleteFetcher('f');
    expect(router.getFetcher('f').state).toBe('submitting');
    router.deleteFetcher('f');
    gate.resolve('done');
    await running;
    expect(router.state.loaderData['c-page']).toBe(1);
    expect(router.state.fetchers.has('f')).toBe(false);
    router.fetch('idle', undefined, '/r');
    await flush();
    router.deleteFetcher('idle');
    expect(router.state.fetchers.has('idle')).toBe(false);
  });

  it('follows a fetcher action redirect and reloads every loader of its target', async () => {
    const { routes, layout, hydrationData } = app(() => redirect('/r'));
    const { router, history } = start(routes, '/c', { hydrationData });
    await router.fetch('f', undefined, '/c', { formMethod: 'post', formData: form({}) });
    await flush();
    expect(router.state.location.pathname).toBe('/r');
    expect(layout.calls.length).toBe(1);
    expect(paths(history)).toEqual(['/c', '/r']);
  });

  it('reloads a navigation that read its data before a fetcher action finished', async () => {
    const gate = deferred();
    const { routes, store } = app();
    routes[0]?.children?.push({ id: 'slow-page', path: 'slow', loader: async () => (await gate.promise, store.count) });
    const { router } = start(routes, '/readonly', { hydrationData: { loaderData: { 'root-layout': 'layout 0' } } });
    const going = router.navigate('/slow');
    await flush();
    // The page the action comes from has nothing to reload, but the navigation in flight read before it.
    await router.fetch('f', undefined, '/c', { formMethod: 'post', formData: form({}) });
    gate.resolve(undefined);
    await going;
    await flush();
    expect(router.state.location.pathname).toBe('/slow');
    expect(router.state.loaderData).toEqual({ 'root-layout': 'layout 1', 'slow-page': 1 });
  });

  it('never lets a reload that read behind an older action overwrite one that read behind a newer', async () => {
    const reads: ReturnType<typeof deferred>[] = [];
    let count = 0;
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [
          {
            id: 'c-page',
            path: 'c',
            loader: () => {
              const read = deferred();
              reads.push(read);
              const seen = count;
              return read.promise.then(() => seen);
            },
            action: () => ++count,
          },
        ],
      },
    ];
    const { router } = start(routes, '/c', { hydrationData: { loaderData: { 'c-page': 0 } } });
    const one = router.fetch('a', undefined, '/c', { formMethod: 'post', formData: form({}) });
    await flush();
    const two = router.fetch('b', undefined, '/c', { formMethod: 'post', formData: form({}) });
    await flush();
    expect(reads.length).toBe(2);
    reads[1]?.resolve(undefined);
    await two;
    expect(router.state.loaderData['c-page']).toBe(2);
    reads[0]?.resolve(undefined);
    await one;
    expect(router.state.loaderData['c-page']).toBe(2);
  });

  it('reloads the page a navigation moved to when a fetcher reload lands after it', async () => {
    const gate = deferred();
    let count = 0;
    const layoutReads: number[] = [];
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => (layoutReads.push(count), count),
        children: [
          {
            id: 'c-page',
            path: 'c',
            loader: async () => {
              await gate.promise;
              return count;
            },
            action: () => ++count,
          },
          { id: 'r-page', path: 'r' },
        ],
      },
    ];
    const { router } = start(routes, '/c', { hydrationData: { loaderData: { 'root-layout': 0, 'c-page': 0 } } });
    const writing = router.fetch('f', undefined, '/c', { formMethod: 'post', formData: form({}) });
    await flush();
    await router.navigate('/r');
    gate.resolve(undefined);
    await writing;
    await flush();
    expect(router.state.location.pathname).toBe('/r');
    expect(router.state.loaderData['root-layout']).toBe(1);
  });
});

describe("a route's shouldRevalidate after an action", () => {
  /** A layout that records what its shouldRevalidate reads, over a page whose action answers `status`. */
  function app(status: number) {
    const seen: Record<string, unknown>[] = [];
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => 'layout',
        shouldRevalidate: ({
          formMethod,
          formAction,
          formEncType,
          actionStatus,
          actionResult,
          defaultShouldRevalidate,
        }) => {
          seen.push({ formMethod, formAction, formEncType, actionStatus, actionResult });
          return defaultShouldRevalidate;
        },
        children: [{ id: 'c-page', path: 'c', loader: () => 'page', action: () => data({ saved: status }, status) }],
      },
    ];
    return { routes, seen };
  }

  for (const status of [201, 422])
    it(`reads the action's status, its address and its encoding after a ${status}, on a navigation and a fetcher`, async () => {
      const { routes, seen } = app(status);
      const { router } = start(routes, '/c', {
        hydrationData: { loaderData: { 'root-layout': 'layout', 'c-page': 'page' } },
      });
      await router.navigate('/c?tab=1', { formMethod: 'POST', formData: form({ a: '1' }) });
      await router.fetch('f', 'c-page', '/c?tab=2', {
        formMethod: 'POST',
        formData: form({ a: '2' }),
        formEncType: 'multipart/form-data',
      });
      await flush();
      expect(seen).toEqual([
        {
          formMethod: 'POST',
          formAction: '/c?tab=1',
          formEncType: 'application/x-www-form-urlencoded',
          actionStatus: status,
          actionResult: { saved: status },
        },
        {
          formMethod: 'POST',
          formAction: '/c?tab=2',
          formEncType: 'multipart/form-data',
          actionStatus: status,
          actionResult: { saved: status },
        },
      ]);
    });

  it("gives a loaded fetcher's shouldRevalidate the status and encoding of another fetcher's action", async () => {
    const seen: Record<string, unknown>[] = [];
    const routes: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        loader: () => 'layout',
        children: [
          { id: 'c-page', path: 'c', loader: () => 'page', action: () => data({ saved: true }, 201) },
          {
            id: 'f-page',
            path: 'f',
            loader: () => 'fetched',
            shouldRevalidate: ({ actionStatus, formEncType, defaultShouldRevalidate }) => {
              seen.push({ actionStatus, formEncType });
              return defaultShouldRevalidate;
            },
          },
        ],
      },
    ];
    const { router } = start(routes, '/c', {
      hydrationData: { loaderData: { 'root-layout': 'layout', 'c-page': 'page' } },
    });
    await router.fetch('reader', 'c-page', '/f');
    await router.fetch('writer', 'c-page', '/c', { formMethod: 'POST', formData: form({ a: '1' }) });
    await flush();
    expect(seen).toEqual([{ actionStatus: 201, formEncType: 'application/x-www-form-urlencoded' }]);
  });

  it('shows the method, address and fields of a submission while its loaders run, and nothing else', async () => {
    const gate = deferred();
    const routes: RouteObject[] = [{ id: 'c-page', path: '/c', loader: () => gate.promise, action: () => 'saved' }];
    const { router } = start(routes, '/c', { hydrationData: { loaderData: { 'c-page': 'page' } } });
    const body = form({ a: '1' });
    const done = router.navigate('/c?index', { formMethod: 'POST', formData: body });
    while (router.state.navigation.state !== 'loading') await flush();
    expect(Object.keys(router.state.navigation).sort()).toEqual([
      'formAction',
      'formData',
      'formMethod',
      'location',
      'state',
    ]);
    expect(router.state.navigation.formAction).toBe('/c?index');
    gate.resolve('page');
    await done;
  });
});
