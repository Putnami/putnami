# Testing Utilities

Helpers for integration-testing `@putnami/application` apps with Bun's test runner.

## `createTestApp`

Creates, loads, and starts an application with an ephemeral HTTP port.
Eliminates the boilerplate of `application() → http({ port: 0 }) → load() → start()`.
Plugin generation hooks and generated-loader imports still run, but the helper does not publish
`.gen/schema/capabilities.json`; that manifest remains exclusively owned by the
scheduler's generate step. Nor does it write a serve entry or a `./serve` export
into the `package.json` of the project under test, so a library's test leaves
the library's package root as its importers resolve it.

Import from `@putnami/application/testing`.

```typescript
import { createTestApp } from '@putnami/application/testing';
import { platform } from '@putnami/application';

const { fetch, stop } = await createTestApp({
  plugins: [platform()],
});

const res = await fetch('/healthz');
expect(res.status).toBe(200);

await stop();
```

### Options

| Option | Type | Description |
|---|---|---|
| `app` | `Application \| (() => Application)` | The application the project composes, such as the `app` of `src/main.ts`. Its `http()` servers bind an ephemeral port; one without a server gets an `http({ port: 0 })` |
| `plugins` | `(Plugin \| Module)[]` | Plugins to register: on `app` when given, else on a new application that always includes an `http({ port: 0 })` |
| `modules` | `Module[]` | Modules to register, each with the modules the project's workspace dependencies export that provide what it requires, transitively, each once. See [Test a domain module](#test-a-domain-module) |
| `configure` | `(app: Application) => void` | Callback to configure the app before start (register providers, routes, etc.) |
| `generate` | `boolean` | Run the generate step before the build when a plugin reads a missing or stale generated output. Default: `true`. See [Tests without the CLI](#tests-without-the-cli) |

### Return value (`TestApp`)

| Property | Type | Description |
|---|---|---|
| `app` | `Application` | The running application instance |
| `baseUrl` | `string` | Resolved base URL (e.g. `http://localhost:54321`) |
| `fetch` | `(path, init?) => Promise<Response>` | `fetch` pre-bound to `baseUrl` |
| `submitForm` | `(path, fields, options?) => Promise<Response>` | Submits a form as a browser without JavaScript does ([below](#submit-a-form)) |
| `stop` | `() => Promise<void>` | Stop the application and release resources |

### Test the application the project composes

Pass the `app` that `src/main.ts` exports to test what the application does at
start: its datasources open, its migrations apply, its plugins load, as in
production. A test that composes its own plugins proves none of that.

```typescript nocheck
import { createTestApp } from '@putnami/application/testing';
import { app } from '../src/main';

const testApp = await createTestApp({ app });
const res = await testApp.fetch('/');
await testApp.stop();
```

### Test a domain module

A domain library's module requires what other domain libraries' modules
provide. `modules` starts it with them: the modules the project's workspace
dependencies export (`dependencies` declared `workspace:`, followed through
each package's own) that provide what it requires publicly, and what those
require in turn. A requirement the application, `plugins` or `configure` provide
adds no module; one that two dependency modules provide fails, naming both. A
dependency's module is read as the build reads a library's: the module
instances its entry point exports, else what each exported `…Module` factory
returns when called with no argument.

```typescript
import { application } from '@putnami/application';
import { createTestApp } from '@putnami/application/testing';
import { provision, sql } from '@putnami/database';
import { bookmarksModule } from '../src';

const db = await provision();
// articles, profiles and identity come from the workspace dependencies.
const testApp = await createTestApp({ app: () => application().use(sql()), modules: [bookmarksModule()] });
```

The library's test database already holds their tables: its build bundles the
migrations of the same modules (see `doc/test-database.md` of
`@putnami/database`).

### Submit a form

A form posted without JavaScript is answered with its page only when the
request asks for HTML, as a browser's document request does. A `fetch` POST
with no `Accept` gets the action's data as JSON. `submitForm(path, fields)`
posts the way the browser does:

- `Content-Type: application/x-www-form-urlencoded` (`multipart/form-data` for
  a `FormData`, which it copies) and `Accept: text/html,application/xhtml+xml,...`;
  a field of several values is an array, `{ tag: ['a', 'b'] }`;
- the CSRF cookie and the hidden `_csrf` field of the form's page, which it
  loads first (`options.page`, default `path`; `false` loads none), with the
  headers of `options` and `Accept: text/html`. The `Cookie` of
  `options.headers`, such as a session, goes on both requests, and wins over
  the page's cookies of the same name;
- no redirect followed (`redirect: 'manual'`), so the test reads the status and
  the `Location`.

The response is the page, with the action's status: a rejected value is a 422
page carrying its message. On the POST, `options.headers` win over those
above, except the `Content-Type` of a `FormData`, which carries its boundary:
`{ headers: { Accept: 'application/json' } }` is a client that asks for the
action's data, which it receives as before.

```typescript nocheck
import { createTestApp } from '@putnami/application/testing';
import { app } from '../src/main';

const testApp = await createTestApp({ app });

const refused = await testApp.submitForm('/books', { title: ' ' });
expect(refused.status).toBe(422);
expect(await refused.text()).toContain('A title is required.');

const data = await testApp.submitForm('/books', { title: ' ' }, { headers: { Accept: 'application/json' } });
expect(await data.json()).toMatchObject({ error: 'A title is required.' });
```

### Example with DI and routes

```typescript
import { HttpPlugin } from '@putnami/application';
import { createTestApp } from '@putnami/application/testing';

const { fetch, stop } = await createTestApp({
  plugins: [sql(), events()],
  configure: (app) => {
    app.provide(MyService);
    const httpPlugin = app.getPlugin(HttpPlugin);
    httpPlugin.get('/test', () => ({ ok: true }));
  },
});
```

### Tests without the CLI

`bun test` alone runs the tests of a web app. `react()` serves the pages from a
route module the generate step writes under `.gen/`. When a plugin of the test
app reads such a generated output and it is missing or stale, `createTestApp`
runs the generate step in process before the build: the `putnami-generate`
runner (see `generate.md`), in `test` mode, with every hook the project's
dependencies declare.

- Stale means an output is missing, or a file under the project's `src/`,
  `locales/`, `package.json`, `putnami.json`, `.putnamirc.json` or a plugin's
  own inputs changed size or time since the last run here, or the mode or an
  installed `@putnami/*` version changed. Test files, hidden entries and the
  `node_modules`, `dist`, `coverage` and `__tests__` directories are not
  inputs; a symbolic link counts by its target, a link to a file by that
  file's content too, and a link to a directory is never followed. A run
  writes its stamp to `.gen/.test-generate.json`, one fingerprint per set of
  declared inputs, so two callers that declare different inputs do not make
  each other stale.
- The suites of one process share one run. Concurrent `bun test` processes of
  one project take turns on the lock `.gen/.test-generate.lock`, which records
  the holder's pid and host; the next one finds the outputs fresh.
- A lock whose holder died on this host (a test run stopped with Ctrl-C), or
  older than ten minutes, is taken over at once. A live holder is waited for
  at most 90 seconds: after 2 seconds a line on stderr names the lock and its
  holder, and at the end `createTestApp` fails naming the lock. Remove that
  directory only when no generate step runs.
- Under a Putnami CLI task (`PUTNAMI_PROJECT_ROOT` set), it generates nothing
  when every output exists: `putnami test` runs the generate step before the
  tests. Under `putnami run` or `serve`, a missing output is generated.
- The first run can take longer than Bun's 5-second hook timeout: give the
  `beforeAll` that calls `createTestApp` a larger one, such as `120_000`.
- A failed hook fails `createTestApp` with the runner's message.
- `generate: false` turns it off.

A plugin names what it reads with a `generatedOutputs()` method that returns
`{ outputs, inputs }` (the `GeneratedOutputs` type), absolute paths. Only
`createTestApp` calls it; a production start never generates. `optional: true`
marks outputs the generate step writes only when the project has something to
put in them, such as the migration bundle of a project without migrations:
their absence does not make the step stale.

A test helper that reads a generated output calls `ensureGeneratedForTest`
itself, with such a declaration and the same stamp, lock and CLI rule:
`provision()` of `@putnami/database` generates the migration bundle this way.

```ts
import { join } from 'node:path';
import { ensureGeneratedForTest } from '@putnami/application/testing';

const bundle = join(process.cwd(), '.gen', 'migration-bundle', 'bundle.json');
await ensureGeneratedForTest([{ generatedOutputs: () => ({ outputs: [bundle], inputs: [], optional: true }) }]);
```

## `waitFor`

Poll an async function until it returns a defined value, or timeout.
Useful for waiting on async side-effects in tests without fragile `Bun.sleep()` calls.

```typescript
import { waitFor } from '@putnami/application/testing';

const user = await waitFor(async () => {
  return db.users.findOne({ email: 'test@example.com' });
});
expect(user).toBeDefined();
```

### Parameters

| Parameter | Type | Default | Description |
|---|---|---|---|
| `fn` | `() => Promise<T \| undefined>` | — | Async function to poll. Return a value to resolve, or `undefined` to keep polling. |
| `timeoutMs` | `number` | `4000` | Maximum time to wait before returning `undefined`. |
| `intervalMs` | `number` | `100` | Polling interval. |

## `drainMetrics`

Drain a `TelemetryCollector` and return its metrics as one merged bucket.
The collector buckets metrics per Unix second, so a test that reads only `drainAll()[0]` fails when the code under test crosses a second boundary.
`drainMetrics` sums counters, keeps the last gauge value in time order, and combines histograms and attributed series across every bucket.

```typescript
import { drainMetrics } from '@putnami/application/testing';

const bucket = drainMetrics(collector);
expect(bucket.counters['orders.placed']).toBe(1);
expect(bucket.counterSeries?.find((series) => series.name === 'http.server.request_count')?.value).toBe(1);
```
