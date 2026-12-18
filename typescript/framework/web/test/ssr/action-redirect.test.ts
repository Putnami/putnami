import { describe, expect, it } from 'bun:test';
import {
  type HttpMiddleware,
  type HttpPlugin,
  type HttpRequestContext,
  HttpResponse,
  type RouteHandler,
  redirect,
} from '@putnami/application';
import type { RouteObject } from '../../src/shared/router.types';
import {
  CLIENT_REDIRECT_HEADER,
  CLIENT_REDIRECT_STATUS_HEADER,
  ACTION_REQUEST_HEADER,
} from '../../src/shared/client-redirect';
import { registerRouteAction } from '../../src/ssr/route-registration.utils';

const createContext = (enhanced: boolean) =>
  ({
    req: new Request('http://localhost/tasks/7', { method: 'POST' }),
    headers: new Headers(enhanced ? { [ACTION_REQUEST_HEADER]: '1' } : {}),
    params: {},
    route: '/tasks/[id]',
    queryParams: () => ({}),
    body: async () => undefined,
    statusCode: 0,
  }) as unknown as HttpRequestContext;

/** Registers one eager action and returns the handler its HTTP route got. */
function registerAction(
  handler: (ctx: HttpRequestContext) => unknown,
  middleware?: HttpMiddleware[],
  isLazy = false,
): RouteHandler {
  let registered: RouteHandler | undefined;
  const httpPlugin = {
    post: (_route: string, routeHandler: RouteHandler) => {
      registered = routeHandler;
    },
  } as unknown as HttpPlugin;
  const actionModule = { default: { handler } };

  registerRouteAction({
    httpPlugin,
    cache: { loadModule: async () => actionModule } as never,
    route: '/tasks/[id]',
    httpRoute: '/tasks/:id',
    node: {} as RouteObject,
    action: (isLazy ? async () => actionModule : actionModule) as never,
    isLazy,
    middleware,
  });

  if (!registered) throw new Error('registerRouteAction registered no POST route');
  return registered;
}

describe('action route — redirects for the client action', () => {
  it('answers a thrown redirect with a 204 that carries its location and status', async () => {
    const route = registerAction(() => redirect('/tasks', 303));

    const result = (await route(createContext(true))) as HttpResponse;

    expect(result).toBeInstanceOf(HttpResponse);
    expect(result.status).toBe(204);
    expect(result.getHeader(CLIENT_REDIRECT_HEADER)).toBe('/tasks');
    expect(result.getHeader(CLIENT_REDIRECT_STATUS_HEADER)).toBe('303');
    expect(result.getHeader('Location')).toBeUndefined();
  });

  it('answers a returned redirect the same way and keeps its other headers', async () => {
    const route = registerAction(
      () =>
        new HttpResponse(undefined, {
          status: 302,
          headers: [
            ['Location', '/tasks'],
            ['Set-Cookie', 'session=abc'],
          ],
        }),
    );

    const result = (await route(createContext(true))) as HttpResponse;

    expect(result.status).toBe(204);
    expect(result.getHeader(CLIENT_REDIRECT_HEADER)).toBe('/tasks');
    expect(result.getHeader(CLIENT_REDIRECT_STATUS_HEADER)).toBe('302');
    expect(result.getHeader('Set-Cookie')).toBe('session=abc');
  });

  it('answers a redirect from a lazy action the same way', async () => {
    const route = registerAction(() => redirect('/tasks'), undefined, true);

    const result = (await route(createContext(true))) as HttpResponse;

    expect(result.status).toBe(204);
    expect(result.getHeader(CLIENT_REDIRECT_HEADER)).toBe('/tasks');
  });

  it('answers a redirect from the route middleware the same way', async () => {
    const login: HttpMiddleware = async () => HttpResponse.redirect('/login');
    const route = registerAction(() => ({ ok: true }), [login]);

    const result = (await route(createContext(true))) as HttpResponse;

    expect(result.status).toBe(204);
    expect(result.getHeader(CLIENT_REDIRECT_HEADER)).toBe('/login');
  });

  it('leaves a response that is no redirect unchanged', async () => {
    const response = HttpResponse.json({ errors: {} }, { status: 422 });
    const route = registerAction(() => response);

    expect(await route(createContext(true))).toBe(response);
  });

  it('rethrows a failure that is no redirect', async () => {
    const route = registerAction(() => {
      throw new Error('boom');
    });

    await expect(route(createContext(true))).rejects.toThrow('boom');
  });

  it('keeps the real redirect for a plain HTML form POST', async () => {
    const route = registerAction(() => redirect('/tasks'));

    const thrown = await Promise.resolve(route(createContext(false))).catch((error: unknown) => error);

    expect(thrown).toBeInstanceOf(HttpResponse);
    expect((thrown as HttpResponse).status).toBe(302);
    expect((thrown as HttpResponse).getHeader('Location')).toBe('/tasks');
  });
});

describe('action route — a web Response', () => {
  const passThrough: HttpMiddleware = async (_ctx, next) => next();
  const signIn = () =>
    new Response(null, { status: 303, headers: { Location: '/', 'Set-Cookie': 'session=abc; Path=/; HttpOnly' } });

  for (const [how, handler] of [
    ['returned', () => signIn()],
    [
      'thrown',
      () => {
        throw signIn();
      },
    ],
  ] as const) {
    it(`answers a ${how} redirect with a 204 the client router follows, its cookie kept`, async () => {
      const route = registerAction(handler, [passThrough]);

      const result = (await route(createContext(true))) as HttpResponse;

      expect(result).toBeInstanceOf(HttpResponse);
      expect(result.status).toBe(204);
      expect(result.getHeader(CLIENT_REDIRECT_HEADER)).toBe('/');
      expect(result.getHeader(CLIENT_REDIRECT_STATUS_HEADER)).toBe('303');
      expect(result.getHeaderEntries()).toContainEqual(['set-cookie', 'session=abc; Path=/; HttpOnly']);
    });

    it(`answers a ${how} redirect to a form posted without JavaScript with the redirect and its cookie`, async () => {
      const route = registerAction(handler, [passThrough]);

      const answer = await Promise.resolve(route(createContext(false))).catch((error: unknown) => error);

      expect(answer).toBeInstanceOf(HttpResponse);
      const response = (answer as HttpResponse).get();
      expect(response.status).toBe(303);
      expect(response.headers.get('Location')).toBe('/');
      expect(response.headers.getSetCookie()).toEqual(['session=abc; Path=/; HttpOnly']);
    });
  }

  it('sends a response that is no redirect as is, not as action data', async () => {
    const route = registerAction(
      () => new Response('signed in', { status: 200, headers: { 'Content-Type': 'text/plain' } }),
      [passThrough],
    );

    for (const enhanced of [true, false]) {
      const response = ((await route(createContext(enhanced))) as HttpResponse).get();

      expect(response.status).toBe(200);
      expect(response.headers.get('Content-Type')).toBe('text/plain');
      expect(await response.text()).toBe('signed in');
    }
  });

  it('answers a JSON web Response as json() of its data, without its connection headers', async () => {
    const route = registerAction(
      () =>
        new Response(JSON.stringify({ title: 'Taken.' }), {
          status: 409,
          headers: {
            'Content-Type': 'application/problem+json',
            Connection: 'close',
            'Keep-Alive': 'timeout=5',
            ETag: '"upstream"',
            'Set-Cookie': 'tried=1; Path=/',
          },
        }),
      [passThrough],
    );

    const result = (await route(createContext(true))) as HttpResponse;
    const response = result.get();

    expect(result.rawData()).toEqual({ title: 'Taken.' });
    expect(response.status).toBe(409);
    expect(response.headers.get('Content-Type')).toBe('application/json');
    expect(response.headers.get('Connection')).toBeNull();
    expect(response.headers.get('Keep-Alive')).toBeNull();
    expect(response.headers.get('ETag')).toBeNull();
    expect(response.headers.getSetCookie()).toEqual(['tried=1; Path=/']);
  });

  for (const [what, body, status] of [
    ['an empty body', '', 401],
    ['an HTML body', '<html>Bad gateway</html>', 502],
  ] as const) {
    it(`sends a JSON-labelled web Response with ${what} as is, with its status`, async () => {
      const route = registerAction(
        () => new Response(body, { status, headers: { 'Content-Type': 'application/json', Connection: 'close' } }),
        [passThrough],
      );

      const response = ((await route(createContext(true))) as HttpResponse).get();

      expect(response.status).toBe(status);
      expect(response.headers.get('Content-Type')).toBe('application/json');
      expect(response.headers.get('Connection')).toBeNull();
      expect(await response.text()).toBe(body);
    });
  }
});
