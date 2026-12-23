import { RequirementNotMetError } from '@putnami/runtime';
import { getProjectRoot } from '@putnami/utils';
import { type Application, application } from '../application/application';
import type { Module, Plugin } from '../application/module';
import { publicTokens, requiredWorkspaceModules, type UnloadedDependency } from '../application/required-modules';
import { HttpPlugin, http } from '../http/http.plugin';
import { ensureGeneratedForTest } from './test-generate';

/**
 * Options for creating a test application.
 */
export interface TestAppOptions {
  /**
   * The application the project composes, such as the `app` that
   * `src/main.ts` exports, or the application itself. The test builds and
   * starts it, so it proves what the application does at start (its
   * migrations apply, its plugins load). Its `http()` servers bind an
   * ephemeral port in place of the one they read; an application without one
   * gets an `http({ port: 0 })`.
   *
   * @example
   * ```typescript
   * import { app } from '../src/main';
   *
   * const testApp = await createTestApp({ app });
   * ```
   */
  app?: Application | (() => Application);
  /**
   * Plugins to add to the application: to the one `app` gives, else to a new
   * one that always includes an `http({ port: 0 })`.
   */
  plugins?: (Plugin | Module)[];
  /**
   * Modules to add to the application, each with the modules the project's
   * workspace dependencies export that provide what it requires, followed
   * transitively, each once: a domain library's test starts its own module
   * and lists none of the domains below it. A requirement the application,
   * its modules, `plugins` or `configure` provide adds no module.
   *
   * @example
   * ```typescript
   * import { bookmarksModule } from '../src';
   *
   * // articles, profiles and identity come from the workspace dependencies.
   * const testApp = await createTestApp({
   *   app: () => application().use(sql()),
   *   modules: [bookmarksModule()],
   * });
   * ```
   */
  modules?: Module[];
  /**
   * Optional callback to configure the Application instance before load/start.
   * Use this to register DI providers, add routes to the HttpPlugin, etc.
   *
   * @example
   * ```typescript
   * await createTestApp({
   *   plugins: [sql(), events()],
   *   configure: (app) => {
   *     app.provide(MyService);
   *   },
   * });
   * ```
   */
  configure?: (app: Application) => void;
  /**
   * Run the project's generate step before the build when a plugin reads a
   * generated output that is missing or stale, such as the pages of
   * `react()`. Default: `true`. It never runs under `putnami test`, which
   * generates before the tests. See `doc/testing.md`.
   */
  generate?: boolean;
}

/**
 * Options of {@link TestApp.submitForm}: the `RequestInit` of the POST, plus
 * the page that carries the form.
 */
export interface SubmitFormOptions extends Omit<RequestInit, 'body' | 'method'> {
  /**
   * The page that renders the form, which the submission reads its CSRF cookie
   * and hidden `_csrf` field from, as a browser does. Default: the path the
   * form is posted to. `false` posts without loading a page first.
   */
  page?: string | false;
}

/**
 * The return value of {@link createTestApp}.
 */
export interface TestApp {
  /** The running application instance */
  app: Application;
  /** The resolved base URL (e.g. `http://localhost:54321`) */
  baseUrl: string;
  /** `fetch` pre-bound to `baseUrl` — call with a path like `fetch('/users')` */
  fetch: (path: string, init?: RequestInit) => Promise<Response>;
  /**
   * Submit a form as a browser without JavaScript does, and return the
   * response: a `POST` of `application/x-www-form-urlencoded` (a `FormData`
   * posts as `multipart/form-data`) that asks for HTML, so a page that renders
   * the action's result answers with the page and the action's status, not
   * with the action's JSON. It first loads the form's page (`options.page`,
   * default `path`) with the headers of `options` and `Accept: text/html`, to
   * send back the CSRF cookie and the `_csrf` field the page carries, when it
   * has them. The `Cookie` of `options.headers`, such as a session, goes on
   * both requests and wins over the page's cookies of the same name. A
   * redirect is not followed (`redirect: 'manual'`), so the test reads its
   * status and `Location`. `options.headers` win over the browser's on the
   * POST: `Accept: 'application/json'` asks for the action's data. A `FormData`
   * keeps the `Content-Type` that carries its boundary. A field of several
   * values is an array.
   */
  submitForm: (
    path: string,
    fields: Record<string, string | string[]> | FormData,
    options?: SubmitFormOptions,
  ) => Promise<Response>;
  /** Stop the application and release resources */
  stop: () => Promise<void>;
}

/** What a browser's document request sends in `Accept`. */
const BROWSER_ACCEPT = 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8';

/**
 * Create, build, and start a test application with an ephemeral HTTP port.
 * The build runs every plugin generation hook and imports generated loaders,
 * but does not publish the build-owned `.gen/schema/capabilities.json` manifest.
 *
 * Eliminates the boilerplate of `application() → http({ port: 0 }) → build() → start() → getPlugin(HttpPlugin)`.
 *
 * @example
 * ```typescript
 * import { createTestApp } from '@putnami/application/testing';
 * import { api, platform } from '@putnami/application';
 *
 * const { fetch, stop } = await createTestApp({
 *   plugins: [platform(), api({ scanPath: 'src/api' })],
 * });
 *
 * const res = await fetch('/healthz');
 * expect(res.status).toBe(200);
 *
 * await stop();
 * ```
 */
export async function createTestApp(options: TestAppOptions = {}): Promise<TestApp> {
  const app = composeTestApplication(options.app);

  for (const plugin of options.plugins ?? []) {
    app.use(plugin);
  }

  options.configure?.(app);

  const unloaded: UnloadedDependency[] = [];
  // After configure: a provider it registers, such as a stub, adds no module.
  if (options.modules?.length) {
    const provided = [app, ...app.collectModules()].flatMap((module) => [...publicTokens(module)]);
    const required = await requiredWorkspaceModules(options.modules, getProjectRoot(), provided, unloaded);
    for (const module of [...options.modules, ...required]) {
      app.use(module);
    }
  }

  if (options.generate !== false) {
    await ensureGeneratedForTest(app.collectPlugins().map(({ plugin }) => plugin));
  }

  // Neither the capability manifest nor the migration artifacts belong to a
  // test: both are outputs of the scheduler's build-generate hook, and a test
  // app composing the workload's migration sources would otherwise overwrite
  // the hook's bundle with one keyed on the npm package name.
  // Nor does the generated routes module, for the same reason, nor the
  // ./serve export, which belongs to an application's workload: a test never
  // rewrites the package.json of the project under test.
  await app.build({
    publishCapabilityManifest: false,
    publishMigrationArtifacts: false,
    writeRoutes: false,
    writeServeExport: false,
  });
  try {
    await app.start();
  } catch (error) {
    throw unloaded.length > 0 && error instanceof RequirementNotMetError ? withUnloaded(error, unloaded) : error;
  }

  const port = app.getPlugin(HttpPlugin).getServer()?.port ?? 3000;
  const baseUrl = `http://localhost:${port}`;

  const request = (path: string, init?: RequestInit) => globalThis.fetch(`${baseUrl}${path}`, init);

  return {
    app,
    baseUrl,
    fetch: request,
    submitForm: (path, fields, options = {}) => submitForm(request, path, fields, options),
    stop: () => app.stop(),
  };
}

/** An unmet requirement, with the workspace dependencies that could not be loaded and may provide it. */
function withUnloaded(error: Error, unloaded: readonly UnloadedDependency[]): Error {
  const reasons = unloaded.map(({ name, reason }) => `  - ${name}: ${reason}`).join('\n');
  return new Error(
    `${error.message}\nNo module of these workspace dependencies was added, because they could not be loaded:\n${reasons}`,
    { cause: error },
  );
}

/** The `name=value` pairs of a `Cookie` header, or of one `Set-Cookie` value up to its attributes. */
function cookiePairs(header: string | null): Map<string, string> {
  const pairs = new Map<string, string>();
  for (const pair of (header ?? '').split(';')) {
    const at = pair.indexOf('=');
    if (at > 0) pairs.set(pair.slice(0, at).trim(), pair.slice(at + 1).trim());
  }
  return pairs;
}

async function submitForm(
  request: (path: string, init?: RequestInit) => Promise<Response>,
  path: string,
  fields: Record<string, string | string[]> | FormData,
  { page = path, ...init }: SubmitFormOptions,
): Promise<Response> {
  const given = new Headers(init.headers);
  const cookies = new Map<string, string>();
  let token: string | undefined;
  if (page !== false) {
    // The page load carries the caller's headers, a session cookie among them.
    const load = new Headers(given);
    load.set('Accept', BROWSER_ACCEPT);
    load.delete('Content-Type');
    const loaded = await request(page, { headers: load });
    for (const value of loaded.headers.getSetCookie()) {
      for (const [name, cookie] of cookiePairs(value.split(';', 1)[0] ?? null)) cookies.set(name, cookie);
    }
    token = /name="_csrf" value="([^"]+)"/.exec(await loaded.text())?.[1];
  }
  // The caller's cookies win over the page's on the same name.
  for (const [name, cookie] of cookiePairs(given.get('Cookie'))) cookies.set(name, cookie);

  const headers = new Headers({ Accept: BROWSER_ACCEPT });
  let body: FormData | URLSearchParams;
  if (fields instanceof FormData) {
    // A copy: the caller may submit the same form again, with another token.
    body = new FormData();
    for (const [name, value] of fields) body.append(name, value);
    if (token && !body.has('_csrf')) body.set('_csrf', token);
    // fetch sets the multipart boundary: a Content-Type of the caller would break it.
    given.delete('Content-Type');
  } else {
    body = new URLSearchParams();
    if (token && !('_csrf' in fields)) body.set('_csrf', token);
    for (const [name, value] of Object.entries(fields)) {
      for (const one of Array.isArray(value) ? value : [value]) body.append(name, one);
    }
    headers.set('Content-Type', 'application/x-www-form-urlencoded');
  }
  for (const [name, value] of given) headers.set(name, value);
  if (cookies.size > 0) headers.set('Cookie', [...cookies].map(([name, value]) => `${name}=${value}`).join('; '));
  return request(path, { redirect: 'manual', ...init, method: 'POST', headers, body });
}

/**
 * The application a test starts: the one the project composes, its servers
 * moved to an ephemeral port, else a new one with an `http({ port: 0 })`.
 */
function composeTestApplication(given: TestAppOptions['app']): Application {
  if (given === undefined) {
    return application().use(http({ port: 0 }));
  }
  const app = typeof given === 'function' ? given() : given;
  const servers = app
    .collectPlugins()
    .map(({ plugin }) => plugin)
    .filter((plugin): plugin is HttpPlugin => plugin instanceof HttpPlugin);
  if (servers.length === 0) {
    app.use(http({ port: 0 }));
  }
  for (const server of servers) {
    server.bindEphemeralPort();
  }
  return app;
}
