import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { application, HttpPlugin, type HttpRequestContext } from '@putnami/application';
import { useContext } from '@putnami/runtime';
import { resolve } from 'node:path';
import { layout } from '../../src/ssr/layout';
import { loader } from '../../src/ssr/loader';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import type { RouteDataAnswer } from '../../src/ssr/route-data';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const feature = 'typescript/web-application-delivery';
const requirement = 'layout-loader-endpoint';

/**
 * One request to a page's route data endpoint answers the data of every route
 * it names, each loader run under its route's own middleware, with the params
 * the server render gives it.
 */
describe('route data endpoint', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  const workspaceRoot = resolve(packageRoot, '..', '..', '..');

  type Call = { route: string; params: Record<string, string> };
  let calls: Call[];
  let stop: () => Promise<void>;
  let origin: string;

  beforeEach(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = workspaceRoot;
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    process.env['PWD'] = packageRoot;
    calls = [];

    const recordingLoader = (route: string) => ({
      loader: loader((ctx) => {
        const params = { ...(ctx.params ?? {}) };
        calls.push({ route, params });
        return { route, params };
      }),
    });
    // The roles of the request's user, from a header: no header, no user.
    const rootPlugin = new HttpPlugin({ port: 0, secure: false });
    rootPlugin.use(async (ctx, next) => {
      const roles = ctx.headers.get('X-Test-Roles');
      if (roles !== null) ctx.user = { sub: 'u1', roles: roles ? roles.split(',') : [] } as never;
      return next();
    });
    const admins = (user: { roles?: string[] }) => Boolean(user.roles?.includes('admin'));

    const reactApp = new ReactApplication(createMockReactConfig(), new HttpPlugin());
    reactApp.reactLayout('/', { layout: { default: () => null }, loader: recordingLoader('root') });
    reactApp.reactLayout('/w/:workspace', { layout: { default: () => null }, loader: recordingLoader('workspace') });
    reactApp.reactLayout('/w/:workspace/p/:project', {
      layout: { default: () => null },
      loader: recordingLoader('project'),
    });
    reactApp.reactPage('/w/:workspace/settings', { page: { default: () => 'settings' } });
    reactApp.reactPage('/w/:workspace/p/:project/runs', {
      page: { default: () => 'runs' },
      loader: recordingLoader('runs'),
    });
    reactApp.reactLayout('/admin', {
      layout: {
        default: layout()
          .secure(admins)
          .render(() => null),
      },
      loader: recordingLoader('admin'),
    });
    reactApp.reactPage('/admin/users', { page: { default: () => 'users' }, loader: recordingLoader('users') });
    reactApp.reactPage('/billing', {
      page: {
        default: page()
          .secure(admins)
          .render(() => 'billing'),
      },
      loader: recordingLoader('billing'),
    });
    reactApp.reactPage('/v@2', { page: { default: () => 'v2' }, loader: recordingLoader('v@2') });
    // A layout middleware that sets the user: its routes read it on their context and through useContext().
    reactApp.reactLayout('/me', {
      layout: {
        default: layout()
          .use(async (ctx, next) => {
            ctx.user = { sub: 'layout-user' } as never;
            return next();
          })
          .render(() => null),
      },
    });
    reactApp.reactPage('/me/who', {
      page: { default: () => 'who' },
      loader: {
        loader: loader((ctx) => ({
          param: (ctx.user as { sub?: string } | undefined)?.sub,
          context: (useContext<HttpRequestContext>().user as { sub?: string } | undefined)?.sub,
        })),
      },
    });
    reactApp.reactPage('/blog', { page: { default: () => 'blog' }, loader: recordingLoader('blog') });
    reactApp.reactPage('/blog/[slug]', { page: { default: () => 'post' }, loader: recordingLoader('post') });
    reactApp.reactPage('/boom', {
      page: { default: () => 'boom' },
      loader: {
        loader: loader(() => {
          throw new Error('db down');
        }),
      },
    });
    // A layout whose middleware makes its own answer public: the data answer stays private.
    reactApp.reactLayout('/pub', {
      layout: {
        default: layout()
          .use(async (_ctx, next) => (await next())?.setHeader('Cache-Control', 'public, max-age=60'))
          .render(() => null),
      },
      loader: recordingLoader('pub'),
    });
    reactApp.reactPage('/pub/page', { page: { default: () => 'pub page' } });
    reactApp.reactNotFound('/', { notFound: { default: () => 'root not found' } as never });
    reactApp.reactNotFound('/admin', { notFound: { default: () => 'not found' } as never });
    rootPlugin.merge(reactApp.getHttpPlugin());

    const app = application().use(rootPlugin);
    await app.start();
    origin = `http://localhost:${rootPlugin.getServer()?.port}`;
    stop = () => app.stop();
  });

  afterEach(async () => {
    await stop();
  });

  /** The answers of one route data request for `path`, naming `routes`, by route id. */
  const routeData = async (path: string, routes?: string[], roles?: string, status = 200) => {
    const headers: Record<string, string> = { Accept: 'application/json' };
    // Without routes, the request names none, as a plain fetch of the URL does.
    if (routes) headers['X-Putnami-Loader'] = routes.map(encodeURIComponent).join(',');
    if (roles !== undefined) headers['X-Test-Roles'] = roles;
    const response = await fetch(`${origin}${path}`, { headers });
    expect(response.status).toBe(status);
    expect(response.headers.get('Vary')).toContain('X-Putnami-Loader');
    expect(response.headers.get('Cache-Control')).toBe('private, no-store');
    expect(response.headers.get('X-Putnami-Route-Data')).toBe('1');
    const answers = (await response.json()) as Record<string, RouteDataAnswer>;
    return Object.fromEntries(
      Object.entries(answers).map(([id, answer]) => [
        id,
        { status: answer.status, body: answer.body === undefined ? undefined : JSON.parse(answer.body) },
      ]),
    );
  };

  const renderedParams = async (path: string, route: string, roles?: string) => {
    calls = [];
    const headers: Record<string, string> = { Accept: 'text/html' };
    if (roles !== undefined) headers['X-Test-Roles'] = roles;
    const response = await fetch(`${origin}${path}`, { headers });
    expect(response.status).toBe(path.includes('nowhere') ? 404 : 200);
    await response.text();
    return calls.find((call) => call.route === route)?.params;
  };

  specTest(
    'answers every matched route of a navigation under two layouts in one request',
    { feature, requirement, check: 'a-navigation-under-two-layouts-sends-one-data-request' },
    async () => {
      const answers = await routeData('/w/acme/p/web/runs.data');

      const params = { workspace: 'acme', project: 'web' };
      expect(answers).toEqual({
        'root-layout': { status: 200, body: { route: 'root', params } },
        'root-w-workspace-layout': { status: 200, body: { route: 'workspace', params } },
        'root-w-workspace-p-project-layout': { status: 200, body: { route: 'project', params } },
        'root-w-workspace-p-project-runs-page': { status: 200, body: { route: 'runs', params } },
      });
      expect(await renderedParams('/w/acme/p/web/runs', 'project')).toEqual(params);
      expect(await renderedParams('/w/acme/p/web/runs', 'workspace')).toEqual(params);
    },
  );

  it('runs the loaders of the routes the request names alone', async () => {
    calls = [];
    const answers = await routeData('/w/acme/p/web/runs.data', ['root-w-workspace-p-project-runs-page']);

    expect(Object.keys(answers)).toEqual(['root-w-workspace-p-project-runs-page']);
    expect(calls.map((call) => call.route)).toEqual(['runs']);
  });

  it('answers the layouts of a page without a loader, with the params the render gives them', async () => {
    const answers = await routeData('/w/a%20b/settings.data', ['root-w-workspace-layout']);

    expect(answers).toEqual({
      'root-w-workspace-layout': { status: 200, body: { route: 'workspace', params: { workspace: 'a b' } } },
    });
    expect(await renderedParams('/w/a%20b/settings', 'workspace')).toEqual({ workspace: 'a b' });
  });

  it('keeps a value that contains a hyphen whole', async () => {
    const answers = await routeData('/w/team-a/settings.data', ['root-w-workspace-layout']);

    expect(answers['root-w-workspace-layout']?.body).toEqual({ route: 'workspace', params: { workspace: 'team-a' } });
  });

  it('answers no route the path does not match, even when the request names it', async () => {
    calls = [];
    const answers = await routeData('/w/acme/settings.data', ['root-admin-layout', 'root-w-workspace-layout']);

    expect(Object.keys(answers)).toEqual(['root-w-workspace-layout']);
    expect(calls.map((call) => call.route)).toEqual(['workspace']);
  });

  specTest(
    "refuses a layout's routes for an unauthorized user, without running their loaders",
    { feature, requirement, check: 'a-layout-secure-refuses-the-data-request-of-an-unauthorized-user' },
    async () => {
      for (const roles of [undefined, 'viewer']) {
        calls = [];
        const answers = await routeData('/admin/users.data', undefined, roles);

        const status = roles === undefined ? 401 : 403;
        expect(answers['root-admin-layout']?.status).toBe(status);
        expect(answers['root-admin-users-page']?.status).toBe(status);
        expect(answers['root-admin-layout']?.body).not.toHaveProperty('route');
        expect(answers['root-admin-users-page']?.body).not.toHaveProperty('route');
        expect(answers['root-layout']).toEqual({ status: 200, body: { route: 'root', params: {} } });
        expect(calls.map((call) => call.route)).toEqual(['root']);
      }

      const allowed = await routeData('/admin/users.data', undefined, 'admin');
      expect(allowed['root-admin-layout']).toEqual({ status: 200, body: { route: 'admin', params: {} } });
      expect(allowed['root-admin-users-page']).toEqual({ status: 200, body: { route: 'users', params: {} } });
    },
  );

  specTest(
    "refuses a page its own middleware refuses, and still answers its layouts' data",
    { feature, requirement, check: 'a-refused-route-gets-no-data-and-the-others-get-theirs' },
    async () => {
      calls = [];
      const answers = await routeData('/billing.data');

      expect(answers['root-billing-page']?.status).toBe(401);
      expect(answers['root-billing-page']?.body).not.toHaveProperty('route');
      expect(answers['root-layout']).toEqual({ status: 200, body: { route: 'root', params: {} } });
      expect(calls.map((call) => call.route)).toEqual(['root']);
    },
  );

  it('answers the routes under a URL no page matches, through its not-found catch-all', async () => {
    const answers = await routeData('/admin/nowhere.data', ['root-layout', 'root-admin-layout'], 'admin');

    // Each route reads the params of its own match of the page's path, never the suffix.
    const params = { '*': 'nowhere' };
    expect(answers).toEqual({
      'root-layout': { status: 200, body: { route: 'root', params } },
      'root-admin-layout': { status: 200, body: { route: 'admin', params } },
    });
    const refused = await routeData('/admin/nowhere.data', ['root-admin-layout']);
    expect(refused['root-admin-layout']?.status).toBe(401);
  });

  it('answers a route whose id holds an @ by that id', async () => {
    const answers = await routeData(`/v@2.data`, ['root-v@2-page']);

    expect(answers['root-v@2-page']).toEqual({ status: 200, body: { route: 'v@2', params: {} } });
  });

  it('runs each route in a context of its own, which useContext() reads', async () => {
    const answers = await routeData('/me/who.data', ['root-me-who-page']);

    expect(answers['root-me-who-page']?.body).toEqual({ param: 'layout-user', context: 'layout-user' });
  });

  it('answers private, no-store whatever a route makes of its own answer', async () => {
    const answers = await routeData('/pub/page.data', ['root-pub-layout']);

    expect(answers['root-pub-layout']?.status).toBe(200);
  });

  it('answers a .data path without the loader header, under a catch-all too', async () => {
    const answers = await routeData('/admin/x/y.data', undefined, 'admin');

    expect(answers['root-admin-layout']).toEqual({ status: 200, body: { route: 'admin', params: { '*': 'x/y' } } });
  });

  it('reads _root.data as the root page at the basename alone', async () => {
    const answers = await routeData('/blog/_root.data');

    expect(Object.keys(answers)).toEqual(['root-layout', 'root-blog-slug-page']);
    expect(answers['root-blog-slug-page']?.body).toEqual({ route: 'post', params: { slug: '_root' } });
  });

  it("gives each route its own match's params, not the HTTP route's", async () => {
    // No root page: the root not-found catch-all serves /_root.data, with `_root.data` in its `*`.
    const answers = await routeData('/_root.data', ['root-layout']);

    expect(answers['root-layout']?.body).toEqual({ route: 'root', params: {} });
  });

  it("answers a route's server error as the request's status, and still answers the others", async () => {
    const answers = await routeData('/boom.data', undefined, undefined, 500);

    expect(answers['root-boom-page']?.status).toBe(500);
    expect(answers['root-layout']).toEqual({ status: 200, body: { route: 'root', params: {} } });
  });
});
