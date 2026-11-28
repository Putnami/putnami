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
import { useRouteError, type RouteObject } from 'react-router';
import { buildHttpContext } from '../../../application/src/http/http-context.builder';
import { runInContext } from '../../../runtime/src/context/context.utils';
import RootHtml from '../../src/ssr/default.html';
import { LOADER_REQUEST_HEADER } from '../../src/shared/client-redirect';
import { loaderErrorData } from '../../src/ssr/loader-exceptions';
import { pageRenderer } from '../../src/ssr/page.renderer';
import { registerRouteLoader } from '../../src/ssr/route-registration.utils';

let app: Application | undefined;

afterEach(async () => {
  await app?.stop();
  app = undefined;
});

/**
 * Serves one loader's JSON endpoints, page and layout, through a real `http()`
 * server, and returns a fetch of the endpoint as the client loader sends it.
 */
async function serveLoader(
  handler: (ctx: HttpRequestContext) => unknown,
  opts: { middleware?: HttpMiddleware[]; onError?: ErrorHandler } = {},
) {
  const plugin = http({ port: 0, onError: opts.onError });
  const loaderModule = { default: { handler } };
  for (const suffix of ['.json', '-layout.json']) {
    registerRouteLoader({
      httpPlugin: plugin,
      cache: { loadModule: async () => loaderModule } as never,
      route: '/tasks',
      httpRoute: '/tasks',
      node: {} as RouteObject,
      loader: loaderModule as never,
      isLazy: false,
      cacheKeyPrefix: 'loader',
      suffix,
      middleware: opts.middleware,
    });
  }
  app = application().use(plugin);
  await app.start();
  const base = `http://localhost:${plugin.getServer()?.port}`;
  return async (suffix = '.json') => {
    const response = await fetch(`${base}/tasks${suffix}`, {
      headers: { Accept: 'application/json', [LOADER_REQUEST_HEADER]: '1' },
    });
    const text = await response.text();
    let body: unknown = text;
    try {
      body = JSON.parse(text);
    } catch {
      // A text body stays text.
    }
    return { status: response.status, body };
  };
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
