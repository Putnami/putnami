import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { Link } from '../../src/client/components';

/**
 * A Link outside a router. Inside one, the browser fixture of the React
 * bindings follows its clicks and prefetches (`router-bindings.runtime.test.ts`),
 * and the link navigation fixture checks what the router did for each click.
 */
describe('Link outside a router', () => {
  it('keeps its display name for debugging', () => {
    expect(Link.displayName).toBe('Link');
  });

  specTest(
    'renders a plain anchor outside a router',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'link-navigation',
      check: 'a-link-outside-a-router-renders-a-plain-anchor',
    },
    () => {
      const string = renderToStaticMarkup(
        React.createElement(Link, { to: '/tasks?page=2', className: 'nav', replace: true, prefetch: 'intent' }, 'Next'),
      );
      const object = renderToStaticMarkup(
        React.createElement(Link, { to: { pathname: '/tasks', search: '?page=3', hash: '#top' } }, 'Top'),
      );

      expect(string).toBe('<a class="nav" href="/tasks?page=2">Next</a>');
      expect(object).toBe('<a href="/tasks?page=3#top">Top</a>');
    },
  );
});
