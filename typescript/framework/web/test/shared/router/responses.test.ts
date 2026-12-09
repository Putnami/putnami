import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { deserializeErrors, serializeErrors } from '../../../src/shared/router/hydration';
import {
  data,
  ErrorResponse,
  isRedirectResponse,
  isRouteErrorResponse,
  RELOAD_DOCUMENT_HEADER,
  redirect,
  redirectDocument,
  settle,
} from '../../../src/shared/router/responses';
import { boundaryOf, isHashChangeOnly, targetMatchOf } from '../../../src/shared/router/route-loading';
import { matchRoutes } from '../../../src/shared/router/route-table';
import type { Location, RouteObject } from '../../../src/shared/router/types';

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

describe('responses', () => {
  it('reads what a loader returns as data, with its status and headers', async () => {
    expect(await settle(() => 1)).toEqual({ kind: 'data', value: 1 });
    expect(await settle(async () => data({ a: 1 }, { status: 201, headers: { 'X-A': '1' } }))).toMatchObject({
      kind: 'data',
      value: { a: 1 },
      status: 201,
    });
    // A returned response is data whatever its status, as React Router reads it.
    expect(await settle(() => json({ e: 1 }, 404))).toMatchObject({ kind: 'data', value: { e: 1 }, status: 404 });
    expect(await settle(() => new Response('text'))).toMatchObject({ kind: 'data', value: 'text' });
    expect(await settle(() => new Response(null, { headers: { 'Content-Type': 'application/json' } }))).toMatchObject({
      value: null,
    });
  });

  it('reads what a loader throws as a route error response or an error', async () => {
    expect(await settle(() => Promise.reject(json({ e: 1 }, 403)))).toEqual({
      kind: 'error',
      value: new ErrorResponse(403, '', { e: 1 }),
      status: 403,
      headers: expect.any(Headers),
    });
    const thrownData = await settle(() => {
      throw data('gone', { status: 410, statusText: 'Gone' });
    });
    expect(thrownData).toMatchObject({ kind: 'error', value: new ErrorResponse(410, 'Gone', 'gone') });
    expect(thrownData).not.toHaveProperty('status');
    const defaultStatus = await settle(() => {
      throw data('x');
    });
    expect(defaultStatus).toMatchObject({ value: new ErrorResponse(500, 'Internal Server Error', 'x') });
    const wrapped = new Error('inner');
    expect(
      await settle(() => {
        throw data(wrapped, 422);
      }),
    ).toMatchObject({ kind: 'error', value: wrapped, status: 422 });
    const error = new Error('boom');
    expect(
      await settle(() => {
        throw error;
      }),
    ).toEqual({ kind: 'error', value: error, status: undefined });
    const response = new ErrorResponse(404, 'Not Found');
    expect(
      await settle(() => {
        throw response;
      }),
    ).toMatchObject({ status: 404 });
    const unreadable = new Response('{', { headers: { 'Content-Type': 'application/json' } });
    expect((await settle(() => unreadable)).kind).toBe('error');
  });

  it('follows a redirect returned or thrown, and tells a document redirect', async () => {
    const returned = await settle(() => redirect('/a', 301));
    expect(returned.kind).toBe('redirect');
    const thrown = await settle(() => {
      throw redirect('/b', { headers: { 'Set-Cookie': 'a=1' } });
    });
    expect(thrown.kind === 'redirect' && thrown.response.headers.get('Set-Cookie')).toBe('a=1');
    expect(thrown.kind === 'redirect' && thrown.response.status).toBe(302);
    expect(redirectDocument('/c').headers.get(RELOAD_DOCUMENT_HEADER)).toBe('true');
    expect(isRedirectResponse(new Response(null, { status: 304, headers: { Location: '/a' } }))).toBe(false);
    expect(isRedirectResponse(new Response(null, { status: 302 }))).toBe(false);
  });

  it('tells a route error response by its shape, as the hydration payload carries it', () => {
    expect(isRouteErrorResponse(new ErrorResponse(404))).toBe(true);
    expect(isRouteErrorResponse({ status: 404, statusText: '', internal: false, data: null })).toBe(true);
    expect(isRouteErrorResponse({ status: 404 })).toBe(false);
    expect(isRouteErrorResponse(null)).toBe(false);
  });
});

describe('hydration payload errors', () => {
  it('writes an error as its message and status and reads it back as an error without a stack', () => {
    const errors = {
      a: Object.assign(new Error('boom'), { status: 503 }),
      b: new ErrorResponse(404, 'Not Found', { x: 1 }),
      c: new Error('plain'),
    };
    const written = serializeErrors(errors);
    expect(JSON.parse(JSON.stringify(written))).toEqual({
      a: { message: 'boom', status: 503 },
      b: { status: 404, statusText: 'Not Found', data: { x: 1 }, internal: false },
      c: { message: 'plain' },
    });
    const read = deserializeErrors(JSON.parse(JSON.stringify(written)));
    expect(read?.['a']).toBeInstanceOf(Error);
    expect(read?.['a']).toMatchObject({ message: 'boom', status: 503, stack: '' });
    expect(read?.['c']).not.toHaveProperty('status');
    expect(isRouteErrorResponse(read?.['b'])).toBe(true);
    expect(serializeErrors(null)).toBeNull();
    expect(deserializeErrors(undefined)).toBeNull();
  });
});

describe('route loading', () => {
  const routes: RouteObject[] = [
    {
      id: 'root',
      path: '/',
      children: [
        {
          id: 'w-layout',
          path: 'w',
          children: [{ id: 'w-index', index: true, action: () => 'index action', loader: () => 'index loader' }],
        },
        { id: 'x-layout', path: 'x', action: () => 'x', children: [{ id: 'x-index', index: true, action: () => 'i' }] },
      ],
    },
  ];

  specTest(
    'sends a submission to a layout address to its index action, and `?index` to the index route',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'route-graph',
      check: 'a-post-to-a-layout-address-reaches-its-index-page-action',
    },
    () => {
      const w = matchRoutes(routes, '/w') ?? [];
      expect(targetMatchOf(w, '', 'action').route.id).toBe('w-index');
      expect(targetMatchOf(w, '?index', 'loader').route.id).toBe('w-index');
      const x = matchRoutes(routes, '/x') ?? [];
      expect(targetMatchOf(x, '', 'action').route.id).toBe('x-layout');
      expect(targetMatchOf(x, '?index', 'action').route.id).toBe('x-index');
      expect(targetMatchOf(x, '?index=1', 'action').route.id).toBe('x-layout');
    },
  );

  it('finds the root as the boundary when no route renders errors', () => {
    expect(boundaryOf(matchRoutes(routes, '/w') ?? [], 2)).toBe(0);
  });

  it('tells a fragment-only step as React Router does', () => {
    const at = (pathname: string, hash: string, search = ''): Location => ({
      pathname,
      search,
      hash,
      state: null,
      key: '',
    });
    expect(isHashChangeOnly(at('/a', ''), at('/a', '#x'))).toBe(true);
    expect(isHashChangeOnly(at('/a', '#x'), at('/a', '#y'))).toBe(true);
    expect(isHashChangeOnly(at('/a', '#x'), at('/a', ''))).toBe(false);
    expect(isHashChangeOnly(at('/a', ''), at('/a', ''))).toBe(false);
    expect(isHashChangeOnly(at('/a', ''), at('/a', '#x', '?q'))).toBe(false);
  });
});
