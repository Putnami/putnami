import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import {
  createStaticHandler as reactRouterHandler,
  data as reactRouterData,
  redirect as reactRouterRedirect,
  type RouteObject as ReactRouterRoute,
} from 'react-router';
import { NotFoundException } from '@putnami/runtime';
import { answerLoaderExceptions } from '../../../src/ssr/loader-exceptions';
import { deserializeErrors } from '../../../src/shared/router/hydration';
import { data, redirect } from '../../../src/shared/router/responses';
import { createRouter } from '../../../src/shared/router/router';
import { createMemoryHistory } from '../../../src/shared/router/history';
import {
  createStaticHandler,
  hydrationPayload,
  staticHref,
  type StaticContext,
} from '../../../src/shared/router/static-handler';
import type { RouteObject } from '../../../src/shared/router/types';

type Helpers = { redirect: typeof redirect; data: typeof data };

/** One tree for both routers, built with each router's own `redirect` and `data`. */
function tree({ redirect: redirectTo, data: withStatus }: Helpers): RouteObject[] {
  const boom = () => {
    throw new Error('boom');
  };
  return [
    {
      id: 'root-layout',
      path: '/',
      loader: () => 'root',
      errorElement: 'root error',
      children: [
        { id: 'index-page', index: true, loader: () => 'index' },
        { id: 'users-new-page', path: 'users/new', loader: () => 'new' },
        { id: 'users-id-page', path: 'users/:id', loader: ({ params }) => params['id'] },
        { id: 'lang-about-page', path: ':lang?/about', loader: ({ params }) => params['lang'] ?? 'none' },
        { id: 'docs-page', path: 'docs/*', loader: ({ params }) => params['*'] },
        { id: 'status-page', path: 'status', loader: () => withStatus('created', 201) },
        { id: 'top-error-page', path: 'top-error', loader: boom },
        {
          id: 'w-layout',
          path: 'w/:workspace',
          loader: ({ params }) => `w ${params['workspace']}`,
          ErrorBoundary: 'w error',
          children: [
            { id: 'w-index-page', index: true, loader: () => 'w index' },
            { id: 'settings-page', path: 'settings', loader: boom },
            { id: 'old-page', path: 'old', loader: () => redirectTo('/w/x/settings') },
            {
              id: 'thrown-page',
              path: 'thrown',
              loader: () => {
                throw redirectTo('/elsewhere', 301);
              },
            },
            {
              id: 'gone-page',
              path: 'gone',
              loader: () => {
                throw withStatus({ missing: true }, 404);
              },
            },
            {
              id: 'teapot-page',
              path: 'teapot',
              loader: () => {
                throw new Response('short', { status: 418 });
              },
            },
            {
              id: 'form-page',
              path: 'form',
              loader: ({ request }) => `form ${request.method}`,
              action: async ({ request }) => {
                const body = await request.formData();
                const kind = body.get('kind');
                if (kind === 'redirect') return redirectTo('/w/x');
                if (kind === 'invalid') return withStatus({ invalid: true }, 422);
                if (kind === 'throw') throw new Error('action failed');
                if (kind === 'thrown-data') throw withStatus('conflict', 409);
                return `saved ${body.get('name')}`;
              },
            },
            { id: 'readonly-page', path: 'readonly', loader: () => 'readonly' },
          ],
        },
      ],
    },
  ];
}

/** What a render reads from a context, comparable across routers. */
function shapeOf(result: StaticContext | Response | { statusCode: number }) {
  if (result instanceof Response) return { redirect: result.status, location: result.headers.get('Location') };
  const context = result as StaticContext;
  // An error the router makes itself (404, 405) carries no React Router text: its status tells it.
  const error = (e: unknown) =>
    e instanceof Error
      ? { message: e.message }
      : (e as { internal?: boolean }).internal
        ? { status: (e as { status: number }).status }
        : { status: (e as { status: number }).status, data: (e as { data: unknown }).data };
  return {
    status: context.statusCode,
    matches: context.matches.map((m) => ({ id: m.route.id, params: { ...m.params }, pathname: m.pathname })),
    loaderData: context.loaderData,
    actionData: context.actionData,
    errors: context.errors && Object.fromEntries(Object.entries(context.errors).map(([id, e]) => [id, error(e)])),
  };
}

const post = (url: string, fields: Record<string, string>) => {
  const body = new FormData();
  for (const [key, value] of Object.entries(fields)) body.set(key, value);
  return new Request(url, { method: 'POST', body });
};

const urls = [
  '/',
  '/users/new',
  '/users/42',
  '/fr/about',
  '/about',
  '/docs/a/b',
  '/status',
  '/top-error',
  '/w/acme',
  '/w/acme/settings',
  '/w/acme/old',
  '/w/acme/thrown',
  '/w/acme/gone',
  '/w/acme/teapot',
  '/nothing/here/at/all',
];

const posts: [string, Record<string, string>][] = [
  ['/w/a/form', { name: 'x' }],
  ['/w/a/form', { kind: 'redirect' }],
  ['/w/a/form', { kind: 'invalid' }],
  ['/w/a/form', { kind: 'throw' }],
  ['/w/a/form', { kind: 'thrown-data' }],
  ['/w/a/readonly', {}],
];

describe('static handler', () => {
  const ours = createStaticHandler(tree({ redirect, data }));
  const theirs = reactRouterHandler(
    tree({ redirect: reactRouterRedirect, data: reactRouterData as unknown as typeof data }) as ReactRouterRoute[],
  );

  it('answers every GET as React Router does: status, matches, data, errors and redirects', async () => {
    for (const url of urls) {
      const request = () => new Request(`https://app.test${url}`);
      expect({ url, ...shapeOf(await ours.query(request())) }).toEqual({
        url,
        ...shapeOf((await theirs.query(request())) as StaticContext),
      });
    }
  });

  it('answers every submission as React Router does: action data, its status, its error and its redirect', async () => {
    for (const [url, fields] of posts) {
      const request = () => post(`https://app.test${url}`, fields);
      expect({ url, fields, ...shapeOf(await ours.query(request())) }).toEqual({
        url,
        fields,
        ...shapeOf((await theirs.query(request())) as StaticContext),
      });
    }
  });

  it('places a failed module among the loader outcomes in match order, and cuts a submission to it at its boundary', async () => {
    const build = (): RouteObject[] => [
      {
        id: 'root',
        path: '/',
        loader: ({ request }) => `root ${request.method}`,
        errorElement: 'root error',
        children: [
          {
            id: 'mid',
            path: 'm',
            loader: () => {
              throw new Response('gone', { status: 404 });
            },
            children: [{ id: 'lazy', path: 'lazy', lazy: () => Promise.reject(new Error('chunk')) }],
          },
          {
            id: 'two',
            path: 'two',
            lazy: () => Promise.reject(new Error('chunk1')),
            children: [
              {
                id: 'inner',
                path: 'inner',
                ErrorBoundary: 'inner error',
                children: [{ id: 'deep', path: 'deep', lazy: () => Promise.reject(new Error('chunk2')) }],
              },
            ],
          },
          {
            id: 'b',
            path: 'b',
            loader: ({ request }) => `b ${request.method}`,
            ErrorBoundary: 'b error',
            children: [{ id: 'post', path: 'post', lazy: () => Promise.reject(new Error('chunk3')) }],
          },
        ],
      },
    ];
    const ours = createStaticHandler(build());
    const theirs = reactRouterHandler(build() as ReactRouterRoute[]);
    for (const request of [
      () => new Request('https://app.test/m/lazy'),
      () => new Request('https://app.test/two/inner/deep'),
      () => post('https://app.test/b/post', {}),
    ])
      expect(shapeOf(await ours.query(request()))).toEqual(shapeOf((await theirs.query(request())) as StaticContext));
    const submitted = (await ours.query(post('https://app.test/b/post', {}))) as StaticContext;
    // Only the loaders above the boundary run, as a GET of the same URL.
    expect(submitted.loaderData).toEqual({ root: 'root GET' });
  });

  it('answers a submission to a layout whose module failed with its module error, as React Router does', async () => {
    const ran: string[] = [];
    const build = (): RouteObject[] => [
      {
        id: 'root',
        path: '/',
        errorElement: 'root error',
        children: [
          {
            id: 'lay',
            path: 'lay',
            lazy: () => Promise.reject(new Error('chunk-lay')),
            children: [{ id: 'idx', index: true, action: () => (ran.push('idx:action'), 'done') }],
          },
        ],
      },
    ];
    const request = () => post('https://app.test/lay', {});
    const context = await createStaticHandler(build()).query(request());
    expect(ran).toEqual([]);
    expect(shapeOf(context)).toEqual(
      shapeOf((await reactRouterHandler(build() as ReactRouterRoute[]).query(request())) as StaticContext),
    );
  });

  specTest(
    'answers an HttpException a loader throws with its own status once the renderer projects it',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'ssr-response',
      check: 'an-http-exception-a-loader-throws-answers-its-own-status',
    },
    async () => {
      const build = (): RouteObject[] => [
        {
          id: 'root',
          path: '/',
          errorElement: 'root error',
          children: [
            {
              id: 'task',
              path: 'task',
              loader: () => {
                throw new NotFoundException({ message: 'no task' });
              },
            },
          ],
        },
      ];
      const request = () => new Request('https://app.test/task');
      const ourContext = (await createStaticHandler(build()).query(request())) as StaticContext;
      const theirContext = (await reactRouterHandler(build() as ReactRouterRoute[]).query(request())) as StaticContext;
      // Both routers answer 500 for a thrown exception; the renderer projects it to its own status.
      expect(ourContext.statusCode).toBe(theirContext.statusCode);
      await answerLoaderExceptions(ourContext as never, { exposeErrors: false });
      await answerLoaderExceptions(theirContext as never, { exposeErrors: false });
      expect(ourContext.statusCode).toBe(404);
      expect(theirContext.statusCode).toBe(404);
      expect(JSON.parse(JSON.stringify(ourContext.errors))).toEqual(JSON.parse(JSON.stringify(theirContext.errors)));
      expect(ourContext.errors?.['root']).toMatchObject({ status: 404 });
    },
  );

  it('runs the loaders after an action as a GET of the same URL', async () => {
    const context = (await ours.query(post('https://app.test/w/a/form', { name: 'y' }))) as StaticContext;
    expect(context.loaderData['form-page']).toBe('form GET');
  });

  specTest(
    'keeps every header of a redirect, and the headers of loaders and actions',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'loader-throw-agreement',
      check: 'a-loader-redirect-keeps-its-headers',
    },
    async () => {
      const handler = createStaticHandler([
        {
          id: 'root',
          path: '/',
          children: [
            { id: 'out', path: 'out', loader: () => redirect('/in', { headers: { 'Set-Cookie': 'session=1' } }) },
            {
              id: 'thrown',
              path: 'thrown',
              loader: () => {
                throw redirect('/in', { status: 303, headers: { 'Set-Cookie': 'session=2' } });
              },
            },
            { id: 'head', path: 'head', loader: () => data('x', { headers: { 'Cache-Control': 'no-store' } }) },
            { id: 'act', path: 'act', action: () => data('a', { status: 201, headers: { 'X-Done': '1' } }) },
          ],
        },
      ]);
      const response = (await handler.query(new Request('https://app.test/out'))) as Response;
      expect(response.status).toBe(302);
      expect(response.headers.get('Set-Cookie')).toBe('session=1');
      const thrown = (await handler.query(new Request('https://app.test/thrown'))) as Response;
      expect(thrown.status).toBe(303);
      expect(thrown.headers.get('Location')).toBe('/in');
      expect(thrown.headers.get('Set-Cookie')).toBe('session=2');
      const head = (await handler.query(new Request('https://app.test/head'))) as StaticContext;
      expect(head.loaderHeaders['head']?.get('Cache-Control')).toBe('no-store');
      const act = (await handler.query(post('https://app.test/act', {}))) as StaticContext;
      expect(act.statusCode).toBe(201);
      expect(act.actionHeaders['act']?.get('X-Done')).toBe('1');
    },
  );

  it('normalizes a redirect path as React Router does, under the basename and from the route', async () => {
    const build = (helpers: Helpers): RouteObject[] => [
      {
        id: 'root',
        path: '/',
        children: [
          {
            id: 'a',
            path: 'a',
            children: [
              { id: 'b', path: 'b', loader: () => helpers.redirect('../c') },
              { id: 'login', path: 'login', loader: () => helpers.redirect('/login?x=1') },
              { id: 'away', path: 'away', loader: () => helpers.redirect('https://elsewhere.test/') },
              { id: 'act', path: 'act', action: () => helpers.redirect('done') },
            ],
          },
        ],
      },
    ];
    const ourHandler = createStaticHandler(build({ redirect, data }), { basename: '/fr' });
    const theirHandler = reactRouterHandler(
      build({ redirect: reactRouterRedirect, data: reactRouterData as unknown as typeof data }) as ReactRouterRoute[],
      { basename: '/fr' },
    );
    for (const request of [
      () => new Request('https://app.test/fr/a/b'),
      () => new Request('https://app.test/fr/a/login'),
      () => new Request('https://app.test/fr/a/away'),
      () => post('https://app.test/fr/a/act', {}),
    ])
      expect(shapeOf(await ourHandler.query(request()))).toEqual(
        shapeOf((await theirHandler.query(request())) as StaticContext),
      );
  });

  it('answers 405 at the root for a method React Router does not submit with', async () => {
    for (const method of ['OPTIONS', 'TRACE']) {
      const request = () => new Request('https://app.test/w/a/form', { method });
      expect(shapeOf(await ours.query(request()))).toEqual(shapeOf((await theirs.query(request())) as StaticContext));
    }
  });

  it('sends a malformed absolute location as written, and keeps `?index` on a redirect to an index route', async () => {
    const build = (helpers: Helpers): RouteObject[] => [
      {
        id: 'root',
        path: '/',
        children: [
          { id: 'bad', path: 'bad', loader: () => helpers.redirect('http://[x') },
          {
            id: 'w',
            path: 'w',
            children: [{ id: 'w-index', index: true, action: () => helpers.redirect('.') }],
          },
          { id: 'x', path: 'x', action: () => helpers.redirect('.?index') },
        ],
      },
    ];
    const ourHandler = createStaticHandler(build({ redirect, data }));
    const theirHandler = reactRouterHandler(
      build({ redirect: reactRouterRedirect, data: reactRouterData as unknown as typeof data }) as ReactRouterRoute[],
    );
    for (const request of [
      () => new Request('https://app.test/bad'),
      () => post('https://app.test/w?index', {}),
      () => post('https://app.test/x', {}),
    ])
      expect(shapeOf(await ourHandler.query(request()))).toEqual(
        shapeOf((await theirHandler.query(request())) as StaticContext),
      );
  });

  it('turns a redirect to a URL that is not http or https into an error', async () => {
    const handler = createStaticHandler([
      { id: 'root', path: '/', errorElement: 'e', loader: () => redirect('javascript:alert(1)') },
    ]);
    const context = (await handler.query(new Request('https://app.test/'))) as StaticContext;
    expect(context.statusCode).toBe(500);
    expect(context.errors?.['root']).toMatchObject({ message: 'Invalid redirect location' });
  });

  it('passes the request context to loaders and actions, and stops with its request', async () => {
    const seen: unknown[] = [];
    const controller = new AbortController();
    const handler = createStaticHandler([
      {
        id: 'root',
        path: '/',
        loader: ({ context }) => {
          seen.push(context);
          controller.abort(new Error('client left'));
          return 'late';
        },
      },
    ]);
    const request = new Request('https://app.test/', { signal: controller.signal });
    await expect(handler.query(request, { requestContext: { user: 1 } })).rejects.toThrow('client left');
    expect(seen).toEqual([{ user: 1 }]);
  });

  it('matches below its basename and answers 404 outside it', async () => {
    const handler = createStaticHandler(tree({ redirect, data }), { basename: '/app' });
    const inside = (await handler.query(new Request('https://app.test/app/users/1'))) as StaticContext;
    expect(inside.loaderData['users-id-page']).toBe('1');
    expect(staticHref(inside, '/users/2?x#y')).toBe('/app/users/2?x#y');
    expect(staticHref(inside, { pathname: '/' })).toBe('/app');
    const outside = (await handler.query(new Request('https://app.test/users/1'))) as StaticContext;
    expect(outside.statusCode).toBe(404);
  });

  it('renders a lazy module that fails to load at its boundary and loads every other route, as React Router does', async () => {
    const build = (): RouteObject[] => [
      {
        id: 'root',
        path: '/',
        loader: () => 'root',
        errorElement: 'root error',
        children: [
          {
            id: 'm',
            path: 'm',
            loader: () => 'mid',
            children: [{ id: 'lazy', path: 'lazy', lazy: () => Promise.reject(new Error('chunk')) }],
          },
        ],
      },
    ];
    const context = (await createStaticHandler(build()).query(new Request('https://app.test/m/lazy'))) as StaticContext;
    const theirs = (await reactRouterHandler(build() as ReactRouterRoute[]).query(
      new Request('https://app.test/m/lazy'),
    )) as StaticContext;
    expect(shapeOf(context)).toEqual(shapeOf(theirs));
    expect(context.loaderData).toEqual({ root: 'root', m: 'mid' });
    expect(context.statusCode).toBe(500);
  });

  it('builds a hydration payload the browser router starts from without running a loader', async () => {
    const context = (await ours.query(new Request('https://app.test/w/acme/settings'))) as StaticContext;
    const payload = JSON.parse(JSON.stringify(hydrationPayload(context)));
    expect(payload.errors).toEqual({ 'w-layout': { message: 'boom' } });
    expect(deserializeErrors(payload.errors)?.['w-layout']).toBeInstanceOf(Error);
    let loads = 0;
    const counted = tree({ redirect, data });
    const visit = (routes: RouteObject[]) => {
      for (const route of routes) {
        const loader = route.loader;
        if (loader)
          route.loader = (args) => {
            loads++;
            return loader(args);
          };
        visit(route.children ?? []);
      }
    };
    visit(counted);
    const router = createRouter({
      routes: counted,
      history: createMemoryHistory(['/w/acme/settings']),
      hydrationData: payload,
    }).initialize();
    expect(router.state.initialized).toBe(true);
    expect(loads).toBe(0);
    expect(router.state.matches.map((m) => m.route.id)).toEqual(context.matches.map((m) => m.route.id));
  });
});
