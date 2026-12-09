import { afterEach, beforeEach, describe, expect, it, mock } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { isRouteErrorResponse, RELOAD_DOCUMENT_HEADER } from '../../src/shared/router/responses';
import { createMemoryRouter } from '../utils/memory-router';
import { actionHandler as clientActionHandler } from '../../src/client/form/action.handler';
import { loadRouteData, routeLoaderHandler } from '../../src/client/form/loader.handler';
import { routeDataPath } from '../../src/client/form/route-data-path';
import { setRouterRoutes } from '../../src/client/router/router-routes';

// The handlers call fetch(input, init); Bun's fetch type also carries preconnect.
type Fetch = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;

/** The route data endpoint's answer when route `id`'s own request answered `response`. */
async function routeData(id: string, response: Response): Promise<Response> {
  const headers: Record<string, string> = {};
  response.headers.forEach((value, name) => {
    headers[name] = value;
  });
  const body = await response.text();
  return Response.json({ [id]: { status: response.status, headers, ...(body ? { body } : {}) } });
}

/** The routes a route data request names. */
const namedRoutes = (init?: RequestInit) =>
  String((init?.headers as Record<string, string> | undefined)?.['X-Putnami-Loader'] ?? '')
    .split(',')
    .map(decodeURIComponent);

/** Answers `{ ok: true }` for every route the request names. */
const answerEach: Fetch = async (_input, init) =>
  Response.json(
    Object.fromEntries(
      namedRoutes(init).map((id) => [
        id,
        { status: 200, headers: { 'content-type': 'application/json' }, body: '{"ok":true}' },
      ]),
    ),
  );

describe('Client Form Handlers', () => {
  const originalFetch = globalThis.fetch;
  const fetchMock = mock<Fetch>(answerEach);

  beforeEach(() => {
    fetchMock.mockClear();
    globalThis.fetch = fetchMock as unknown as typeof fetch;
    Reflect.deleteProperty(globalThis, 'document');
    Reflect.deleteProperty(globalThis, 'window');
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    Reflect.deleteProperty(globalThis, 'document');
    Reflect.deleteProperty(globalThis, 'window');
  });

  describe('routeLoaderHandler', () => {
    it('returns a function when called', () => {
      const handler = routeLoaderHandler('page');
      expect(typeof handler).toBe('function');
    });

    it('fetches the route data endpoint of the page, naming its own route alone', async () => {
      const handler = routeLoaderHandler('page');
      const response = await handler({
        request: new Request('http://localhost/tasks'),
        params: {},
        context: undefined,
      });

      expect(fetchMock).toHaveBeenCalledWith('http://localhost/tasks.data', {
        headers: { Accept: 'application/json', 'X-Putnami-Loader': 'page' },
        signal: expect.any(AbortSignal),
      });
      expect(response).toBeInstanceOf(Response);
    });

    const followsNavigation = {
      feature: 'typescript/web-application-delivery',
      requirement: 'loader-fetch-follows-its-navigation',
      check: 'an-interrupted-navigation-aborts-its-loader-fetch',
    } as const;

    specTest('aborts its fetch when the request of its navigation aborts', followsNavigation, async () => {
      const navigation = new AbortController();
      await routeLoaderHandler('page')({
        request: new Request('http://localhost/tasks', { signal: navigation.signal }),
        params: {},
        context: undefined,
      });
      const signal = fetchMock.mock.calls[0]?.[1]?.signal;

      expect(signal?.aborted).toBe(false);
      navigation.abort();
      expect(signal?.aborted).toBe(true);
    });

    specTest(
      'fails its fetch after the client fetch timeout while its navigation goes on',
      { ...followsNavigation, check: 'the-client-fetch-timeout-still-fails-a-slow-loader-request' },
      async () => {
        Reflect.set(globalThis, 'window', { __reactClientFetchTimeoutMs: 20 });
        await routeLoaderHandler('page')({
          request: new Request('http://localhost/tasks', { signal: new AbortController().signal }),
          params: {},
          context: undefined,
        });
        const signal = fetchMock.mock.calls[0]?.[1]?.signal;

        expect(signal?.aborted).toBe(false);
        await new Promise((resolve) => setTimeout(resolve, 80));
        expect(signal?.aborted).toBe(true);
        expect((signal?.reason as Error | undefined)?.name).toBe('TimeoutError');
      },
    );

    specTest('aborts the fetch of a navigation another navigation interrupts', followsNavigation, async () => {
      const signals = new Map<string, AbortSignal>();
      fetchMock.mockImplementation((input, init) => {
        const url = String(input);
        if (init?.signal) signals.set(url, init.signal);
        if (!url.endsWith('/slow.data')) return routeData('fast', Response.json({ page: 'fast' }));
        // The slow endpoint answers only when its fetch aborts, as a network request does.
        return new Promise<Response>((_, reject) => {
          init?.signal?.addEventListener('abort', () => reject(init.signal?.reason), { once: true });
        });
      });
      const router = createMemoryRouter(
        [
          { path: '/', element: null },
          { id: 'slow', path: '/slow', loader: routeLoaderHandler('slow') as never, element: null },
          { id: 'fast', path: '/fast', loader: routeLoaderHandler('fast') as never, element: null },
        ],
        { initialEntries: ['/'] },
      );

      try {
        const stale = router.navigate('/slow');
        // The second navigation starts once the first one's fetch is in flight.
        while (!signals.has('http://localhost/slow.data')) await Bun.sleep(1);
        await router.navigate('/fast');
        await stale;
      } finally {
        router.dispose();
        fetchMock.mockImplementation(answerEach);
      }
      const { loaderData, location } = router.state;

      expect(signals.get('http://localhost/slow.data')?.aborted).toBe(true);
      expect(signals.get('http://localhost/fast.data')?.aborted).toBe(false);
      expect(location.pathname).toBe('/fast');
      expect(loaderData['slow']).toBeUndefined();
    });

    specTest(
      'a loader HttpException reaches the error boundary with its status on a client navigation',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'ssr-response',
        check: 'an-http-exception-a-loader-throws-answers-its-own-status',
      },
      async () => {
        // The route's answer is the projection a full page load gives the boundary.
        fetchMock.mockImplementationOnce(async () =>
          routeData(
            'table',
            new Response(JSON.stringify({ statusCode: 404, error: 'Not Found', message: 'rows out of range' }), {
              status: 404,
              headers: { 'Content-Type': 'application/json' },
            }),
          ),
        );
        const router = createMemoryRouter(
          [
            { path: '/', element: null },
            { id: 'table', path: '/table/:rows', loader: routeLoaderHandler('table') as never, element: null },
          ],
          { initialEntries: ['/'] },
        );

        await router.navigate('/table/9999');
        const routeError = router.state.errors?.['table'];
        router.dispose();

        expect(isRouteErrorResponse(routeError)).toBe(true);
        expect(routeError).toMatchObject({
          status: 404,
          statusText: 'Not Found',
          data: { statusCode: 404, error: 'Not Found', message: 'rows out of range' },
        });
        expect(router.state.loaderData['table']).toBeUndefined();
      },
    );

    // An HTTP/2 answer carries no status text: the Fetch spec gives it as ''.
    const loaderFailure = async (body: unknown, status: number) => {
      fetchMock.mockImplementationOnce(async () =>
        routeData(
          'page',
          new Response(JSON.stringify(body), {
            status,
            statusText: '',
            headers: { 'Content-Type': 'application/json' },
          }),
        ),
      );
      return await routeLoaderHandler('page')({
        request: new Request('http://localhost/posts/1'),
        params: {},
        context: undefined,
      }).catch((error: unknown) => error);
    };

    it('keeps the projection the server answers as it came', async () => {
      expect(
        await loaderFailure({ statusCode: 404, error: 'Not Found', message: 'Post not found' }, 404),
      ).toMatchObject({
        data: { statusCode: 404, error: 'Not Found', message: 'Post not found' },
        init: { status: 404, statusText: 'Not Found' },
      });
    });

    it('keeps nothing of an answer that is not the projection but its status', async () => {
      for (const body of [
        'Post not found',
        { statusCode: 403, message: 'not an admin', error: '' },
        { statusCode: 403, error: 'Forbidden', message: 'not an admin', table: 'secret_admins' },
        ['secret_admins'],
      ]) {
        expect(await loaderFailure(body, 403)).toMatchObject({
          data: { statusCode: 403, error: 'Forbidden', message: 'Forbidden' },
          init: { status: 403, statusText: 'Forbidden' },
        });
      }
    });

    it('returns a non-error answer below 400 as it came', async () => {
      fetchMock.mockImplementationOnce(async () => routeData('page', new Response(null, { status: 304 })));

      const answer = (await routeLoaderHandler('page')({
        request: new Request('http://localhost/posts/1'),
        params: {},
        context: undefined,
      })) as Response;
      expect(answer.status).toBe(304);
    });

    it('reaches the error boundary with the status of a loader endpoint that answered no JSON', async () => {
      fetchMock.mockImplementationOnce(
        async () => new Response('Bad Gateway', { status: 502, statusText: 'Bad Gateway' }),
      );

      const thrown = await routeLoaderHandler('page')({
        request: new Request('http://localhost/tasks'),
        params: {},
        context: undefined,
      }).catch((error: unknown) => error);

      expect(thrown).toMatchObject({
        data: { statusCode: 502, error: 'Bad Gateway', message: 'Bad Gateway' },
        init: { status: 502, statusText: 'Bad Gateway' },
      });
    });

    it('names the status of a loader endpoint that answered no JSON and no status text', async () => {
      // HTTP/2 answers carry no status text: the client's table names it.
      fetchMock.mockImplementationOnce(async () => new Response('unavailable', { status: 503 }));

      const thrown = await routeLoaderHandler('page')({
        request: new Request('http://localhost/tasks'),
        params: {},
        context: undefined,
      }).catch((error: unknown) => error);

      expect(thrown).toMatchObject({
        data: { statusCode: 503, error: 'Service Unavailable', message: 'Service Unavailable' },
        init: { status: 503, statusText: 'Service Unavailable' },
      });
    });

    it('keeps the query string after the JSON suffix', async () => {
      await routeLoaderHandler('page')({
        request: new Request('http://localhost/tasks?page=2&sort=name'),
        params: {},
        context: undefined,
      });

      expect(fetchMock).toHaveBeenCalledWith('http://localhost/tasks.data?page=2&sort=name', {
        headers: { Accept: 'application/json', 'X-Putnami-Loader': 'page' },
        signal: expect.any(AbortSignal),
      });
    });

    describe('redirects', () => {
      const navigate = () =>
        routeLoaderHandler('page')({
          request: new Request('http://localhost/app/tasks/7'),
          params: {},
          context: undefined,
        }) as Promise<Response>;

      it('returns a router redirect, resolved against the page URL, when the loader redirects', async () => {
        fetchMock.mockImplementationOnce(async () =>
          routeData(
            'page',
            new Response(null, {
              status: 204,
              headers: { 'X-Putnami-Redirect': '../login?from=7', 'X-Putnami-Redirect-Status': '307' },
            }),
          ),
        );

        const result = await navigate();

        expect(result.status).toBe(307);
        expect(result.headers.get('Location')).toBe('http://localhost/app/login?from=7');
      });

      it('keeps a redirect to another origin absolute', async () => {
        fetchMock.mockImplementationOnce(async () =>
          routeData(
            'page',
            new Response(null, { status: 204, headers: { 'X-Putnami-Redirect': 'https://idp.example.com/authorize' } }),
          ),
        );

        const result = await navigate();

        expect(result.status).toBe(302);
        expect(result.headers.get('Location')).toBe('https://idp.example.com/authorize');
      });

      it('redirects to the page fetch already followed when a redirect came before the loader route', async () => {
        fetchMock.mockImplementationOnce(async () => {
          // fetch keeps `Accept: application/json` when it follows, so the page answers a JSON error.
          const followed = new Response(JSON.stringify({ error: 'Method Not Allowed' }), {
            status: 405,
            headers: { 'Content-Type': 'application/json' },
          });
          Object.defineProperty(followed, 'redirected', { value: true });
          Object.defineProperty(followed, 'url', { value: 'http://localhost/login' });
          return followed;
        });

        const result = await navigate();

        expect(result.status).toBe(302);
        expect(result.headers.get('Location')).toBe('http://localhost/login');
      });

      it('keeps the data of a route data endpoint that fetch reached through a redirect', async () => {
        const followed = await routeData('page', Response.json({ id: 7 }));
        Object.defineProperty(followed, 'redirected', { value: true });
        Object.defineProperty(followed, 'url', { value: 'http://localhost/app/tasks/7.data' });
        fetchMock.mockImplementationOnce(async () => followed);

        expect(await (await navigate()).json()).toEqual({ id: 7 });
      });

      describe('to a page the router does not render', () => {
        const documentLoad = {
          feature: 'typescript/web-application-delivery',
          requirement: 'redirect-outside-the-router',
          check: 'a-redirect-to-a-page-the-router-does-not-render-loads-a-document',
        };
        const inRouter = {
          feature: 'typescript/web-application-delivery',
          requirement: 'redirect-outside-the-router',
          check: 'a-redirect-to-a-router-page-stays-in-the-router',
        };
        const answerRedirect = (location: string) =>
          fetchMock.mockImplementationOnce(async () =>
            routeData('page', new Response(null, { status: 204, headers: { 'X-Putnami-Redirect': location } })),
          );
        const answerFollowedPage = (url: string) =>
          fetchMock.mockImplementationOnce(async () => {
            const followed = new Response('<!DOCTYPE html><html></html>', {
              status: 200,
              headers: { 'Content-Type': 'text/html' },
            });
            Object.defineProperty(followed, 'redirected', { value: true });
            Object.defineProperty(followed, 'url', { value: url });
            return followed;
          });
        const isDocumentLoad = (result: Response) => result.headers.has(RELOAD_DOCUMENT_HEADER);

        beforeEach(() => {
          setRouterRoutes(
            [
              {
                path: '/',
                children: [
                  { path: 'tasks/:id', id: 'root-tasks-id-page' },
                  { path: 'docs/*', id: 'root-docs-*-page' },
                  { path: '*' },
                ],
              },
            ],
            '/app',
          );
        });

        afterEach(() => {
          setRouterRoutes(undefined);
        });

        specTest('loads a document for a redirect to a server-only path', documentLoad, async () => {
          answerRedirect('/app/login');

          const result = await navigate();

          expect(isDocumentLoad(result)).toBe(true);
          expect(result.headers.get('Location')).toBe('http://localhost/app/login');
        });

        specTest(
          'loads a document for a followed redirect that ended on a server-only page',
          documentLoad,
          async () => {
            answerFollowedPage('http://localhost/app/login');

            const result = await navigate();

            expect(isDocumentLoad(result)).toBe(true);
            expect(result.headers.get('Location')).toBe('http://localhost/app/login');
          },
        );

        it('loads a document for a redirect outside the basename', async () => {
          answerRedirect('/login');

          expect(isDocumentLoad(await navigate())).toBe(true);
        });

        specTest('stays in the router for a redirect to a router page', inRouter, async () => {
          answerRedirect('/app/tasks/8');

          const result = await navigate();

          expect(isDocumentLoad(result)).toBe(false);
          expect(result.headers.get('Location')).toBe('http://localhost/app/tasks/8');
        });

        specTest('stays in the router for a followed redirect that ended on a router page', inRouter, async () => {
          answerFollowedPage('http://localhost/app/docs/intro');

          const result = await navigate();

          expect(isDocumentLoad(result)).toBe(false);
          expect(result.headers.get('Location')).toBe('http://localhost/app/docs/intro');
        });

        it('leaves a redirect to another origin to the router', async () => {
          answerRedirect('https://idp.example.com/authorize');

          const result = await navigate();

          expect(isDocumentLoad(result)).toBe(false);
          expect(result.headers.get('Location')).toBe('https://idp.example.com/authorize');
        });
      });
    });
  });

  describe('routeDataPath', () => {
    it('adds the suffix, drops a trailing slash, and answers a basename root at _root.data', () => {
      expect(routeDataPath('/docs/intro', '')).toBe('/docs/intro.data');
      expect(routeDataPath('/docs/', '')).toBe('/docs.data');
      expect(routeDataPath('/', '')).toBe('/_root.data');
      expect(routeDataPath('/docs', '/docs')).toBe('/docs/_root.data');
      expect(routeDataPath('/docs/', '/docs')).toBe('/docs/_root.data');
      expect(routeDataPath('/docs/a', '/docs')).toBe('/docs/a.data');
    });

    it('reads the mounted basename SSR writes', () => {
      Reflect.set(globalThis, 'window', { __basename: 'docs/' });
      expect(routeDataPath('/docs')).toBe('/docs/_root.data');
    });
  });

  describe('loadRouteData', () => {
    const own = (id: string) => ({ route: { id, loader: routeLoaderHandler(id) }, params: {} }) as never;
    const load = mock(async () => ({ from: 'its own loader' }));

    it('loads every route with a route loader in one request that names them, in match order', async () => {
      const settled = await loadRouteData({
        request: new Request('http://localhost/w/acme/runs?page=2'),
        matches: [own('root-layout'), own('w-layout'), own('w-runs-page')],
        load,
      });

      expect(fetchMock).toHaveBeenCalledTimes(1);
      expect(fetchMock.mock.calls[0]?.[0]).toBe('http://localhost/w/acme/runs.data?page=2');
      expect(namedRoutes(fetchMock.mock.calls[0]?.[1])).toEqual(['root-layout', 'w-layout', 'w-runs-page']);
      expect(settled.map((result) => result.status)).toEqual(['fulfilled', 'fulfilled', 'fulfilled']);
      expect(load).not.toHaveBeenCalled();
    });

    it('runs a route with a loader of its own through it, and sends no request without a route loader', async () => {
      const custom = { route: { id: 'custom', loader: () => null }, params: {} } as never;
      const settled = await loadRouteData({ request: new Request('http://localhost/a'), matches: [custom], load });

      expect(fetchMock).not.toHaveBeenCalled();
      expect(settled).toEqual([{ status: 'fulfilled', value: { from: 'its own loader' } }]);
    });

    it('fails a route the answer does not hold with a 404, and keeps the others', async () => {
      fetchMock.mockImplementationOnce(async () => routeData('root-layout', Response.json({ ok: true })));

      const settled = await loadRouteData({
        request: new Request('http://localhost/a'),
        matches: [own('root-layout'), own('a-page')],
        load,
      });

      expect(settled[0]?.status).toBe('fulfilled');
      expect(settled[1]).toMatchObject({ status: 'rejected', reason: { init: { status: 404 } } });
    });

    it("reads a route data answer whose status is a route's server error", async () => {
      fetchMock.mockImplementationOnce(async () => {
        const answer = await routeData('a-page', new Response('{"error":"Internal Server Error"}', { status: 500 }));
        const body = (await answer.json()) as Record<string, unknown>;
        body['root-layout'] = { status: 200, headers: { 'content-type': 'application/json' }, body: '{"ok":true}' };
        return Response.json(body, { status: 500, headers: { 'X-Putnami-Route-Data': '1' } });
      });

      const settled = await loadRouteData({
        request: new Request('http://localhost/a'),
        matches: [own('root-layout'), own('a-page')],
        load,
      });

      expect(settled[0]?.status).toBe('fulfilled');
      expect(settled[1]).toMatchObject({ status: 'rejected', reason: { init: { status: 500 } } });
    });

    it('fails every route with its status when a marked server error holds no route data', async () => {
      fetchMock.mockImplementationOnce(
        async () => new Response('<html>Bad gateway</html>', { status: 502, headers: { 'X-Putnami-Route-Data': '1' } }),
      );

      const settled = await loadRouteData({
        request: new Request('http://localhost/a'),
        matches: [own('root-layout'), own('a-page')],
        load,
      });

      for (const result of settled)
        expect(result).toMatchObject({ status: 'rejected', reason: { init: { status: 502 } } });
    });

    it.each([
      ['an error of its own', '{"message":"upstream timeout"}'],
      ['null', 'null'],
    ])('fails every route with its status when a marked server error holds %s', async (_, body) => {
      fetchMock.mockImplementationOnce(
        async () =>
          new Response(body, {
            status: 502,
            headers: { 'Content-Type': 'application/json', 'X-Putnami-Route-Data': '1' },
          }),
      );

      const settled = await loadRouteData({
        request: new Request('http://localhost/a'),
        matches: [own('root-layout'), own('a-page')],
        load,
      });

      for (const result of settled)
        expect(result).toMatchObject({ status: 'rejected', reason: { init: { status: 502 } } });
    });

    it('fails every route with an answer that came before any route', async () => {
      fetchMock.mockImplementationOnce(async () => new Response('unavailable', { status: 503 }));

      const settled = await loadRouteData({
        request: new Request('http://localhost/a'),
        matches: [own('root-layout'), own('a-page')],
        load,
      });

      for (const result of settled)
        expect(result).toMatchObject({ status: 'rejected', reason: { init: { status: 503 } } });
    });

    it('fails every route with an answer that is no route data', async () => {
      fetchMock.mockImplementationOnce(async () => new Response('<html></html>', { status: 200 }));

      const settled = await loadRouteData({
        request: new Request('http://localhost/a'),
        matches: [own('a-page')],
        load,
      });

      expect(settled[0]?.status).toBe('rejected');
    });

    it('names a route id that is no URL-safe text encoded', async () => {
      await routeLoaderHandler('root-docs-*-page')({ request: new Request('http://localhost/docs/x'), params: {} });

      expect(namedRoutes(fetchMock.mock.calls[0]?.[1])).toEqual(['root-docs-*-page']);
      await routeLoaderHandler('é page')({ request: new Request('http://localhost/x'), params: {} });
      expect(namedRoutes(fetchMock.mock.calls[1]?.[1])).toEqual(['é page']);
    });
  });

  describe('clientActionHandler', () => {
    it('is a function', () => {
      expect(typeof clientActionHandler).toBe('function');
    });

    it('is an ActionFunction type', () => {
      // ActionFunction takes an object with request property
      expect(typeof clientActionHandler).toBe('function');
    });

    it('posts form data and includes the CSRF header when present', async () => {
      Object.defineProperty(globalThis, 'document', {
        configurable: true,
        value: { cookie: '_csrf=token-123' },
      });
      fetchMock.mockImplementationOnce(async (_input, init) => {
        expect(init?.method).toBe('POST');
        expect(init?.headers).toEqual({ 'X-Putnami-Action': '1', 'X-CSRF-Token': 'token-123' });
        expect(init?.body).toBeInstanceOf(FormData);
        return new Response(JSON.stringify({ saved: true }), { status: 201 });
      });

      const formData = new FormData();
      formData.set('name', 'Ada');
      const result = await clientActionHandler({
        request: new Request('http://localhost/tasks', {
          method: 'POST',
          body: formData,
        }),
      } as never);

      expect(result).toEqual({ status: 201, ok: true, saved: true });
    });

    it('returns structured error payloads for non-ok responses', async () => {
      fetchMock.mockImplementationOnce(
        async () => new Response(JSON.stringify({ message: 'invalid' }), { status: 422 }),
      );

      const formData = new FormData();
      formData.set('name', 'Ada');
      const result = await clientActionHandler({
        request: new Request('http://localhost/tasks', {
          method: 'POST',
          body: formData,
        }),
      } as never);

      expect(result).toEqual({ status: 422, ok: false, message: 'invalid' });
    });

    const submit = () =>
      clientActionHandler({
        request: new Request('http://localhost/app/tasks/7', { method: 'POST', body: new FormData() }),
      } as never);

    it('returns a router redirect, resolved against the action URL, when the action redirects', async () => {
      fetchMock.mockImplementationOnce(
        async () =>
          new Response(null, {
            status: 204,
            headers: { 'X-Putnami-Redirect': '../done?from=7', 'X-Putnami-Redirect-Status': '303' },
          }),
      );

      const result = (await submit()) as Response;

      expect(result).toBeInstanceOf(Response);
      expect(result.status).toBe(303);
      expect(result.headers.get('Location')).toBe('http://localhost/app/done?from=7');
    });

    it('keeps a redirect to another origin absolute', async () => {
      fetchMock.mockImplementationOnce(
        async () =>
          new Response(null, {
            status: 204,
            headers: { 'X-Putnami-Redirect': 'https://idp.example.com/authorize' },
          }),
      );

      const result = (await submit()) as Response;

      expect(result.status).toBe(302);
      expect(result.headers.get('Location')).toBe('https://idp.example.com/authorize');
    });

    it('redirects to the page fetch already followed when a redirect came before the action route', async () => {
      fetchMock.mockImplementationOnce(async () => {
        const followed = new Response('<!doctype html>', { status: 200, headers: { 'Content-Type': 'text/html' } });
        Object.defineProperty(followed, 'redirected', { value: true });
        Object.defineProperty(followed, 'url', { value: 'http://localhost/login' });
        return followed;
      });

      const result = (await submit()) as Response;

      expect(result.status).toBe(302);
      expect(result.headers.get('Location')).toBe('http://localhost/login');
    });

    it('keeps the data of an action that a followed 307 re-sent the POST to', async () => {
      fetchMock.mockImplementationOnce(async () => {
        const followed = new Response(JSON.stringify({ saved: true }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
        Object.defineProperty(followed, 'redirected', { value: true });
        Object.defineProperty(followed, 'url', { value: 'http://localhost/app/tasks/7/' });
        return followed;
      });

      expect(await submit()).toEqual({ status: 200, ok: true, saved: true });
    });

    it('falls back to 302 for a status React Router does not follow', async () => {
      fetchMock.mockImplementationOnce(
        async () =>
          new Response(null, {
            status: 204,
            headers: { 'X-Putnami-Redirect': '/tasks', 'X-Putnami-Redirect-Status': '300' },
          }),
      );

      const result = (await submit()) as Response;

      expect(result.status).toBe(302);
      expect(result.headers.get('Location')).toBe('http://localhost/tasks');
    });
  });
});
