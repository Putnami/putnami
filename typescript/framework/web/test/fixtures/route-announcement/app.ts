import React from 'react';
import { Title } from '../../../src/client/document/title';
import { ErrorBoundary } from '../../../src/client/error/error-boundary';
import { Form, useFetcher } from '../../../src/client/bindings/form';
import { useRevalidator } from '../../../src/client/bindings/hooks';
import { Link } from '../../../src/client/bindings/link';
import { Outlet } from '../../../src/client/bindings/provider';
import type { RouteObject } from '../../../src/shared/router.types';

// The application of the route-announcement fixture, rendered by the server
// and hydrated by the page: a layout whose heading and links stay, and pages
// with and without a title, a heading and a main landmark.

const h = React.createElement;
const testId = (id: string) => ({ 'data-testid': id });

const link = (id: string, to: string, props: { preventScrollReset?: boolean } = {}) =>
  h(Link, { ...testId(id), key: id, to, ...props }, id);

function Layout() {
  const revalidator = useRevalidator();
  const fetcher = useFetcher();
  return h(
    'div',
    null,
    h('h1', { id: 'site' }, 'The site'),
    h(
      'nav',
      null,
      ...[
        'a',
        'b',
        'untitled',
        'same',
        'bare',
        'autofocus',
        'effect',
        'broken',
        'throws',
        'late',
        'late-left',
        'late-moved',
        'hidden',
      ].map((name) => link(name, `/${name}`)),
      link('plain', '/plain/été'),
      link('missing', '/missing/page'),
      link('part', '/b#part'),
      link('keep', '/b', { preventScrollReset: true }),
      link('query', '?tab=2'),
      link('fragment-link', '#main-b'),
      h('a', { ...testId('fragment'), href: '#part' }, 'fragment'),
      h('button', { ...testId('revalidate'), type: 'button', onClick: () => revalidator.revalidate() }, 'Reload'),
      h(
        'button',
        {
          ...testId('fetcher'),
          type: 'button',
          onClick: () => fetcher.submit({}, { method: 'post', action: '/save' }),
        },
        'Save',
      ),
    ),
    h('output', testId('fetched'), JSON.stringify(fetcher.data ?? null)),
    h(Outlet),
  );
}

const page = (name: string, title: string | undefined, ...children: React.ReactNode[]) =>
  function Page() {
    return h(
      'main',
      { id: `main-${name}` },
      title && h(Title, null, title),
      ...children,
      h('output', testId('rendered'), name),
    );
  };

function FocusInEffect() {
  const ref = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => ref.current?.focus(), []);
  return h('main', null, h('h1', null, 'Search'), h('input', { id: 'search', ref }), rendered('effect'));
}

/** Shows the content of the late page of that name, which suspends until then. */
export const showLate: Record<string, () => void> = {};

/** A page whose title and heading come with a component that loads after the navigation. */
function latePage(name: string): RouteObject {
  const loaded = new Promise<{ default: React.ComponentType }>((resolve) => {
    showLate[name] = () =>
      resolve({
        default: () => h(React.Fragment, null, h(Title, null, 'Late page'), heading('Late heading'), rendered(name)),
      });
  });
  const Content = React.lazy(() => loaded);
  return {
    path: name,
    id: name,
    Component: () => h('main', { id: 'main-late' }, h(React.Suspense, { fallback: rendered('loading') }, h(Content))),
  };
}

const rendered = (name: string) => h('output', testId('rendered'), name);
const heading = (text: string) => h('h1', null, text);

/** The routes; `load` records each loader the router runs. */
export function announcedRoutes(load: (id: string) => unknown = () => null): RouteObject[] {
  const saved = { action: () => ({ saved: true }) };
  const toB = () => new Response(null, { status: 302, headers: { Location: '/b' } });
  return [
    {
      path: '/',
      id: 'layout',
      loader: () => load('layout'),
      Component: Layout,
      ErrorBoundary,
      children: [
        {
          path: 'a',
          id: 'a',
          Component: page(
            'a',
            'Page A',
            heading('Heading A'),
            link('inside', '/b', { preventScrollReset: true }),
            h(Form, { method: 'post', action: '/redirect' }, h('button', testId('submit'), 'Send')),
          ),
        },
        { path: 'b', id: 'b', Component: page('b', 'Page B', heading('Heading B'), h('p', { id: 'part' }, 'Part')) },
        { path: 'untitled', id: 'untitled', Component: page('untitled', undefined, heading('No title')) },
        { path: 'bare', id: 'bare', Component: page('bare', undefined, h('h2', null, 'A section')) },
        { path: 'same', id: 'same', Component: page('same', undefined, heading('No title')) },
        latePage('late'),
        latePage('late-left'),
        latePage('late-moved'),
        {
          path: 'hidden',
          id: 'hidden',
          Component: page('hidden', undefined, h('h1', { style: { display: 'none' } }, 'Unseen'), heading('Seen')),
        },
        {
          path: 'throws',
          id: 'throws',
          Component: () => {
            throw new Error('broken while it renders');
          },
          ErrorBoundary,
        },
        { path: 'plain/:name', id: 'plain', Component: () => h('div', null, rendered('plain')) },
        {
          path: 'autofocus',
          id: 'autofocus',
          Component: page('autofocus', 'Sign in', heading('Sign in'), h('input', { id: 'email', autoFocus: true })),
        },
        { path: 'effect', id: 'effect', Component: FocusInEffect },
        {
          path: 'broken',
          id: 'broken',
          loader: () => {
            throw new Error('broken');
          },
          Component: page('broken', 'Never shown', heading('Never shown')),
          ErrorBoundary,
        },
        { path: 'save', id: 'save', ...saved, Component: page('save', 'Saved') },
        { path: 'redirect', id: 'redirect', action: toB, Component: page('redirect', 'Redirected') },
      ],
    },
  ];
}
