# Test database provider

`provision()` is the TypeScript cross-language test database provider — the
counterpart of Go's `go.putnami.dev/database/testprovider`. It turns a canonical
**test binding** (the same `DATABASE_TEST_BINDINGS` contract the Go provider
reads) into isolated, migrated databases per named datasource, on the Postgres
server the binding names (see the end of this section for who starts it).

```ts
import { provision, TestProviderSkip } from '@putnami/database';
let db: Awaited<ReturnType<typeof provision>>;
beforeAll(async () => {
  try {
    db = await provision(); // applies the project's build-emitted migration bundle
  } catch (e) {
    if (e instanceof TestProviderSkip) return; // mode: skip
    throw e;
  }
});
afterAll(() => db?.cleanup());
// Tests then use repositories / database('auth') as usual — provision injected
// DATABASE_BINDINGS so they connect to the isolated, migrated databases.
```

`provision` creates an isolated database (or schema) per datasource, applies the
workload's migration sources when the test binding sets `applyMigrations` (the
binding `putnami test` passes does) — `options.sources` when given (`[]`
applies none), otherwise the project's own: the bundle `putnami build` writes
under `<projectRoot>/.gen/migration-bundle/`, the TypeScript counterpart of the
Go provider's `Options.Bundle`. Outside a Putnami CLI task, it first runs the
project's generate step when no test generation ran there yet or the project
changed since, on the stamp `createTestApp` keeps (see
`@putnami/application`'s `doc/testing.md`), so `bun test` alone migrates the
databases of a fresh clone; with nothing changed it only fingerprints the
project's files. Under `putnami test`, which generated before the tests, it
generates nothing. It warns when the bundle is missing, older than
`src/`, targets none of the provisioned datasources, or the binding does not
ask for migrations; the missing and stale warnings name
`bun run putnami-generate`. Each source loses its declared schema, as in Go: the
binding's schema is the search_path the migrations run in. Under schema
isolation each suite records its migrations under its isolated schema's name,
so two suites never share state-store rows; the teardown deletes them. The
database is migrated before the application starts: start it with `sql()`, not
`autoApply`. It applies them with the existing machinery (a one-off
`MigrationRegistry` + `SQLRunner`, which routes each datasource to its own
database), sets the owning schema as the session `search_path`, and injects the
resolved runtime binding into `DATABASE_BINDINGS` — pinning it as the
programmatic override too, which outranks both deploy transports (a managed
`database` config-section binding included), so the suite always reaches the
isolated databases even when a managed binding is present in the test
environment. `reuse: 'bundle-template'` (with
database isolation) applies migrations once into a template database keyed by the
maintenance database, the datasource and the migration-source digest, and clones
per-suite databases from it (advisory-lock-guarded). A datasource the bundle has
no migrations for gets no template — it takes the fresh path — so two datasources
sharing one maintenance database can never clone each other's template.
`putnami test` runs the test files of a project in parallel: call `provision()`
in each file that reaches the database, and each gets its own. When a file
reaches it without `provision()`, the files of the project run one after the
other.
`cleanup()` drops the per-suite databases/schemas and
restores `DATABASE_BINDINGS` and the override; the template is left warm.
A killed test process never runs `cleanup()`, so with database isolation and
without `keepDatabases`, `provision` first drops the per-suite databases of the
same base that have no open connection and are older than one hour. The name
`<base>_t_<creation time><random>` (8 + 8 lowercase hex digits) carries the age,
in the same format as the Go provider, so each reclaims what the other left
behind; a live suite's database is never dropped.
`mode: 'skip'` throws
`TestProviderSkip`. The provider starts no server. `putnami test` hands it the
binding through `DATABASE_TEST_BINDINGS`: an externally set one always wins,
such as a CI service container. Otherwise, when the project declares a
database in `infra/requirements.json`, the `test-env-up` step of a local run
(`--infra auto`, the default off CI) starts a throwaway Postgres (a Docker
container, or the PostgreSQL installed on the machine) and injects its
binding; on CI (`require`) it starts nothing. Unit tests
pay no database cost — the live path runs only when `DATABASE_TEST_BINDINGS` or
`DATABASE_URL` is set.

### Test a service that opens a transaction

Call the service as the application does: `runInTransaction()` needs no request
and no wrapping.

```ts
import { afterAll, beforeAll, expect, test } from 'bun:test';
import { provision, Repository, runInTransaction } from '@putnami/database';
import { UsersTable } from '../src/users/users.table';

const users = new Repository(UsersTable);

class UserService {
  register(id: string, email: string) {
    return runInTransaction(async () => {
      await users.save({ id, email });
      if (!email.includes('@')) throw new Error('not an email address');
    });
  }
}

let db: Awaited<ReturnType<typeof provision>>;
beforeAll(async () => {
  db = await provision();
});
afterAll(() => db?.cleanup());

test('a refused registration leaves no user', async () => {
  const id = crypto.randomUUID();
  await expect(new UserService().register(id, 'nobody')).rejects.toThrow('not an email address');
  expect(await users.get({ id })).toBeUndefined();
});
```

### In a library that owns tables and migrations

A library that an application composes, rather than an application, gets the
same test database. Export the module the application uses from the library's
entry point (`package.json` `main`, `src/main.ts`, `src/app.ts` or
`src/index.ts`), built at module level or returned by a factory whose name
ends in `Module`, and depend on `@putnami/application` directly:

```ts
// src/index.ts of the library
import { module } from '@putnami/application';
export const iamModule = module('iam').use(new IamPlugin()); // IamPlugin is a MigrationContributor
// or a factory, so that each application builds its own instance:
export const identityModule = (options: IdentityOptions = {}) => module('identity').use(new IdentityPlugin(options));
```

With no Application to build, the generate step reads the `Module` values the
entry point exports or, when it exports none, those each exported `…Module`
function returns when it calls it once with no argument, and emits, from the
migration sources of their plugins,
the migration fragment, which `putnami build` and `putnami test` commit as the
library's `infra/requirements.json`, and the migration bundle under
`.gen/migration-bundle/`. `putnami test` then provisions the datasources the
library's migrations target, and `provision()` applies them.

- A factory is called only when the entry points export no module they
  built: an exported instance, with the options it was built with, is what the
  build reads, and the build warns, naming each factory it did not call. Only a function whose name ends in `Module` is called, once, with no
  argument: give its parameters defaults. One that throws or returns a promise
  is a warning of the build, which names it, and contributes nothing. Any
  other exported function, such as `export const iam = () => module('iam')`,
  is not called.
- The bundle also holds the migrations of the modules the library's workspace
  dependencies export (its `dependencies` declared `workspace:`, followed
  through each package's own) that provide what its exported modules require,
  and of those they require in turn, read the same way. A library that
  composes another domain's module in its tests gets that domain's tables with
  no `autoApply`. A requirement two dependency modules provide is a warning,
  and adds none.
- A migration that two exported modules reach is bundled once.
- No plugin's `generate()` runs first, unlike in an application build: a
  plugin that contributes its migration sources only once it generated, such
  as `analytics()`, contributes none here.
- A plugin two exported modules share contributes once. Sources that cannot be
  bundled together, such as two exported variants that put one datasource in
  two schemas, are a warning of the build, which then emits neither artifact.
- The committed file is generated: do not edit it. The build removes one that
  no declaration produces, with a warning, so a file written by hand
  provisions nothing. As for every requirement a
  library declares, each workload that depends on the library declares these
  databases in its deployment manifest too; a workload that does not use them
  lists them under `ignore.databases` of its `infra/overrides.json`, which
  removes them from that manifest only: its test runs still provision them.

### Against a PostgreSQL server you already run

`putnami test` starts no server when `PUTNAMI_TEST_PG_URL` names one: the
`test-env-up` step builds each project's binding on that server, locally and on
CI. The binding keeps the URL's `sslmode`: `?sslmode=disable` reaches a
server without TLS, on any host. Each suite gets its own schemas in
the URL's database, so the role needs `CREATE` on it; nothing else is created or
dropped. `putnami test` does not read `DATABASE_URL`, which names the
application's database: point the run at that server explicitly.

```bash
PUTNAMI_TEST_PG_URL="$DATABASE_URL" putnami test --projects api
```

### Without the Putnami CLI

`bun test` alone reaches PostgreSQL through `DATABASE_URL` when no
`DATABASE_TEST_BINDINGS` is set. `provision()` builds its test binding from the
URL, with database isolation and the project's migrations, as the binding
`putnami test` passes. Its datasources are, in order:

1. those the suite names, `provision({ datasources: ['app'] })`;
2. else those the project declares: the committed `infra/requirements.json`
   (each postgres database and its first schema), else the migration bundle
   under `.gen/migration-bundle/` (each datasource and its schema);
3. else `default`, with the `public` schema.

Each datasource gets its own database on the URL's server, so the role needs
`CREATEDB`, and the URL's own database is never written. `provision()` runs
the generate step first when the project changed since the last test
generation, so the
datasources the bundle declares count:

```bash
DATABASE_URL=postgres://postgres:postgres@localhost:5432/app bun test
```

An injected `DATABASE_TEST_BINDINGS` always wins. Under a Putnami CLI task
(`PUTNAMI_PROJECT_ROOT` set), `provision()` never reads `DATABASE_URL`: when
`putnami test` injects no binding, it fails as before. A malformed URL fails
with an error that names `DATABASE_URL`, never its value.

`datasources` names the datasources a suite uses. When set, `provision` plans,
builds templates for, reclaims, provisions and tears down only those entries,
and the returned (and injected) binding carries only them, so a suite handed a
workspace-wide binding pays for the datasources it reads. A name the binding
lacks follows the binding's mode, as a missing binding does: `skip` throws
`TestProviderSkip`, `require` and `auto` fail and name the datasource. Omitted
or empty provisions every datasource. The Go provider's `Options.Datasources`
behaves the same; both run the shared corpus in
`protocols/database/conformance/test-provider-datasources.json`.

```ts
db = await provision({ sources: [usersMigrationSource], datasources: ['auth'] });
```
