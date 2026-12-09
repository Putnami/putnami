import { describe, expect, it } from 'bun:test';
import { createBrowserHistory, createKey, createMemoryHistory } from '../../../src/shared/router/history';
import {
  createPath,
  createSearchParams,
  generatePath,
  joinBasename,
  parsePath,
  resolveTo,
  routePathnames,
  searchParamsOf,
} from '../../../src/shared/router/paths';
import { matchRoutes } from '../../../src/shared/router/route-table';
import type { RouteObject } from '../../../src/shared/router/types';
import { reactRouterAnswers } from '../../utils/react-router-answers';

const asReactRouter = reactRouterAnswers('paths');

describe('paths', () => {
  it('parses and writes paths as React Router does', () => {
    expect(parsePath('/a?b=1#c')).toEqual({ pathname: '/a', search: '?b=1', hash: '#c' });
    expect(parsePath('?b')).toEqual({ search: '?b' });
    expect(parsePath('')).toEqual({});
    expect(createPath({ pathname: '/a', search: 'b=1', hash: 'c' })).toBe('/a?b=1#c');
    expect(createPath({ search: '?', hash: '#' })).toBe('/');
    expect(joinBasename('/app/', '/')).toBe('/app');
    expect(joinBasename('/app', '/x')).toBe('/app/x');
    expect(joinBasename(undefined, '/x')).toBe('/x');
  });

  it('fills a pattern as React Router does', () => {
    const cases: [string, Record<string, string>][] = [
      ['/w/:id', { id: 'a b' }],
      ['/w/:id/files/*', { id: 'x', '*': 'a/b c' }],
      ['/:lang?/about', {}],
      ['/:lang?/about', { lang: 'fr' }],
      ['/docs/*', {}],
      ['/a/b?', {}],
      ['w/:id', { id: 'é' }],
      ['/', {}],
      ['/files/*', { '*': '' }],
      ['/a/*/b', { '*': 'x' }],
      ['/a/:b?/c', {}],
    ];
    for (const [pattern, params] of cases)
      asReactRouter(`generatePath ${pattern} ${JSON.stringify(params)}`, generatePath(pattern, params));
    expect(() => generatePath('/w/:id')).toThrow('Missing ":id" param');
  });

  it('resolves a path against a pathname as React Router does', () => {
    const cases: [string, string][] = [
      ['b', '/a'],
      ['../b', '/a/c'],
      ['../../..', '/a'],
      ['./b/', '/a'],
      ['/x//y', '/a'],
      ['?q=1', '/a'],
      ['#h', '/a/'],
    ];
    for (const [to, from] of cases) asReactRouter(`resolvePath ${to} from ${from}`, resolveTo(to, [from], from));
  });

  it('resolves from the deepest route that adds to the path, `..` leaving one segment', () => {
    const routes: RouteObject[] = [
      { path: '/', children: [{ path: 'w/:id', children: [{ path: 'settings/team' }, { index: true }] }] },
    ];
    const matches = matchRoutes(routes, '/w/1/settings/team') ?? [];
    const pathnames = routePathnames(matches);
    expect(pathnames).toEqual(['/', '/w/1', '/w/1/settings/team']);
    expect(resolveTo('..', pathnames, '/w/1/settings/team').pathname).toBe('/w/1/settings');
    expect(resolveTo('members', pathnames, '/w/1/settings/team').pathname).toBe('/w/1/settings/team/members');
    // An empty target stays on the location, and keeps its trailing slash.
    expect(resolveTo('', pathnames, '/w/1/settings/team/')).toEqual({
      pathname: '/w/1/settings/team/',
      search: '',
      hash: '',
    });
    expect(resolveTo({ search: 'a=1' }, pathnames, '/now')).toEqual({ pathname: '/now', search: '?a=1', hash: '' });
    expect(resolveTo('x/', [], '/').pathname).toBe('/x/');
    // An index route adds nothing to the path: it resolves from its parent.
    const index = matchRoutes(routes, '/w/1') ?? [];
    expect(resolveTo('settings/team', routePathnames(index), '/w/1').pathname).toBe('/w/1/settings/team');
  });

  it('builds search params from every init and keeps defaults the location lacks', () => {
    expect(createSearchParams('a=1&a=2').getAll('a')).toEqual(['1', '2']);
    expect(createSearchParams([['a', '1']]).toString()).toBe('a=1');
    expect(createSearchParams({ a: ['1', '2'], b: '3' }).toString()).toBe('a=1&a=2&b=3');
    expect(createSearchParams(new URLSearchParams('x=1')).get('x')).toBe('1');
    expect(createSearchParams().toString()).toBe('');
    expect(searchParamsOf('?a=1', createSearchParams({ a: '0', b: ['2', '3'] })).toString()).toBe('a=1&b=2&b=3');
    expect(searchParamsOf('?a=1').toString()).toBe('a=1');
  });
});

describe('history', () => {
  it('keeps entries in memory and steps back and forward through listeners', () => {
    const history = createMemoryHistory(['/a', '/b?x=1#h'], { origin: 'https://example.test' });
    expect(history.origin).toBe('https://example.test');
    expect(history.location()).toMatchObject({ pathname: '/b', search: '?x=1', hash: '#h' });
    const seen: string[] = [];
    const stop = history.listen((location) => seen.push(location.pathname));
    history.go(-1);
    expect(history.index).toBe(0);
    history.push({ pathname: '/c', search: '', hash: '', state: { s: 1 }, key: 'k' });
    expect(history.entries.map((e) => e.pathname)).toEqual(['/a', '/c']);
    history.replace({ pathname: '/d', search: '', hash: '', state: null, key: 'k2' });
    history.go(5);
    history.go(-9);
    history.go(-1);
    stop();
    history.go(1);
    expect(seen).toEqual(['/a', '/a']);
    history.assign('/server');
    expect(history.documents).toEqual(['/server']);
    history.scrollTo(40);
    expect(history.scrollY()).toBe(40);
    expect(createMemoryHistory().location().pathname).toBe('/');
    expect(createKey()).not.toBe(createKey());
  });

  it('reads and writes the browser history through the window', () => {
    const calls: unknown[][] = [];
    const listeners = new Map<string, () => void>();
    let entry: unknown = null;
    const w = {
      location: {
        origin: 'https://example.test',
        pathname: '/a',
        search: '?q',
        hash: '#h',
        assign: (href: string) => calls.push(['assign', href]),
      },
      history: {
        get state() {
          return entry;
        },
        replaceState: (state: unknown, _: string, href?: string) => {
          entry = state;
          calls.push(['replace', href]);
        },
        pushState: (state: unknown, _: string, href: string) => {
          entry = state;
          calls.push(['push', href]);
        },
        go: (delta: number) => calls.push(['go', delta]),
      },
      addEventListener: (name: string, fn: () => void) => listeners.set(name, fn),
      removeEventListener: (name: string) => listeners.delete(name),
      scrollY: 12,
    } as unknown as Window;
    const history = createBrowserHistory(w);
    const first = history.location();
    expect(first).toMatchObject({ pathname: '/a', search: '?q', hash: '#h', state: null });
    // The page load's entry got a key, which a second read keeps.
    expect(history.location().key).toBe(first.key);
    history.push({ pathname: '/b', search: '', hash: '#x', state: { s: 1 }, key: 'k' });
    expect(entry).toEqual({ usr: { s: 1 }, key: 'k' });
    history.replace({ pathname: '/c', search: '?y', hash: '', state: null, key: 'k2' });
    history.go(-1);
    history.assign('/doc');
    const popped: string[] = [];
    const stop = history.listen((location) => popped.push(location.key));
    listeners.get('popstate')?.();
    stop();
    expect(listeners.has('popstate')).toBe(false);
    expect(popped).toEqual(['k2']);
    expect(history.scrollY()).toBe(12);
    expect(calls.slice(1)).toEqual([
      ['push', '/b#x'],
      ['replace', '/c?y'],
      ['go', -1],
      ['assign', '/doc'],
    ]);
  });
});
