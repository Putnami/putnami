import { Window } from 'happy-dom';
import type React from 'react';
import { StrictMode, useEffect } from 'react';
import { renderToString } from 'react-dom/server';

// Stands in for a browser tab for the React bindings of the Putnami router:
// renders a page on the server with the static provider, hydrates it in a DOM
// with the browser provider, then clicks links, submits forms, steps through
// the history and reads the head, the scroll and the navigation events. It
// prints what happened as one JSON line.
//
// Usage: bun browser.tsx
//
// It runs in its own process: the DOM globals it installs would leak into the
// other suites.

export interface BindingsReport {
  hydration: {
    /** The server markup equals the markup after hydration. */
    sameMarkup: boolean;
    /** What React wrote on the console while it hydrated, a mismatch warning included. */
    warnings: string[];
    /** The loaders the browser ran for hydration. */
    clientLoads: string[];
    text: string;
  };
  hooks: Record<string, unknown>;
  link: Record<string, unknown>;
  form: Record<string, unknown>;
  scroll: Record<string, unknown>;
  head: Record<string, unknown>;
  events: unknown[];
  /** The navigation events of a router under the basename `/fr`. */
  basenameEvents?: unknown[];
  /** Every error React reported, recoverable hydration errors included. */
  errors: string[];
}

const { createStaticHandler, hydrationPayload } = await import('../../../src/shared/router/static-handler');
const { createMemoryHistory, createRouter } = await import('../../../src/shared/router');
const bindings = await import('../../../src/client/bindings');
const { Title } = await import('../../../src/client/document');
const { actionHandler } = await import('../../../src/client/form/action.handler');
const {
  createStaticRouter,
  dispatchNavigations,
  Form,
  Link,
  Outlet,
  RouterProvider,
  ScrollRestoration,
  StaticRouterProvider,
  useActionData,
  useFetcher,
  useLoaderData,
  useLocation,
  useMatch,
  useNavigate,
  useNavigation,
  useParams,
  useRevalidator,
  useRouteError,
  useRouteLoaderData,
  useSearchParams,
} = bindings;

const errors: string[] = [];
const record = (error: unknown) => errors.push(error instanceof Error ? error.message : String(error));

const loads: string[] = [];
/** What the action fetch sent: its CSRF header and its fields. */
const posts: { csrf: string | null; fields: Record<string, string> }[] = [];
const lazyLoads: string[] = [];
/** Every hook value a render read, by name: the last render wins. */
const seen: Record<string, unknown> = {};

function Layout(): React.ReactNode {
  const root = useRouteLoaderData<{ site: string }>('root-layout');
  seen['navigation'] = [...((seen['navigation'] as string[]) ?? []), useNavigation().state].slice(-6);
  return (
    <>
      <Title>{root.site}</Title>
      <ScrollRestoration />
      <nav>
        <Link to='/posts/1' id='to-1'>
          one
        </Link>
        <Link to='/posts/2' id='to-2' prefetch='intent'>
          two
        </Link>
        <Link to='/posts/1?tab=a#comments' id='to-query'>
          query
        </Link>
        <Link
          to='#'
          id='placeholder'
          onClick={() => (seen['placeholderClicks'] = ((seen['placeholderClicks'] as number) ?? 0) + 1)}
        >
          placeholder
        </Link>
        <Link to='/lazy' id='to-lazy' prefetch='intent'>
          lazy
        </Link>
        <Link to='/posts/3' id='keep-scroll' preventScrollReset>
          keep
        </Link>
        <Link to='http://localhost/posts/3?abs=1' id='to-absolute'>
          absolute
        </Link>
      </nav>
      <main>
        <Outlet />
      </main>
    </>
  );
}

function Post(): React.ReactNode {
  const { id } = useParams<'id'>();
  const data = useLoaderData<{ title: string }>();
  const match = useMatch('/posts/:id');
  const action = useActionData<{ name: string }>();
  const fetcher = useFetcher<{ name: string }>({ key: 'like' });
  const location = useLocation();
  const { revalidate } = useRevalidator();
  const navigate = useNavigate();
  Object.assign(seen, {
    params: id,
    title: data.title,
    match: match?.params.id,
    action: action?.ok ? action.name : null,
    fetcher: { state: fetcher.state, data: fetcher.data?.name ?? null },
    location: `${location.pathname}${location.search}${location.hash}`,
  });
  seen['revalidate'] = revalidate;
  seen['navigate'] = navigate;
  seen['fetcherSubmit'] = fetcher.submit;
  return (
    <article>
      <h1>{data.title}</h1>
      <Title>{data.title}</Title>
      <Form method='post' id='post-form'>
        <input name='name' defaultValue='Ada' />
        <button type='submit' name='intent' value='save' id='post-submit'>
          save
        </button>
      </Form>
      <fetcher.Form method='post' id='fetcher-form' defaultShouldRevalidate={false}>
        <input name='name' defaultValue='Grace' />
        <button type='submit' id='fetcher-submit'>
          like
        </button>
      </fetcher.Form>
      {/* The types refuse a text body; an untyped caller still meets the runtime refusal. */}
      <Form method='post' encType={'text/plain' as never} id='plain-form'>
        <button type='submit' id='plain-submit'>
          plain
        </button>
      </Form>
      {/* The submitter's formEncType wins over its form's encType, as React Router reads it. */}
      <Form method='post' encType='multipart/form-data' id='submitter-form'>
        <button type='submit' formEncType='text/plain' id='submitter-plain'>
          plain button
        </button>
      </Form>
      {/* A submitter's encoding the browser does not know falls back to its form's, as React Router reads them. */}
      <Form method='post' encType='multipart/form-data' id='bogus-form'>
        <input name='name' defaultValue='Bogus' />
        <button type='submit' formEncType='bogus' id='submitter-bogus'>
          bogus button
        </button>
      </Form>
      <Form method='get' action='/search' id='search-form'>
        <input name='q' defaultValue='router' />
        <button type='submit' id='search-submit'>
          search
        </button>
      </Form>
      <p id='target' style={{ marginTop: 2000 }}>
        comments
      </p>
    </article>
  );
}

/** The index page: a fetcher form that loads with `get`, and a fetcher that loads `.`. */
function Home(): React.ReactNode {
  const viaForm = useFetcher<string>({ key: 'index-form' });
  const viaLoad = useFetcher<string>({ key: 'index-load' });
  seen['index'] = { form: viaForm.data ?? null, load: viaLoad.data ?? null };
  seen['indexLoad'] = viaLoad.load;
  return (
    <>
      <h1>home</h1>
      <viaForm.Form method='get' id='index-form'>
        <input name='q' defaultValue='x' />
        <button type='submit' id='index-submit'>
          go
        </button>
      </viaForm.Form>
    </>
  );
}

/** Effects that depend on the router's callbacks, as an application writes them: each must run once. */
const effectRuns = { navigate: 0, load: 0, setter: 0 };
function Effects(): React.ReactNode {
  const navigate = useNavigate();
  const fetcher = useFetcher<{ title: string }>({ key: 'effects' });
  const [, setParams] = useSearchParams();
  useEffect(() => {
    effectRuns.navigate++;
  }, [navigate]);
  useEffect(() => {
    effectRuns.load++;
    void fetcher.load('/posts/9');
  }, [fetcher.load]);
  useEffect(() => {
    effectRuns.setter++;
  }, [setParams]);
  // The `03-web` sample's pattern: navigate once the data is there.
  useEffect(() => {
    if (fetcher.data) void navigate('/posts/5');
  }, [fetcher.data, navigate]);
  return <h1>effects</h1>;
}

/** What the comments page's action stored: it redirects to the page, or answers data for an empty comment. */
const comments: string[] = [];
function Comments(): React.ReactNode {
  const data = useLoaderData() as { comments: number };
  const action = useActionData<{ error?: string }>();
  return (
    <>
      <h1>{data.comments} comments</h1>
      <p id='comment-error'>{action?.error}</p>
      <Form method='post'>
        <input name='author' defaultValue='Ada' id='comment-author' />
        <textarea name='comment' id='comment-text' />
        <button type='submit' id='comment-submit'>
          comment
        </button>
      </Form>
    </>
  );
}

function Search(): React.ReactNode {
  const [params, setParams] = useSearchParams({ sort: 'new' });
  seen['search'] = params.toString();
  seen['setSearch'] = setParams;
  return <h1>search</h1>;
}

function PostError(): React.ReactNode {
  const error = useRouteError() as { status: number; data: unknown };
  return <h1>error {error.status}</h1>;
}

/** The encoding each submission gave the layout's shouldRevalidate. */
const encodings: string[] = [];

const routes = (side: 'server' | 'client') => [
  {
    id: 'root-layout',
    path: '/',
    shouldRevalidate: ({
      formEncType,
      defaultShouldRevalidate,
    }: {
      formEncType?: string;
      defaultShouldRevalidate: boolean;
    }) => {
      if (formEncType) encodings.push(formEncType);
      return defaultShouldRevalidate;
    },
    loader: () => {
      loads.push(`${side} root`);
      return { site: 'Acme' };
    },
    Component: Layout,
    children: [
      {
        id: 'index-page',
        index: true,
        loader: ({ request }: { request: Request }) => `page data ${new URL(request.url).search}`,
        Component: Home,
      },
      { id: 'effects-page', path: 'effects', Component: Effects },
      { id: 'up-page', path: 'up', action: () => ({ name: 'up' }), Component: () => <h1>up</h1> },
      {
        id: 'scrolled-page',
        path: 'scrolled',
        // A restoration that mounts after hydration scrolls on its first navigation.
        Component: () => (
          <>
            <ScrollRestoration />
            <h1>scrolled</h1>
          </>
        ),
      },
      {
        id: 'post-page',
        path: 'posts/:id',
        loader: ({ params }: { params: Record<string, string | undefined> }) => {
          loads.push(`${side} post ${params['id']}`);
          if (params['id'] === 'gone') throw new Response('gone', { status: 410 });
          return { title: `Post ${params['id']}` };
        },
        action: actionHandler,
        Component: Post,
        ErrorBoundary: PostError,
      },
      { id: 'search-page', path: 'search', Component: Search },
      {
        id: 'comments-page',
        path: 'comments',
        loader: () => ({ comments: comments.length }),
        action: async ({ request }: { request: Request }) => {
          const comment = String((await request.formData()).get('comment'));
          if (comment === '') return { error: 'empty' };
          comments.push(comment);
          return new Response(null, { status: 303, headers: { Location: '/comments' } });
        },
        Component: Comments,
      },
      {
        id: 'lazy-page',
        path: 'lazy',
        lazy: async () => {
          lazyLoads.push('lazy');
          return { Component: () => <h1>lazy</h1> };
        },
      },
    ],
  },
];

// ---------------------------------------------------------------------------
// The server render, before the DOM exists.
// ---------------------------------------------------------------------------

const serverRoutes = routes('server');
const context = await createStaticHandler(serverRoutes).query(new Request('http://localhost/posts/1'));
if (context instanceof Response) throw new Error('the server render redirected');
const serverHtml = renderToString(<StaticRouterProvider router={createStaticRouter(serverRoutes, context)} />);
const payload = JSON.parse(JSON.stringify(hydrationPayload(context)));
loads.length = 0;

// ---------------------------------------------------------------------------
// The browser.
// ---------------------------------------------------------------------------

const browser = new Window({ url: 'http://localhost/posts/1' });
const NativeFormData = globalThis.FormData;
/** Bun's form data, read from a happy-dom form as a browser reads it, so Bun's `Request` takes it as a body. */
class BrowserFormData extends NativeFormData {
  constructor(form?: unknown, submitter?: unknown) {
    super();
    if (!form) return;
    const read = new browser.FormData(form as never);
    for (const [key, value] of read as unknown as Iterable<[string, string]>) this.append(key, value);
    const button = submitter as { name?: string; value?: string } | undefined;
    if (button?.name) this.append(button.name, button.value ?? '');
  }
}
let scrolledTo: number[] = [];
let scrolledInto: string[] = [];
browser.scrollTo = ((_x: number, y: number) => scrolledTo.push(y)) as typeof browser.scrollTo;
browser.HTMLElement.prototype.scrollIntoView = function (this: HTMLElement) {
  scrolledInto.push(this.id);
};
Object.assign(globalThis, {
  window: browser,
  document: browser.document,
  navigator: browser.navigator,
  sessionStorage: browser.sessionStorage,
  Node: browser.Node,
  HTMLElement: browser.HTMLElement,
  HTMLFormElement: browser.HTMLFormElement,
  HTMLButtonElement: browser.HTMLButtonElement,
  HTMLInputElement: browser.HTMLInputElement,
  Event: browser.Event,
  MouseEvent: browser.MouseEvent,
  FocusEvent: browser.FocusEvent,
  SubmitEvent: browser.SubmitEvent,
  CustomEvent: browser.CustomEvent,
  FormData: BrowserFormData,
});
browser.document.cookie = '_csrf=token-1';
globalThis.fetch = (async (_url: string, init: RequestInit) => {
  const headers = new Headers(init.headers);
  const fields = Object.fromEntries(init.body as FormData) as Record<string, string>;
  posts.push({ csrf: headers.get('X-CSRF-Token'), fields });
  return new Response(JSON.stringify({ name: fields['name'] }), { headers: { 'Content-Type': 'application/json' } });
}) as typeof fetch;

const { hydrateRoot } = await import('react-dom/client');

async function waitFor(done: () => boolean, what: string): Promise<void> {
  const deadline = Date.now() + 5000;
  while (!done()) {
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}: ${errors.join(' | ')}`);
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

const container = browser.document.createElement('div');
container.innerHTML = serverHtml;
browser.document.body.appendChild(container);
// The server markup as the DOM serializes it, to compare with the markup after hydration.
const serverDom = container.innerHTML;
const $ = (selector: string) => container.querySelector(selector) as unknown as HTMLElement;
const text = (selector: string) => $(selector)?.textContent ?? '';
const click = (selector: string, init: { ctrlKey?: boolean; button?: number } = {}) => {
  const event = new browser.MouseEvent('click', { bubbles: true, cancelable: true, button: 0, ...init });
  $(selector).dispatchEvent(event as unknown as Event);
  return event.defaultPrevented;
};

const history = createMemoryHistory(['/posts/1']);
const router = createRouter({ routes: routes('client'), history, hydrationData: payload });
const events: unknown[] = [];
browser.addEventListener('putnami:navigation', (event) => events.push((event as unknown as CustomEvent).detail));
dispatchNavigations(router);
// Counts the provider's subscriptions: one, however often it renders.
let subscriptions = 0;
const subscribe = router.subscribe;
router.subscribe = (listener) => {
  subscriptions++;
  return subscribe(listener);
};

// React reports a hydration mismatch of an attribute, such as a link's href, on the console.
const hydrationWarnings: string[] = [];
// biome-ignore lint/suspicious/noConsole: the hydration warnings are read from the console
const consoleError = console.error;
// biome-ignore lint/suspicious/noConsole: the hydration warnings are read from the console
console.error = (...args: unknown[]) => {
  hydrationWarnings.push(args.map(String).join(' '));
};
hydrateRoot(
  container as unknown as HTMLElement,
  <>
    <RouterProvider router={router} />
  </>,
  { onRecoverableError: record, onCaughtError: record, onUncaughtError: record },
);
// The scroll restoration's effect runs once the hydrated tree commits: the links then handle their clicks.
await waitFor(() => browser.history.scrollRestoration === 'manual', 'the hydration to commit');
await settle();

// biome-ignore lint/suspicious/noConsole: the hydration warnings are read from the console
console.error = consoleError;
const hydrationScroll = [...scrolledTo, ...scrolledInto];
const report: BindingsReport = {
  hydration: {
    sameMarkup: container.innerHTML === serverDom,
    clientLoads: [...loads],
    text: text('h1'),
    warnings: hydrationWarnings,
  },
  hooks: {},
  link: {},
  form: {},
  scroll: { hydration: hydrationScroll },
  head: {},
  events,
  errors,
};

// The hooks of a hydrated page.
report.hooks['hydrated'] = {
  params: seen['params'],
  title: seen['title'],
  match: seen['match'],
  location: seen['location'],
  document: browser.document.title,
};

// ---------------------------------------------------------------------------
// Links.
// ---------------------------------------------------------------------------

loads.length = 0;
report.link['clickPrevented'] = click('#to-2');
await waitFor(() => text('h1') === 'Post 2', 'post 2');
report.link['push'] = { entries: history.entries.length, index: history.index, loads: [...loads] };
report.hooks['navigated'] = { params: seen['params'], match: seen['match'], navigation: seen['navigation'] };

loads.length = 0;
const entries = history.entries.length;
click('#to-2');
await waitFor(() => loads.length === 2, 'the loaders to run again');
await settle();
report.link['sameUrl'] = { entries: history.entries.length - entries, loads: [...loads] };

click('#to-query');
await waitFor(() => seen['location'] === '/posts/1?tab=a#comments', 'the query link');
report.link['query'] = seen['location'];

const before = history.entries.length;
seen['placeholderClicks'] = 0;
report.link['placeholderPrevented'] = click('#placeholder');
await settle();
report.link['placeholder'] = { clicks: seen['placeholderClicks'], entries: history.entries.length - before };

report.link['modifiedPrevented'] = click('#to-1', { ctrlKey: true });
report.link['middlePrevented'] = click('#to-1', { button: 1 });
report.link['absolute'] = $('#to-absolute').getAttribute('href');
click('#to-absolute');
await waitFor(() => text('h1') === 'Post 3', 'the absolute link');
report.link['absoluteLocation'] = seen['location'];

const fetchesBeforeIntent = posts.length;
$('#to-lazy').dispatchEvent(new browser.MouseEvent('mouseover', { bubbles: true }) as unknown as Event);
await settle();
report.link['intent'] = {
  lazy: [...lazyLoads],
  // A prefetch sends no request: a route data answer is never cached for the navigation to read.
  requests: posts.length - fetchesBeforeIntent,
  prefetched: Array.from(browser.document.head.querySelectorAll('link[rel="prefetch"]')).map((l) =>
    l.getAttribute('href'),
  ),
};

// ---------------------------------------------------------------------------
// Forms.
// ---------------------------------------------------------------------------

await router.navigate('/posts/1');
await waitFor(() => text('h1') === 'Post 1', 'post 1');
loads.length = 0;
const beforePost = history.entries.length;
click('#post-submit');
await waitFor(() => seen['action'] === 'Ada', 'the action data');
await settle();
report.form['form'] = {
  post: posts.at(-1),
  loads: [...loads],
  location: seen['location'],
  // A post to the current URL replaces its entry.
  entries: history.entries.length - beforePost,
};

await router.navigate('/comments');
await waitFor(() => text('h1') === '0 comments', 'the comments page');
const field = (id: string) => document.querySelector(id) as unknown as HTMLInputElement;
const fields = () => ({ author: field('#comment-author').value, comment: field('#comment-text').value });
field('#comment-author').value = 'Grace';
click('#comment-submit');
await waitFor(() => text('#comment-error') === 'empty', 'the action data of an empty comment');
await settle();
const answered = fields();
field('#comment-text').value = 'Nice';
click('#comment-submit');
await waitFor(() => text('h1') === '1 comments', 'the page the action redirects to');
await settle();
report.form['samePage'] = { answered, redirected: fields(), stored: [...comments] };
await router.navigate('/posts/1');
await waitFor(() => text('h1') === 'Post 1', 'post 1 again');

const postsBefore = posts.length;
const errorsBefore = errors.length;
const uncaught: string[] = [];
const onError = (event: Event) => {
  uncaught.push((event as unknown as ErrorEvent).error?.message ?? String((event as unknown as ErrorEvent).message));
  event.preventDefault();
};
// React rethrows an error a handler throws outside the dispatch.
const onUncaught = (error: Error) => uncaught.push(error.message);
process.on('uncaughtException', onUncaught);
browser.addEventListener('error', onError as never);
for (const button of ['#plain-submit', '#submitter-plain']) {
  try {
    click(button);
  } catch (error) {
    uncaught.push((error as Error).message);
  }
}
await settle();
browser.removeEventListener('error', onError as never);
process.off('uncaughtException', onUncaught);
report.form['plain'] = { posted: posts.length - postsBefore, errors: [...errors.slice(errorsBefore), ...uncaught] };
errors.length = errorsBefore;

const postsBeforeBogus = posts.length;
encodings.length = 0;
click('#submitter-bogus');
await waitFor(() => posts.length > postsBeforeBogus && encodings.length > 0, 'the bogus-encoded post');
await settle();
report.form['bogus'] = { encodings: [...encodings] };

loads.length = 0;
click('#fetcher-submit');
await waitFor(() => (seen['fetcher'] as { data: string | null }).data === 'Grace', 'the fetcher data');
await settle();
report.form['fetcher'] = { post: posts.at(-1), loads: [...loads], state: seen['fetcher'] };

try {
  await (seen['fetcherSubmit'] as (target: unknown, options: unknown) => Promise<void>)(
    { a: '1' },
    { method: 'post', encType: 'application/json' },
  );
  report.form['json'] = 'sent';
} catch (error) {
  report.form['json'] = (error as Error).message;
}

// A fetcher submission to a relative action resolves it from the route, or from the URL with `relative: 'path'`.
await router.navigate('/posts/2');
await waitFor(() => text('h1') === 'Post 2', 'post 2 for the relative actions');
const relativeSubmit = seen['fetcherSubmit'] as (target: unknown, options: unknown) => Promise<void>;
const postsBeforeRelative = posts.length;
await relativeSubmit({ name: 'x' }, { method: 'post', action: '../up' });
await waitFor(() => (seen['fetcher'] as { data: string | null }).data === 'up', 'the route-relative action');
report.form['routeRelative'] = { data: 'up', posted: posts.length - postsBeforeRelative };
await relativeSubmit({ name: 'x' }, { method: 'post', action: '../up', relative: 'path' });
await waitFor(() => (seen['fetcher'] as { data: string | null }).data === 'x', 'the path-relative action');
report.form['pathRelative'] = { data: 'x', posted: posts.length - postsBeforeRelative };
await router.navigate('/posts/1');
await waitFor(() => text('h1') === 'Post 1', 'post 1 for the search');

click('#search-submit');
await waitFor(() => text('h1') === 'search', 'the search page');
report.form['get'] = { search: seen['search'], location: `${history.location().pathname}${history.location().search}` };

(seen['setSearch'] as (next: (previous: URLSearchParams) => URLSearchParams) => void)((previous) => {
  previous.set('page', '2');
  return previous;
});
await waitFor(() => String(seen['search']).includes('page=2'), 'the new query');
report.hooks['searchParams'] = seen['search'];

// ---------------------------------------------------------------------------
// Errors and revalidation.
// ---------------------------------------------------------------------------

await router.navigate('/posts/gone');
await waitFor(() => text('h1') === 'error 410', 'the error boundary');
report.hooks['routeError'] = text('h1');

await router.navigate('/posts/1');
await waitFor(() => text('h1') === 'Post 1', 'post 1 again');
loads.length = 0;
await (seen['revalidate'] as () => Promise<void>)();
report.hooks['revalidate'] = { loads: [...loads], navigation: (seen['navigation'] as string[]).at(-1) };

// ---------------------------------------------------------------------------
// Scroll: the layout renders the scroll restoration.
// ---------------------------------------------------------------------------

scrolledTo = [];
scrolledInto = [];
history.scrollTo(300);
await router.navigate('/posts/2');
await waitFor(() => text('h1') === 'Post 2', 'post 2 for the scroll');
await settle();
report.scroll['push'] = [...scrolledTo];

scrolledTo = [];
await router.navigate('/posts/2#target');
await settle();
report.scroll['hash'] = { into: [...scrolledInto], to: [...scrolledTo] };

scrolledTo = [];
scrolledInto = [];
click('#keep-scroll');
await waitFor(() => text('h1') === 'Post 3', 'post 3');
await settle();
report.scroll['prevent'] = [...scrolledTo];

scrolledTo = [];
history.go(-3);
await waitFor(() => text('h1') === 'Post 1', 'the back step');
await settle();
report.scroll['back'] = [...scrolledTo];
report.scroll['restoration'] = browser.history.scrollRestoration;

scrolledTo = [];
await router.navigate('/scrolled');
await waitFor(() => text('h1') === 'scrolled', 'the scrolled page');
await settle();
// The layout's restoration and the page's own, which mounted after hydration.
report.scroll['mountedLater'] = [...scrolledTo];

// ---------------------------------------------------------------------------
// Fetchers in an index route, and effects on the router's callbacks.
// ---------------------------------------------------------------------------

await router.navigate('/');
await waitFor(() => text('h1') === 'home', 'the index page');
click('#index-submit');
await (seen['indexLoad'] as (href: string) => Promise<void>)('.');
await waitFor(() => (seen['index'] as { load: string | null }).load !== null, 'the index fetchers');
await settle();
report.form['index'] = seen['index'];

loads.length = 0;
await router.navigate('/effects');
await waitFor(() => text('h1') === 'Post 5', 'the effect navigation');
await settle();
report.hooks['effects'] = { runs: { ...effectRuns }, loads: [...loads] };
report.hooks['subscriptions'] = subscriptions;

// ---------------------------------------------------------------------------
// Navigation events under a basename.
// ---------------------------------------------------------------------------

const based = createRouter({
  routes: routes('client'),
  history: createMemoryHistory(['/fr/posts/1']),
  basename: '/fr',
  hydrationData: payload,
});
const basedEvents = events.length;
dispatchNavigations(based);
await based.navigate('/posts/2');
report.events = events.slice(0, basedEvents);
report.basenameEvents = events.slice(basedEvents);

// ---------------------------------------------------------------------------
// The head after navigations of the hydrated page.
// ---------------------------------------------------------------------------

await router.navigate('/posts/2');
await waitFor(() => text('h1') === 'Post 2', 'post 2 for the head');
await settle();
report.head['post'] = browser.document.title;
await router.navigate('/search');
await waitFor(() => text('h1') === 'search', 'search for the head');
await settle();
report.head['layout'] = browser.document.title;

// ---------------------------------------------------------------------------
// A page hydrated under <StrictMode>: React runs its effects twice.
// ---------------------------------------------------------------------------

const strictContainer = browser.document.createElement('div');
strictContainer.innerHTML = serverHtml;
browser.document.body.appendChild(strictContainer);
const strict = createRouter({
  routes: routes('client'),
  history: createMemoryHistory(['/posts/1']),
  hydrationData: payload,
});
scrolledTo = [];
scrolledInto = [];
hydrateRoot(
  strictContainer as unknown as HTMLElement,
  <StrictMode>
    <RouterProvider router={strict} />
  </StrictMode>,
  { onRecoverableError: record, onCaughtError: record, onUncaughtError: record },
);
await settle();
await settle();
// The hydrated page keeps the reader's scroll through both runs of the effects; a revalidation keeps it too.
await strict.revalidate();
await settle();
report.scroll['strictHydration'] = [...scrolledTo, ...scrolledInto];
await strict.navigate('/posts/2');
await settle();
report.scroll['strictPush'] = [...scrolledTo];

process.stdout.write(`${JSON.stringify(report)}\n`);
// A router keeps timers and listeners alive, so the process does not end alone.
process.exit(0);
