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
    return { status: response.status, body: (await response.json()) as unknown };
  };
}

/** What the loader endpoint answers on a client navigation when the loader throws `exception`. */
async function endpointAnswer(exception: unknown) {
  const fetchEndpoint = await serveLoader(() => {
    throw exception;
  });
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
  return JSON.parse(rendered.replaceAll('&quot;', '"').replaceAll('&#x27;', "'").replaceAll('&amp;', '&'));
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
