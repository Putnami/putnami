import React from 'react';
import { afterEach, describe, expect, it } from 'bun:test';
import {
  application,
  type Application,
  type ErrorHandler,
  http,
  type HttpMiddleware,
  type HttpRequestContext,
  HttpResponse,
} from '@putnami/application';
import { BadRequestException, ForbiddenException, HttpException, NotFoundException } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { restoreEnv } from '@putnami/utils';
import { useRouteError } from '../../src/client/bindings/route-data';
import { data, ErrorResponse } from '../../src/shared/router/responses';
import type { RouteObject } from '../../src/shared/router.types';
import { routeLoaderHandler } from '../../src/client/form/loader.handler';
// putnami:allow-import white-box: reads the source module, not the package entry
import { buildHttpContext } from '../../../application/src/http/http-context.builder';
// putnami:allow-import white-box: reads the source module, not the package entry
import { runInContext } from '../../../runtime/src/context/context.utils';
import RootHtml from '../../src/ssr/default.html';
import { CLIENT_REDIRECT_HEADER, LOADER_REQUEST_HEADER, LOADER_THROWN_HEADER } from '../../src/shared/client-redirect';
import { loaderErrorData } from '../../src/ssr/loader-exceptions';
import { pageRenderer } from '../../src/ssr/page.renderer';
import { registerRouteLoader } from '../../src/ssr/route-registration.utils';
import { RouteDataRegistry, routeDataEndpoint, type RouteDataAnswer } from '../../src/ssr/route-data';

let app: Application | undefined;

afterEach(async () => {
  await app?.stop();
  app = undefined;
});

/** The route a suffix of the former endpoints names: the page's for `.json`, its layout's for `-layout.json`. */
const routeOf = (suffix: string) => (suffix === '-layout.json' ? 'root-layout' : 'tasks-page');

/**
 * What the route data endpoint answers for one route, as that route's own
 * request answered it: the route's entry as a response, with the cookies of
 * the answer. An answer that is no route data stays as it came.
 */
async function routeResponse(base: string, suffix = '.json', init: RequestInit = {}): Promise<Response> {
  const id = routeOf(suffix);
  const response = await fetch(`${base}/tasks.data`, {
    ...init,
    headers: { Accept: 'application/json', [LOADER_REQUEST_HEADER]: id },
  });
  if (!response.headers.get('X-Putnami-Route-Data')) return response;
  const answer = ((await response.json()) as Record<string, RouteDataAnswer>)[id];
  if (!answer) return new Response(null, { status: 404 });
  const headers = new Headers(answer.headers);
  for (const cookie of response.headers.getSetCookie()) headers.append('Set-Cookie', cookie);
  return new Response(answer.body ?? null, { status: answer.status, headers });
}

/**
 * Serves one loader, as a page's and as its layout's, through the route data
 * endpoint of a real `http()` server, and returns a fetch of one route's answer
 * as the client loader sends it.
 */
async function serveLoader(
  handler: (ctx: HttpRequestContext) => unknown,
  opts: { middleware?: HttpMiddleware[]; onError?: ErrorHandler } = {},
) {
  const plugin = http({ port: 0, onError: opts.onError });
  const loaderModule = { default: { handler } };
  const page: RouteObject = { id: 'tasks-page', path: 'tasks' };
  const routes: RouteObject[] = [{ id: 'root-layout', path: '/', children: [page] }];
  const registry = new RouteDataRegistry();
  for (const node of [routes[0] as RouteObject, page]) {
    registerRouteLoader({
      registry,
      prefix: '',
      cache: { loadModule: async () => loaderModule } as never,
      route: '/tasks',
      httpRoute: '/tasks',
      node,
      loader: loaderModule as never,
      isLazy: false,
      cacheKeyPrefix: 'loader',
      middleware: opts.middleware,
    });
  }
  plugin.get('/tasks.data', routeDataEndpoint('', { routes: () => routes }, registry), {
    accept: ['application/json', '*/*'],
  });
  app = application().use(plugin);
  await app.start();
  const base = `http://localhost:${plugin.getServer()?.port}`;
  const fetchEndpoint = async (suffix = '.json') => {
    const response = await routeResponse(base, suffix);
    const text = await response.text();
    let body: unknown = text;
    try {
      body = JSON.parse(text);
    } catch {
      // A text body stays text.
    }
    return { status: response.status, body };
  };
  return Object.assign(fetchEndpoint, { base });
}

/** What the loader endpoint answers on a client navigation when the loader throws `exception`. */
async function endpointAnswer(exception: unknown, onError?: ErrorHandler) {
  const fetchEndpoint = await serveLoader(
    () => {
      throw exception;
    },
    { onError },
  );
  return await fetchEndpoint();
}

function context(url: string): HttpRequestContext {
  return Object.assign(buildHttpContext<HttpRequestContext>({ req: new Request(url) }), {
    params: {},
    statusCode: 0,
  }) as never;
}

/** Renders the route error's `data` the boundary receives on a full page load. */
function ErrorData() {
  const error = useRouteError() as { data?: unknown };
  return React.createElement('pre', { id: 'error-data' }, JSON.stringify(error.data));
}

/** The `data` the error boundary gets on a full page load when the loader throws `exception`. */
async function ssrErrorData(exception: unknown): Promise<unknown> {
  return (await ssrPage(exception)).rendered;
}

/**
 * A full page load whose loader throws `exception`: its status, the `data` its
 * error boundary renders, its loader's entry in the hydration payload, and the
 * whole document.
 */
async function ssrPage(exception: unknown) {
  const ctx = context('http://localhost/tasks');
  const handler = pageRenderer(
    () => [
      {
        path: '/tasks',
        loader: () => {
          throw exception;
        },
        element: React.createElement('div', null, 'Tasks'),
        errorElement: React.createElement(ErrorData),
      } as never,
    ],
    () => RootHtml,
    () => 'hydrate.js',
    500,
  );
  const response = (await runInContext(ctx, async () => await handler(ctx))) as HttpResponse;
  const html = await response.get().text();
  const rendered = /<pre id="error-data">([^<]*)<\/pre>/.exec(html)?.[1];
  if (rendered === undefined) throw new Error('the error boundary did not render');
  const payload = /window\.__staticRouterHydrationData = (.*?);<\/script>/.exec(html)?.[1];
  if (payload === undefined) throw new Error('the page carries no hydration payload');
  const errors = (JSON.parse(payload) as { errors: Record<string, unknown> }).errors;
  return {
    status: response.status,
    // An error that is no route error response has no `data` to render.
    rendered: rendered
      ? JSON.parse(rendered.replaceAll('&quot;', '"').replaceAll('&#x27;', "'").replaceAll('&amp;', '&'))
      : undefined,
    entry: Object.values(errors)[0] as { status?: number; data?: unknown; [key: string]: unknown },
    html,
  };
}

/** Runs `run` with `NODE_ENV` set to `mode`, then restores it. */
async function inMode<T>(mode: string, run: () => Promise<T>): Promise<T> {
  const previous = process.env.NODE_ENV;
  process.env.NODE_ENV = mode;
  try {
    return await run();
  } finally {
    process.env.NODE_ENV = previous;
  }
}

const shapes: [string, () => HttpException][] = [
  ['a string message', () => new HttpException('Post not found', 404)],
  ['an object response', () => new ForbiddenException({ message: 'not an admin', table: 'secret_admins' })],
  ['an Error cause', () => new HttpException(new Error('relation "secret_admins" does not exist'), 400)],
  ['an Error cause given to a named exception', () => new BadRequestException(new Error('db secret'))],
  ['no message', () => new HttpException({ table: 'secret_admins' }, 409)],
  ['an array response', () => new HttpException(['secret_admins'], 422)],
  ['a status outside the table', () => new HttpException('teapot brewing', 499)],
];

describe('loader error projection', () => {
  for (const [shape, build] of shapes) {
    it(`answers the SSR error data on the loader endpoint for ${shape}`, async () => {
      const { status, body } = await endpointAnswer(build());

      expect(status).toBe(build().getStatus());
      expect(body).toEqual(await ssrErrorData(build()));
      expect(Object.keys(body as object).sort()).toEqual(['error', 'message', 'statusCode']);
      expect(JSON.stringify(body)).not.toContain('secret');
    });
  }

  specTest(
    'a loader endpoint answers the error projection of a full page load',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'ssr-response',
      check: 'a-loader-endpoint-answers-the-error-projection-of-a-full-page-load',
    },
    async () => {
      const exception = new NotFoundException({ message: 'rows out of range', table: 'rows' });
      const fetchEndpoint = await serveLoader(() => {
        throw exception;
      });
      const page = await fetchEndpoint();
      const layout = await fetchEndpoint('-layout.json');

      expect(page.status).toBe(404);
      expect(page.body).toEqual({ statusCode: 404, error: 'Not Found', message: 'rows out of range' });
      expect(layout).toEqual(page);
      expect(await ssrErrorData(exception)).toEqual(page.body);
    },
  );

  it('passes the loader exception to onError first, whose response answers it', async () => {
    const seen: unknown[] = [];
    const exception = new HttpException('Session expired', 401);
    const fetchEndpoint = await serveLoader(
      () => {
        throw exception;
      },
      {
        onError: (error) => {
          seen.push(error);
          return HttpResponse.json({ login: '/login' }, { status: 401 });
        },
      },
    );

    expect(await fetchEndpoint()).toEqual({ status: 401, body: { login: '/login' } });
    expect(seen).toEqual([exception]);
  });

  it('answers the projection when onError returns nothing, after onError saw the exception', async () => {
    const seen: unknown[] = [];
    const exception = new ForbiddenException({ message: 'not an admin', table: 'secret_admins' });
    const fetchEndpoint = await serveLoader(
      () => {
        throw exception;
      },
      {
        onError: (error) => {
          seen.push(error);
          return undefined;
        },
      },
    );

    expect(await fetchEndpoint()).toEqual({
      status: 403,
      body: { statusCode: 403, error: 'Forbidden', message: 'not an admin' },
    });
    expect(seen).toEqual([exception]);
  });

  it('answers an HttpException the route middleware throws as on the page route, through onError', async () => {
    const seen: unknown[] = [];
    const guard: HttpMiddleware = async () => {
      throw new ForbiddenException({ message: 'not an admin', reason: 'role' });
    };
    const fetchEndpoint = await serveLoader(() => ({ id: 7 }), {
      middleware: [guard],
      onError: (error) => {
        seen.push(error);
        return undefined;
      },
    });

    const answer = await fetchEndpoint();

    expect(answer.status).toBe(403);
    expect(answer.body).toEqual({ message: 'not an admin', reason: 'role' });
    expect(seen).toHaveLength(1);
  });

  it('answers the status text for an exception built on an Error, even after its cause changed', () => {
    const cause = new Error('relation "secret_admins" does not exist');
    const exception = new HttpException(cause, 400);
    cause.message = 'still secret';

    expect(loaderErrorData(exception)).toEqual({ statusCode: 400, error: 'Bad Request', message: 'Bad Request' });
  });

  it("keeps the exception's own message when it equals its cause's", () => {
    const exception = new HttpException('Post not found', 404, { cause: new Error('Post not found') });

    expect(loaderErrorData(exception)).toEqual({ statusCode: 404, error: 'Not Found', message: 'Post not found' });
  });

  it('leaves an error that is no HttpException to the default answer', async () => {
    const answer = await endpointAnswer(new Error('db secret'));

    expect(answer.status).toBe(500);
    expect(answer.body).not.toHaveProperty('message');
  });
});

/**
 * A loader throw other than an `HttpException`, and what the loader endpoint
 * answers for it, which bounds what a full page load hydrates.
 */
const answers: [string, () => unknown, { status: number; body: unknown }][] = [
  [
    'a thrown web Response with a JSON body',
    () => Response.json({ reason: 'gone' }, { status: 410 }),
    { status: 410, body: { reason: 'gone' } },
  ],
  [
    'a thrown web Response with a text body',
    () => new Response('Gone for good', { status: 410 }),
    { status: 410, body: 'Gone for good' },
  ],
  [
    'a thrown HttpResponse with a JSON body',
    () => HttpResponse.json({ reason: 'gone' }, { status: 410 }),
    { status: 410, body: { reason: 'gone' } },
  ],
  [
    'a thrown HttpResponse with a text body',
    () => new HttpResponse('Conflict on row 7', { status: 409, headers: { 'content-type': 'text/plain' } }),
    { status: 409, body: 'Conflict on row 7' },
  ],
];

describe('loader throws other than an HttpException', () => {
  for (const [shape, build, expected] of answers) {
    it(`hydrates ${shape} as its loader endpoint answers it, with no onError call`, async () => {
      const seen: unknown[] = [];
      const endpoint = await endpointAnswer(build(), (error) => {
        seen.push(error);
        return undefined;
      });
      const page = await inMode('production', () => ssrPage(build()));

      expect(endpoint).toEqual(expected);
      expect(seen).toEqual([]);
      expect(page.status).toBe(endpoint.status);
      expect(page.entry.status).toBe(endpoint.status);
      expect(page.entry.data).toEqual(endpoint.body);
      expect(page.rendered).toEqual(endpoint.body);
      expect(page.html).not.toContain('bodyInit');
      expect(page.html).not.toContain('_rawData');
    });
  }

  specTest(
    'an unexpected loader error hydrates no more than its loader endpoint answers in production',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'ssr-response',
      check: 'a-failed-loader-hydrates-no-more-than-its-loader-endpoint-answers',
    },
    async () => {
      const shapes: unknown[] = [new Error('db secret'), { secret: 'db secret' }, 'db secret'];
      for (const thrown of shapes) {
        const { endpoint, page } = await inMode('production', async () => {
          const endpoint = await endpointAnswer(thrown);
          await app?.stop();
          app = undefined;
          return { endpoint, page: await ssrPage(thrown) };
        });

        expect(endpoint).toEqual({ status: 500, body: { error: 'Internal Server Error' } });
        expect(page.status).toBe(500);
        // The data the client builds from the endpoint's answer, on both paths.
        const data = { statusCode: 500, error: 'Internal Server Error', message: 'Internal Server Error' };
        expect(page.entry).toEqual({ status: 500, statusText: 'Internal Server Error', internal: false, data });
        expect(page.rendered).toEqual(data);
        expect(page.html).not.toContain('db secret');
      }
    },
  );

  it('redirects on a full page load and on its loader endpoint in production', async () => {
    for (const thrown of [
      () => HttpResponse.redirect('/login'),
      () => Response.redirect('http://localhost/login', 302),
    ]) {
      const { endpoint, page } = await inMode('production', async () => {
        const fetchEndpoint = await serveLoader(() => {
          throw thrown();
        });
        const endpoint = await fetchEndpoint();
        await app?.stop();
        app = undefined;
        const ctx = context('http://localhost/tasks');
        const handler = pageRenderer(
          () => [
            {
              path: '/tasks',
              loader: () => {
                throw thrown();
              },
              element: React.createElement('div'),
            } as never,
          ],
          () => RootHtml,
          () => 'hydrate.js',
          500,
        );
        return { endpoint, page: (await runInContext(ctx, async () => await handler(ctx))) as HttpResponse };
      });

      expect(endpoint.status).toBe(204);
      expect(page.status).toBe(302);
      expect(page.getHeader('Location')).toContain('/login');
    }
  });

  it('answers the status text of the status table, never one the loader set', async () => {
    const page = await inMode('production', () =>
      ssrPage(new Response('gone', { status: 410, statusText: 'internal detail' })),
    );

    expect(page.entry['statusText']).toBe('Gone');
    expect(page.html).not.toContain('internal detail');
    const outside = await inMode('production', () =>
      ssrPage(new Response('x', { status: 499, statusText: 'pg auth failed' })),
    );
    expect(outside.entry['statusText']).toBe('Error');
    expect(outside.html).not.toContain('pg auth failed');
  });

  it('keeps the message of an unexpected loader error in development, as its loader endpoint answers it', async () => {
    const endpoint = await inMode('development', () => endpointAnswer(new Error('db detail')));
    const page = await inMode('development', () => ssrPage(new Error('db detail')));

    expect(endpoint.status).toBe(500);
    expect((endpoint.body as { error: string }).error).toBe('db detail');
    expect(page.status).toBe(500);
    expect(page.entry).toEqual({ message: 'db detail' });
  });
});

/** Runs `run` with each of `vars` set, `undefined` unsetting it, then restores them. */
async function inEnv<T>(vars: Record<string, string | undefined>, run: () => Promise<T>): Promise<T> {
  const previous = Object.fromEntries(Object.keys(vars).map((name) => [name, process.env[name]]));
  for (const [name, value] of Object.entries(vars)) restoreEnv(name, value);
  try {
    return await run();
  } finally {
    for (const [name, value] of Object.entries(previous)) restoreEnv(name, value);
  }
}

/**
 * What the client loader of a client navigation makes of its loader endpoint's
 * answer, page or layout: the route error response it throws, as React Router
 * keeps it, or what it returns.
 */
async function clientNavigation(base: string, layout: boolean): Promise<unknown> {
  const args = { request: new Request(`${base}/tasks`), params: {}, context: {} };
  const loader = routeLoaderHandler(layout ? 'root-layout' : 'tasks-page');
  try {
    return { returned: await loader(args) };
  } catch (thrown) {
    const { data: thrownData, init } = thrown as { data: unknown; init: { status: number; statusText: string } };
    return { status: init.status, statusText: init.statusText, internal: false, data: thrownData };
  }
}

/** Every throw shape a loader can make that the issue named, with no message to hide. */
const throwShapes: [string, () => unknown][] = [
  ['data() with a status', () => data({ reason: 'taken' }, { status: 409 })],
  ['data() with a text', () => data('no such task', { status: 404 })],
  ['data() with no status', () => data({ reason: 'broken' })],
  ['data() of an Error', () => data(new Error('db secret'), { status: 400 })],
  ['a router error response', () => new ErrorResponse(418, 'brewing', { pot: 'tea' })],
  ['a thrown web Response below 400', () => new Response('still here', { status: 200 })],
  ['a thrown HttpResponse below 400', () => HttpResponse.json({ ok: false }, { status: 202 })],
  ['a thrown 300 with a location', () => new Response(null, { status: 300, headers: { Location: '/elsewhere' } })],
  ['a thrown HttpResponse 300 with a location', () => HttpResponse.redirect('/elsewhere', 300)],
  ['a thrown web Response above 400', () => Response.json({ reason: 'gone' }, { status: 410 })],
  ['an HttpException below 400', () => new HttpException('Moved to db secret', 302)],
  ['an HttpException above 400', () => new NotFoundException({ message: 'no task', table: 'secret_tasks' })],
  ['an unexpected error', () => new Error('db secret')],
];

describe('every loader throw answers the same on both paths', () => {
  specTest(
    'every loader throw answers the same status and data on a full page load and on a client navigation',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'loader-throw-agreement',
      check: 'every-loader-throw-answers-the-same-status-and-data-on-both-paths',
    },
    async () => {
      for (const [shape, build] of throwShapes) {
        const { endpoint, page, layout } = await inMode('production', async () => {
          const fetchEndpoint = await serveLoader(() => {
            throw build();
          });
          const endpoint = await fetchEndpoint();
          const navigation = await clientNavigation(fetchEndpoint.base, false);
          const layout = await clientNavigation(fetchEndpoint.base, true);
          await app?.stop();
          app = undefined;
          return { endpoint: { ...endpoint, navigation }, page: await ssrPage(build()), layout };
        });

        expect([shape, endpoint.status] as unknown[]).toEqual([shape, page.status]);
        expect([shape, endpoint.navigation] as unknown[]).toEqual([shape, page.entry]);
        expect([shape, layout] as unknown[]).toEqual([shape, page.entry]);
        expect([shape, page.html.includes('secret')] as unknown[]).toEqual([shape, false]);
        expect([shape, JSON.stringify(endpoint.body).includes('secret')] as unknown[]).toEqual([shape, false]);
      }
    },
  );

  it('answers a thrown response the same on both paths in development too', async () => {
    const responses = new Set([
      'data() with a status',
      'data() with a text',
      'data() with no status',
      'a router error response',
      'a thrown web Response below 400',
      'a thrown HttpResponse below 400',
      'a thrown 300 with a location',
      'a thrown HttpResponse 300 with a location',
      'a thrown web Response above 400',
      'an HttpException above 400',
    ]);
    for (const [shape, build] of throwShapes.filter(([shape]) => responses.has(shape))) {
      const { endpoint, page } = await inMode('development', async () => {
        const fetchEndpoint = await serveLoader(() => {
          throw build();
        });
        const navigation = await clientNavigation(fetchEndpoint.base, false);
        await app?.stop();
        app = undefined;
        return { endpoint: navigation, page: await ssrPage(build()) };
      });

      expect([shape, endpoint] as unknown[]).toEqual([shape, page.entry]);
    }
  });

  it('marks a thrown response on the endpoint, and no redirect', async () => {
    const fetchEndpoint = await serveLoader(() => {
      throw data({ reason: 'taken' }, { status: 409 });
    });
    const response = await routeResponse(fetchEndpoint.base);
    expect(response.status).toBe(409);
    expect(response.headers.get(LOADER_THROWN_HEADER)).toBe('1');
    expect(await response.json()).toEqual({ reason: 'taken' });
  });

  it('answers a thrown 300 with no onError call, even when onError answers', async () => {
    const seen: unknown[] = [];
    const answer = await endpointAnswer(HttpResponse.redirect('/elsewhere', 300), (error) => {
      seen.push(error);
      return HttpResponse.json({ handled: true }, { status: 500 });
    });

    expect(answer.status).toBe(300);
    expect(seen).toEqual([]);
  });

  it('passes an HttpException below 400 to onError, as an error, and answers a 500', async () => {
    const seen: unknown[] = [];
    const exception = new HttpException('Moved', 302);
    const answer = await inMode('production', () =>
      endpointAnswer(exception, (error) => {
        seen.push(error);
        return undefined;
      }),
    );

    expect(answer).toEqual({ status: 500, body: { error: 'Internal Server Error' } });
    expect(seen).toEqual([exception]);
  });
});

describe('a loader redirect keeps its headers', () => {
  const redirect = () =>
    new Response(null, {
      status: 302,
      headers: [
        ['Location', '/login'],
        ['Set-Cookie', 'session=; Path=/; Max-Age=0'],
        ['Set-Cookie', 'flash=signed-out; Path=/'],
        ['X-Trace', 'trace-7'],
      ],
    });

  it('follows a thrown HttpResponse whose location header is lowercase, on both paths', async () => {
    const lowercase = () =>
      new HttpResponse(undefined, {
        status: 302,
        headers: [
          ['location', '/login'],
          ['set-cookie', 'session=; Path=/; Max-Age=0'],
        ],
      });
    const fetchEndpoint = await serveLoader(() => {
      throw lowercase();
    });
    const response = await routeResponse(fetchEndpoint.base, '.json', { redirect: 'manual' });
    expect(response.status).toBe(204);
    expect(response.headers.get(CLIENT_REDIRECT_HEADER)).toBe('/login');
    expect(response.headers.getSetCookie()).toEqual(['session=; Path=/; Max-Age=0']);

    const ctx = context('http://localhost/tasks');
    const handler = pageRenderer(
      () => [
        {
          path: '/tasks',
          loader: () => {
            throw lowercase();
          },
          element: React.createElement('div'),
        } as never,
      ],
      () => RootHtml,
      () => 'hydrate.js',
      500,
    );
    const sent = ((await runInContext(ctx, async () => await handler(ctx))) as HttpResponse).get();
    expect(sent.status).toBe(302);
    expect(sent.headers.get('Location')).toBe('/login');
    expect(sent.headers.getSetCookie()).toEqual(['session=; Path=/; Max-Age=0']);
  });

  specTest(
    'a thrown redirect keeps every header it carries, Set-Cookie included, on both paths',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'loader-throw-agreement',
      check: 'a-loader-redirect-keeps-its-headers',
    },
    async () => {
      const fetchEndpoint = await serveLoader(() => {
        throw redirect();
      });
      for (const suffix of ['.json', '-layout.json']) {
        const response = await routeResponse(fetchEndpoint.base, suffix);
        expect(response.status).toBe(204);
        expect(response.headers.get(CLIENT_REDIRECT_HEADER)).toBe('/login');
        expect(response.headers.getSetCookie()).toEqual(['session=; Path=/; Max-Age=0', 'flash=signed-out; Path=/']);
        expect(response.headers.get('X-Trace')).toBe('trace-7');
      }

      const ctx = context('http://localhost/tasks');
      const handler = pageRenderer(
        () => [
          {
            path: '/tasks',
            loader: () => {
              throw redirect();
            },
            element: React.createElement('div'),
          } as never,
        ],
        () => RootHtml,
        () => 'hydrate.js',
        500,
      );
      const page = (await runInContext(ctx, async () => await handler(ctx))) as HttpResponse;
      const sent = page.get();
      expect(sent.status).toBe(302);
      expect(sent.headers.get('Location')).toBe('/login');
      expect(sent.headers.getSetCookie()).toEqual(['session=; Path=/; Max-Age=0', 'flash=signed-out; Path=/']);
      expect(sent.headers.get('X-Trace')).toBe('trace-7');
    },
  );
});

describe('one development rule for both paths', () => {
  const hidden: [string, Record<string, string | undefined>][] = [
    ['NODE_ENV=production', { NODE_ENV: 'production', K_SERVICE: undefined, PUTNAMI_DEV_ERRORS: undefined }],
    ['NODE_ENV=prod', { NODE_ENV: 'prod', K_SERVICE: undefined, PUTNAMI_DEV_ERRORS: undefined }],
    ['K_SERVICE and no NODE_ENV', { NODE_ENV: undefined, K_SERVICE: 'tasks', PUTNAMI_DEV_ERRORS: undefined }],
    ['PUTNAMI_DEV_ERRORS=false', { NODE_ENV: 'development', K_SERVICE: undefined, PUTNAMI_DEV_ERRORS: 'false' }],
  ];
  const generic = { statusCode: 500, error: 'Internal Server Error', message: 'Internal Server Error' };

  specTest(
    'a full page load and its loader endpoint hide or expose an unexpected error under one rule',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'loader-throw-agreement',
      check: 'a-full-page-load-and-its-loader-endpoint-share-one-development-rule',
    },
    async () => {
      for (const [environment, vars] of hidden) {
        const { endpoint, page } = await inEnv(vars, async () => {
          const endpoint = await endpointAnswer(new Error('db detail'));
          await app?.stop();
          app = undefined;
          return { endpoint, page: await ssrPage(new Error('db detail')) };
        });

        expect([environment, endpoint] as unknown[]).toEqual([
          environment,
          { status: 500, body: { error: 'Internal Server Error' } },
        ]);
        expect([environment, page.status, page.entry] as unknown[]).toEqual([
          environment,
          500,
          { status: 500, statusText: 'Internal Server Error', internal: false, data: generic },
        ]);
        expect([environment, page.html.includes('db detail')] as unknown[]).toEqual([environment, false]);
        expect([environment, page.html.includes('__putnamiExposeErrors')] as unknown[]).toEqual([environment, false]);
      }

      const exposed = { NODE_ENV: 'development', K_SERVICE: undefined, PUTNAMI_DEV_ERRORS: undefined };
      const { endpoint, page } = await inEnv(exposed, async () => {
        const endpoint = await endpointAnswer(new Error('db detail'));
        await app?.stop();
        app = undefined;
        return { endpoint, page: await ssrPage(new Error('db detail')) };
      });
      expect(endpoint.status).toBe(500);
      expect((endpoint.body as { error: string }).error).toBe('db detail');
      expect(page.status).toBe(500);
      expect(page.entry).toEqual({ message: 'db detail' });
      expect(page.html).toContain('__putnamiExposeErrors');
    },
  );

  it('reads the rule once, when the server and the renderer are built', async () => {
    const exposed = { NODE_ENV: 'development', K_SERVICE: undefined, PUTNAMI_DEV_ERRORS: undefined };
    const { fetchEndpoint, renderer } = await inEnv(exposed, async () => ({
      fetchEndpoint: await serveLoader(() => {
        throw new Error('db detail');
      }),
      renderer: pageRenderer(
        () => [
          {
            path: '/tasks',
            loader: () => {
              throw new Error('db detail');
            },
            element: React.createElement('div'),
            errorElement: React.createElement(ErrorData),
          } as never,
        ],
        () => RootHtml,
        () => 'hydrate.js',
        500,
      ),
    }));

    // Built in development, both keep exposing once the environment changes.
    await inEnv({ PUTNAMI_DEV_ERRORS: 'false' }, async () => {
      const answer = await fetchEndpoint();
      expect((answer.body as { error: string }).error).toBe('db detail');
      const ctx = context('http://localhost/tasks');
      const page = (await runInContext(ctx, async () => await renderer(ctx))) as HttpResponse;
      expect(await page.get().text()).toContain('__putnamiExposeErrors');
    });
  });
});
