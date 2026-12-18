import { describe, expect, it } from 'bun:test';
import type React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import {
  createStaticRouter,
  Form,
  Link,
  matchPattern,
  Outlet,
  renderMatches,
  StaticRouterProvider,
  useActionData,
  useFetcher,
  useHref,
  useInRouterContext,
  useLoaderData,
  useLocation,
  useRouteError,
  useRouteLoaderData,
} from '../../src/client/bindings';
import { submissionOf } from '../../src/client/bindings/form';
import { resolveFrom } from '../../src/client/bindings/resolve';
import { layoutWithoutLoaderMessage } from '../../src/client/bindings/route-data';
import { I18nContext, type I18nState } from '../../src/shared/i18n/context';
import { createStaticHandler, type StaticContext } from '../../src/shared/router/static-handler';
import type { RouteObject } from '../../src/shared/router/types';

/** The server render of `url` on the static provider, as markup. */
async function render(routes: RouteObject[], url: string, basename?: string): Promise<string> {
  const context = await createStaticHandler(routes, { basename }).query(new Request(`http://localhost${url}`));
  if (context instanceof Response) throw new Error(`${url} redirected`);
  return renderToStaticMarkup(<StaticRouterProvider router={createStaticRouter(routes, context)} />);
}

function Page(): React.ReactNode {
  const data = useLoaderData<{ title: string }>();
  const layout = useRouteLoaderData<{ site: string }>('root-layout');
  const fetcher = useFetcher();
  return (
    <>
      <h1>
        {layout.site}: {data.title} at {useLocation().pathname}
      </h1>
      <a href={useHref('..')}>up</a>
      <Form method='post'>
        <button type='submit'>save</button>
      </Form>
      <fetcher.Form method='post' action='/like'>
        <button type='submit'>like</button>
      </fetcher.Form>
      <Link to='edit' state={{ from: 'page' }}>
        edit
      </Link>
      <Link to='https://example.com/out'>out</Link>
      <Link to='http://localhost/posts/2'>same origin</Link>
    </>
  );
}

const routes = (): RouteObject[] => [
  {
    id: 'root-layout',
    path: '/',
    loader: () => ({ site: 'Acme' }),
    Component: () => (
      <main>
        <Outlet />
      </main>
    ),
    children: [
      {
        id: 'index-page',
        index: true,
        Component: () => (
          <Form method='post'>
            <button type='submit'>index</button>
          </Form>
        ),
      },
      {
        id: 'post-page',
        path: 'posts/:id',
        loader: ({ params }) => {
          if (params['id'] === 'gone') throw new Response('gone', { status: 410, statusText: 'Gone' });
          return { title: `Post ${params['id']}` };
        },
        Component: Page,
        ErrorBoundary: () => {
          const error = useRouteError() as { status: number };
          return <p>error {error.status}</p>;
        },
      },
      { id: 'plain-page', path: 'plain', element: <p>plain</p> },
    ],
  },
];

describe('the static provider of the React bindings', () => {
  it('renders the nested routes with their data, hrefs and form addresses', async () => {
    const html = await render(routes(), '/posts/1');
    expect(html).toContain('<h1>Acme: Post 1 at /posts/1</h1>');
    expect(html).toContain('<a href="/">up</a>');
    expect(html).toContain('<form action="/posts/1" method="post">');
    expect(html).toContain('<form action="/like" method="post">');
    expect(html).toContain('<a href="/posts/1/edit">edit</a>');
    expect(html).toContain('<a href="https://example.com/out">out</a>');
    // An absolute href stays as written, so the browser renders the same one.
    expect(html).toContain('<a href="http://localhost/posts/2">same origin</a>');
  });

  it("gives an index page the action data of a post to its layout's address", async () => {
    const Index = () => {
      const result = useActionData<{ name: string }>();
      return <p>{result?.ok ? result.name : 'none'}</p>;
    };
    const tree: RouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        Component: () => <Outlet />,
        children: [{ id: 'index-page', index: true, Component: Index }],
      },
    ];
    const context = (await createStaticHandler(tree).query(new Request('http://localhost/'))) as StaticContext;
    const answered = { ...context, actionData: { 'root-layout': { ok: true, status: 200, name: 'Ada' } } };
    expect(renderToStaticMarkup(<StaticRouterProvider router={createStaticRouter(tree, answered)} />)).toBe(
      '<p>Ada</p>',
    );
    expect(renderToStaticMarkup(<StaticRouterProvider router={createStaticRouter(tree, context)} />)).toBe(
      '<p>none</p>',
    );
  });

  it('writes hrefs and form addresses under the basename', async () => {
    const html = await render(routes(), '/app/posts/1', '/app');
    expect(html).toContain('<a href="/app">up</a>');
    expect(html).toContain('<form action="/app/posts/1" method="post">');
    expect(html).toContain('<a href="/app/posts/1/edit">edit</a>');
  });

  it("adds `?index` to an index route's form address", async () => {
    expect(await render(routes(), '/')).toContain('<form action="/?index" method="post">');
  });

  it("renders a route's element, and a loader error in the route's boundary", async () => {
    expect(await render(routes(), '/plain')).toBe('<main><p>plain</p></main>');
    expect(await render(routes(), '/posts/gone')).toBe('<main><p>error 410</p></main>');
  });

  it('renders an unmatched URL as the default error of the root', async () => {
    expect(await render(routes(), '/missing')).toBe(
      '<h2>Unexpected Application Error!</h2><h3 style="font-style:italic">404 Not Found</h3>',
    );
  });

  it('renders nothing below a route whose data the first load has not brought', async () => {
    const context = (await createStaticHandler(routes()).query(
      new Request('http://localhost/posts/1'),
    )) as StaticContext;
    const state = { ...createStaticRouter(routes(), context).state, initialized: false, loaderData: {} };
    expect(renderToStaticMarkup(<>{renderMatches(state)}</>)).toBe('');
  });

  it('refuses to navigate, fetch or revalidate on the server', async () => {
    const context = (await createStaticHandler(routes()).query(
      new Request('http://localhost/posts/1'),
    )) as StaticContext;
    const router = createStaticRouter(routes(), context);
    expect(() => router.navigate('/')).toThrow('router.navigate() cannot run on the server');
    expect(() => router.revalidate()).toThrow('router.revalidate() cannot run on the server');
    expect(router.getFetcher('any')).toEqual({ state: 'idle' });
  });
});

describe('the hooks of the React bindings outside a router', () => {
  it('tells it is outside, and throws for a hook that needs the router', () => {
    const Probe = () => <p>{String(useInRouterContext())}</p>;
    expect(renderToStaticMarkup(<Probe />)).toBe('<p>false</p>');
    const Location = () => <p>{useLocation().pathname}</p>;
    expect(() => renderToStaticMarkup(<Location />)).toThrow('inside a <RouterProvider>');
  });

  it('renders a Link as a plain anchor with the same anchor props', () => {
    const html = renderToStaticMarkup(
      <Link to={{ pathname: '/docs', search: '?a=1' }} replace prefetch='intent' className='nav'>
        docs
      </Link>,
    );
    expect(html).toBe('<a class="nav" href="/docs?a=1">docs</a>');
  });

  it('keeps a plain link in the current locale, and one that names a locale as written', () => {
    const i18n = {
      settings: {
        locales: ['en', 'fr'],
        defaultLocale: 'en',
        siteUrl: 'https://example.com',
        exclude: [],
        paths: { fr: { '/privacy': '/confidentialite' } },
        domains: {},
      },
      locale: 'fr',
      path: '/',
      served: 'prefix',
      messages: {},
    } as unknown as I18nState;
    const html = renderToStaticMarkup(
      <I18nContext.Provider value={i18n}>
        <Link to='/privacy#top'>privacy</Link>
        <Link to='/fr/pricing'>pricing</Link>
      </I18nContext.Provider>,
    );
    expect(html).toBe('<a href="/fr/confidentialite#top">privacy</a><a href="/fr/pricing">pricing</a>');
  });
});

describe('submissions of the React bindings', () => {
  it('refuses a JSON or plain text encoding, and reads a record as form data', () => {
    expect(() => submissionOf({ a: '1' }, { encType: 'application/json' as never }, undefined)).toThrow(
      'Unsupported encType application/json',
    );
    expect(() => submissionOf({ a: '1' }, { encType: 'text/plain' as never }, undefined)).toThrow(
      'Unsupported encType text/plain',
    );
    const { method, formData, encType } = submissionOf({ a: '1' }, { method: 'post' }, undefined);
    expect([method, formData.get('a'), encType]).toEqual(['post', '1', 'application/x-www-form-urlencoded']);
    // A multipart encoding is kept; one the router does not know is URL-encoded, as React Router reads it.
    expect(submissionOf({}, { encType: 'multipart/form-data' }, undefined).encType).toBe('multipart/form-data');
    expect(submissionOf({}, { encType: 'bogus' as never }, undefined).encType).toBe(
      'application/x-www-form-urlencoded',
    );
  });

  it("falls back to the form's encoding when its submitter names one the browser does not know", () => {
    const attributes = (values: Record<string, string>) => ({ getAttribute: (name: string) => values[name] ?? null });
    const form = { tagName: 'FORM', ...attributes({ method: 'post', enctype: 'multipart/form-data' }) };
    const submitter = (formenctype: string) => ({ tagName: 'BUTTON', form, ...attributes({ formenctype }) });
    // The DOM's own FormData reads no stand-in form: an empty one stands in for its fields.
    const RealFormData = globalThis.FormData;
    globalThis.FormData = class extends RealFormData {
      constructor() {
        super();
      }
    } as typeof FormData;
    try {
      expect(submissionOf(submitter('bogus') as never, {}, undefined).encType).toBe('multipart/form-data');
      expect(submissionOf(submitter('') as never, {}, undefined).encType).toBe('multipart/form-data');
      expect(() => submissionOf(submitter('text/plain') as never, {}, undefined)).toThrow(
        'Unsupported encType text/plain',
      );
    } finally {
      globalThis.FormData = RealFormData;
    }
  });
});

describe('path resolution and matching of the React bindings', () => {
  const matches = (paths: [string, string][]) =>
    paths.map(([path, pathname]) => ({
      route: { id: path, path },
      params: {},
      pathname,
      pathnameBase: pathname,
    }));

  it('climbs one route per leading `..` of a route-relative path, one segment of a path-relative one', () => {
    const route = matches([
      ['/', '/'],
      ['users/:id', '/users/7'],
      ['edit', '/users/7/edit'],
    ]);
    expect(resolveFrom('..', route, '/users/7/edit').pathname).toBe('/users/7');
    expect(resolveFrom('../../teams?x=1', route, '/users/7/edit')).toEqual({
      pathname: '/teams',
      search: '?x=1',
      hash: '',
    });
    expect(resolveFrom({ pathname: '../..' }, route, '/users/7/edit').pathname).toBe('/');
    expect(resolveFrom('..', route, '/users/7/edit', 'path').pathname).toBe('/users/7');
    expect(resolveFrom('notes', route, '/users/7/edit').pathname).toBe('/users/7/edit/notes');
    // `../` keeps its trailing slash, as React Router writes it.
    expect(resolveFrom('../', route, '/users/7/edit').pathname).toBe('/users/7/');
  });

  it("matches a pattern as React Router's matchPath does", () => {
    expect(matchPattern({ path: '/posts/:id' }, '/posts/7')).toEqual({
      params: { id: '7' },
      pathname: '/posts/7',
      pathnameBase: '/posts/7',
      pattern: { path: '/posts/:id' },
    });
    expect(matchPattern({ path: '/files/*' }, '/files/a/b')?.pathnameBase).toBe('/files');
    expect(matchPattern({ path: '/posts', end: false }, '/posts/7/comments')).toEqual({
      params: {},
      pathname: '/posts',
      pathnameBase: '/posts',
      pattern: { path: '/posts', end: false },
    });
    expect(matchPattern({ path: '/posts/:id' }, '/users/7')).toBeNull();
  });
});

/** Runs `run` with the variables that decide development set as given, then restores them. */
async function withEnv(values: Record<string, string | undefined>, run: () => Promise<void>): Promise<void> {
  const previous = Object.fromEntries(Object.keys(values).map((name) => [name, process.env[name]]));
  const assign = (entries: Record<string, string | undefined>) => {
    for (const [name, value] of Object.entries(entries)) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  };
  assign(values);
  try {
    await run();
  } finally {
    assign(previous);
  }
}

describe('a layout that reads loader data', () => {
  function SessionLayout(): React.ReactNode {
    const { user } = useLoaderData<{ user: string }>() ?? { user: 'nobody' };
    return (
      <main>
        {user}
        <Outlet />
      </main>
    );
  }
  const layoutRoutes = (loader?: () => unknown): RouteObject[] => [
    {
      id: 'root-layout',
      path: '/',
      loader,
      Component: SessionLayout,
      children: [{ id: 'index-page', index: true, loader: () => ({ user: 'page data' }), element: <p>index</p> }],
    },
  ];

  it('throws in development a message that names layout.loader.ts when the layout has no loader', async () => {
    await withEnv({ NODE_ENV: 'development', K_SERVICE: undefined, PUTNAMI_DEV_ERRORS: undefined }, async () => {
      await expect(render(layoutRoutes(), '/')).rejects.toThrow(layoutWithoutLoaderMessage('root-layout'));
    });
    expect(layoutWithoutLoaderMessage('root-layout')).toContain('layout.loader.ts');
  });

  it('reads the data of its layout.loader.ts', async () => {
    expect(
      await render(
        layoutRoutes(() => ({ user: 'ada' })),
        '/',
      ),
    ).toContain('<main>ada<p>index</p></main>');
  });

  it('reads nothing, and throws nothing, outside development', async () => {
    await withEnv({ NODE_ENV: 'production', K_SERVICE: undefined, PUTNAMI_DEV_ERRORS: undefined }, async () => {
      expect(await render(layoutRoutes(), '/')).toContain('<main>nobody<p>index</p></main>');
    });
  });
});
