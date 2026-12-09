import React from 'react';
import { useLocation, useRevalidator } from '../../../src/client/bindings/hooks';
import { Link } from '../../../src/client/bindings/link';
import { Outlet } from '../../../src/client/bindings/provider';
import { createPath } from '../../../src/shared/router/paths';
import type { RouteObject } from '../../../src/shared/router.types';

// The page of the Chromium fragment-navigation fixture, which the test renders
// on the server and the page hydrates: a layout and a page whose section sits
// far below the top, so the browser scrolls to reach it.

const testId = (id: string) => ({ 'data-testid': id });
const Layout = () => React.createElement('div', { id: 'layout' }, React.createElement(Outlet));
function Page() {
  const revalidator = useRevalidator();
  return React.createElement(
    'main',
    null,
    React.createElement('output', { 'data-testid': 'rendered' }, createPath(useLocation())),
    React.createElement('a', { 'data-testid': 'fragment', href: '#section' }, 'Section'),
    React.createElement(Link, { ...testId('page'), to: '/page' }, 'Page'),
    React.createElement(Link, { ...testId('query'), to: '?tab=2' }, 'Tab'),
    React.createElement(
      'button',
      { 'data-testid': 'revalidate', type: 'button', onClick: () => revalidator.revalidate() },
      'Reload',
    ),
    React.createElement('p', { id: 'section', style: { marginTop: '1500px', marginBottom: '3000px' } }, 'Section'),
  );
}

/** The routes, each loader answering what `load` answers for its route id. */
export function fragmentRoutes(load: (id: string) => unknown): RouteObject[] {
  return [
    {
      path: '/',
      id: 'layout',
      loader: () => load('layout'),
      Component: Layout,
      children: [{ path: 'page', id: 'page', loader: () => load('page'), Component: Page }],
    },
  ];
}
