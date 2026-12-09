import { beforeAll, describe, expect, it } from 'bun:test';
import { resolve } from 'node:path';
import type { BindingsReport } from '../fixtures/router-bindings/browser';

const packageRoot = resolve(import.meta.dir, '..', '..');
const BROWSER_TIMEOUT_MS = 30_000;

/**
 * The React bindings of the Putnami router in a DOM, in a separate browser
 * process: a page the static provider renders on the server hydrates in place
 * with the browser provider, then links, forms, fetchers, scroll, the head and
 * the navigation events run on the new bindings.
 */
describe('React bindings of the Putnami router in a browser', () => {
  let report: BindingsReport;

  beforeAll(() => {
    const child = Bun.spawnSync({
      cmd: [process.execPath, resolve(packageRoot, 'test/fixtures/router-bindings/browser.tsx')],
      cwd: packageRoot,
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: BROWSER_TIMEOUT_MS,
    });
    if (child.exitCode !== 0) {
      throw new Error(`the browser process failed:\n${child.stderr.toString()}`);
    }
    report = JSON.parse(child.stdout.toString()) as BindingsReport;
  }, BROWSER_TIMEOUT_MS + 5000);

  it('hydrates a server-rendered page in place, without a recoverable error or a loader', () => {
    expect(report.errors).toEqual([]);
    // No mismatch warning either: an attribute mismatch, such as a link's href, is not patched.
    expect(report.hydration).toEqual({ sameMarkup: true, clientLoads: [], text: 'Post 1', warnings: [] });
  });

  it('reads the route, its data and the location through the hooks', () => {
    expect(report.hooks['hydrated']).toEqual({
      params: '1',
      title: 'Post 1',
      match: '1',
      location: '/posts/1',
      document: 'Post 1',
    });
    expect(report.hooks['navigated']).toEqual({
      params: '2',
      match: '2',
      navigation: ['idle', 'idle', 'loading', 'idle'],
    });
    expect(report.hooks['searchParams']).toBe('q=router&sort=new&page=2');
    expect(report.hooks['routeError']).toBe('error 410');
    // A revalidation runs every loader and leaves the navigation idle.
    expect(report.hooks['revalidate']).toEqual({ loads: ['client root', 'client post 1'], navigation: 'idle' });
  });

  it('follows links: a push, a replace that reloads on the current URL, a query and hash change', () => {
    expect(report.link['clickPrevented']).toBe(true);
    expect(report.link['push']).toEqual({ entries: 2, index: 1, loads: ['client post 2'] });
    expect(report.link['sameUrl']).toEqual({ entries: 0, loads: ['client root', 'client post 2'] });
    expect(report.link['query']).toBe('/posts/1?tab=a#comments');
  });

  it('runs a placeholder link handler without navigating, and leaves a modified click to the browser', () => {
    expect(report.link['placeholderPrevented']).toBe(true);
    expect(report.link['placeholder']).toEqual({ clicks: 1, entries: 0 });
    expect(report.link['modifiedPrevented']).toBe(false);
    expect(report.link['middlePrevented']).toBe(false);
  });

  it('keeps the href of a same-origin absolute link, and follows it in the router', () => {
    expect(report.link['absolute']).toBe('http://localhost/posts/3?abs=1');
    expect(report.link['absoluteLocation']).toBe('/posts/3?abs=1');
  });

  it('keeps the callbacks stable, so an effect on them runs once', () => {
    expect(report.hooks['effects']).toEqual({
      runs: { navigate: 1, load: 1, setter: 1 },
      loads: ['client post 9', 'client post 5'],
    });
    expect(report.hooks['subscriptions']).toBe(1);
  });

  it("loads an index route, not its layout, from a fetcher's get form and its `.` load", () => {
    expect(report.form['index']).toEqual({ form: 'page data ?q=x&index=', load: 'page data ?index' });
  });

  it('prefetches the route module and the loader endpoint on intent', () => {
    expect(report.link['intent']).toEqual({ lazy: ['lazy'], prefetched: ['/lazy.json'] });
  });

  it('submits a form and a fetcher form through the route action, with the CSRF header', () => {
    expect(report.form['form']).toEqual({
      post: { csrf: 'token-1', fields: { name: 'Ada', intent: 'save' } },
      loads: ['client root', 'client post 1'],
      location: '/posts/1',
      entries: 0,
    });
  });

  it("resolves a fetcher submission's action from the route, or from the URL with `relative: 'path'`", () => {
    // `../up` from `/posts/2` posts to the route `up`; path-relative, to `/posts/up`, which `posts/:id` takes.
    expect(report.form['routeRelative']).toEqual({ data: 'up', posted: 0 });
    expect(report.form['pathRelative']).toEqual({ data: 'x', posted: 1 });
  });

  it('refuses a form encoded as plain text, and posts nothing', () => {
    // A form's encType, or its submitter's formEncType.
    expect(report.form['plain']).toEqual({
      posted: 0,
      errors: ['Unsupported encType text/plain', 'Unsupported encType text/plain'],
    });
  });

  it('skips the revalidation of a fetcher submission that says defaultShouldRevalidate false', () => {
    expect(report.form['fetcher']).toEqual({
      post: { csrf: 'token-1', fields: { name: 'Grace' } },
      loads: [],
      state: { state: 'idle', data: 'Grace' },
    });
  });

  it('navigates a get form with its fields as the query, and refuses a JSON encoding', () => {
    expect(report.form['get']).toEqual({ search: 'q=router&sort=new', location: '/search?q=router' });
    expect(report.form['json']).toBe('Unsupported encType application/json');
  });

  it('scrolls nowhere on hydration, then to the top, the hash target, nowhere when asked, and back', () => {
    expect(report.scroll).toEqual({
      hydration: [],
      push: [0],
      hash: { into: ['target'], to: [] },
      prevent: [],
      back: [300],
      restoration: 'manual',
      // The layout's restoration and the page's own, which mounted after hydration.
      mountedLater: [0, 0],
    });
  });

  it('keeps the head in step with the mounted routes', () => {
    expect(report.head).toEqual({ post: 'Post 2', layout: 'Acme' });
  });

  it('dispatches one navigation event per route change, none for the hydrated page', () => {
    expect(report.events[0]).toEqual({
      pathname: '/posts/2',
      search: '',
      hash: '',
      route: '/posts/[id]',
      previous: '/posts/1',
    });
    expect(report.events).not.toContainEqual(expect.objectContaining({ previous: undefined }));
  });

  it('dispatches the paths with the basename, as the browser shows them', () => {
    expect(report.basenameEvents).toEqual([
      { pathname: '/fr/posts/2', search: '', hash: '', route: '/posts/[id]', previous: '/fr/posts/1' },
    ]);
  });
});
