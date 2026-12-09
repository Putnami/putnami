import { describe, expect, it } from 'bun:test';
import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import NotFoundHtml from '../../src/ssr/not-found.html';

let routeError: unknown = new Error('boom');

const { RouteContext, RouterStateContext } = await import('../../src/client/bindings/contexts');

/** Renders `element` inside a route boundary that holds `routeError`, as the router renders an error element. */
function renderWithError(element: React.ReactElement): string {
  return renderToStaticMarkup(
    React.createElement(
      RouterStateContext.Provider,
      { value: { errors: null } as never },
      React.createElement(RouteContext.Provider, { value: { matches: [], outlet: null, error: routeError } }, element),
    ),
  );
}

const { ErrorBoundary } = await import('../../src/client/error/error-boundary');
const { NotFoundErrorBoundary: ClientNotFoundErrorBoundary } = await import(
  '../../src/client/error/not-found-error-boundary'
);
const clientErrorExports = await import('../../src/client/error');

describe('error boundaries', () => {
  it('re-exports client error boundaries', () => {
    expect(clientErrorExports.ErrorBoundary).toBe(ErrorBoundary);
    expect(clientErrorExports.NotFoundErrorBoundary).toBe(ClientNotFoundErrorBoundary);
  });

  it('renders the client error boundary with the current route error', () => {
    routeError = Object.assign(new Error('client boom'), { stack: 'client stack' });

    const html = renderWithError(React.createElement(ErrorBoundary));

    expect(html).toContain('Oups, we met an issue!');
    expect(html).toContain('client boom');
    expect(html).toContain('client stack');
  });

  it('renders the message of a hydrated error, which is no longer an Error', () => {
    routeError = { message: 'db down' };

    const html = renderWithError(React.createElement(ErrorBoundary));

    expect(html).toContain('db down');
    expect(html).not.toContain('[object Object]');
  });

  it('renders the status and message of a route error response', () => {
    routeError = { status: 403, statusText: 'Forbidden', internal: false, data: { message: 'not an admin' } };

    const html = renderWithError(React.createElement(ErrorBoundary));

    expect(html).toContain('403 Forbidden: not an admin');
  });

  it('renders the client not-found boundary for 404 route errors', () => {
    routeError = { status: 404, statusText: 'Not Found', internal: false, data: null };

    const clientHtml = renderWithError(
      React.createElement(ClientNotFoundErrorBoundary, {
        notFoundElement: React.createElement('p', null, 'Client 404'),
      }),
    );

    expect(clientHtml).toContain('Client 404');
  });

  it('falls back to error UIs when the route error is not a 404', () => {
    routeError = Object.assign(new Error('fallback boom'), { stack: 'fallback stack' });

    const clientHtml = renderWithError(
      React.createElement(ClientNotFoundErrorBoundary, {
        notFoundElement: React.createElement('p', null, 'unused'),
      }),
    );
    const fallbackHtml = renderWithError(
      React.createElement(ClientNotFoundErrorBoundary, {
        notFoundElement: React.createElement('p', null, 'unused'),
        fallbackErrorElement: React.createElement('p', null, 'Client fallback'),
      }),
    );

    expect(clientHtml).toContain('fallback boom');
    expect(fallbackHtml).toContain('Client fallback');
  });

  it('hides stack trace and error message in production mode', () => {
    const originalEnv = process.env.NODE_ENV;
    process.env.NODE_ENV = 'production';
    try {
      routeError = Object.assign(new Error('secret details'), { stack: 'secret stack' });

      const html = renderWithError(React.createElement(ErrorBoundary));

      expect(html).toContain('An unexpected error occurred');
      expect(html).not.toContain('secret details');
      expect(html).not.toContain('secret stack');
    } finally {
      if (originalEnv === undefined) {
        delete process.env.NODE_ENV;
      } else {
        process.env.NODE_ENV = originalEnv;
      }
    }
  });

  it('renders the SSR not-found document shell', () => {
    const html = renderWithError(React.createElement(NotFoundHtml));

    expect(html).toContain('404 - page not found');
  });
});
