# @putnami/runtime

Core runtime: DI container, typed configuration, validation, logging and
errors. No HTTP dependency; every framework package uses it.

## Methods

| Dependency injection | Purpose |
|--------|---------|
| `provide(Class, options?)` | A class provider; `options.deps` lists its constructor dependencies |
| `provide(token, factory, options?)` | A sync or async factory; an async one receives `resolve` |
| `named<T>(name)` / `tagged(tag)` | A token for a non-class value / a selector of the providers carrying `tags` |
| `new ContainerContext(name)` | A container: `.register(provider)`, `.start()`, `.get(token)`, `.list(filter)`, `.close()` |
| `ctx.scope(fn)` | A child scope (request, job, event) for `scope: 'scoped'` providers |
| `ctx.fork().override(token, factory)` | An isolated copy for tests |

| Provider option | Default | Description |
|--------|---------|-------------|
| `deps` | `[]` | Constructor dependencies |
| `scope` | `'singleton'` | `'singleton'` or `'scoped'`; a singleton gets a proxy to a scoped dependency |
| `visibility` | `'public'` | `'public'` or `'private'` |
| `tags` | `[]` | For `list()` multi-resolution |
| `onClose` | — | Cleanup on `close()` |
| `lazy` | `false` | Defer until first `get()` |
| `dynamic` | `false` | Allow `refresh()` |

| Configuration | Purpose |
|--------|---------|
| `Config(section, schema)` | A typed config block |
| `useConfig(definition)` | Its validated, cached value |
| `configToken(definition)` | Inject it: `.inject({ db: configToken(DatabaseConfig) })` |
| `Default(T, v)`, `Optional(T)`, `Env(name, T)`, `Sensitive(T)` | Field modifiers; `Sensitive` is name-only everywhere it is reported |
| `readConfig(definition)` | A fresh read, never cached; never on a request path |
| `useRawConfigSection(path)`, `configRevision()` | Unvalidated section access, and its change marker |
| `ConfigContributor` | A library publishes its blocks through every workload that composes its plugin |

| Logging and errors | Purpose |
|--------|---------|
| `useLogger(name)` | A logger: `.info/.warn/.error/.debug(message, fields)`, `.isEnabled(level)`, `.addSink(sink)`, `.replaceSinks(sinks)` |
| `setLogLevel(level)`, `currentLogLevel()` | The live, process-wide level (`logger.level`, else `LOG_LEVEL`, else `info`) |
| `logger.levels`, `logger.access` | Config: a level per logger name, and the HTTP access record level per status class or code, by route; see `doc/logging.md` |
| `HttpException(message \| body, status)` | An error with an HTTP status; `NotFoundException` and the other subclasses name theirs |
| `mistakeOf(error)`, `formatMistake(m)` | A dev-time framework mistake (`code`, `message`, `fix`, `docs`, `file?`, `line?`, `also?` for the others the same check found) and its terminal text; see `doc/error-handling.md` |
| `useContext<T>()`, `tryContext()`, `runInContext()` | The async request context (server only) |

## Canonical example

```ts
import {
  Config, ContainerContext, Default, Env, Optional, Sensitive, provide, useConfig, useLogger,
} from '@putnami/runtime';

const DatabaseConfig = Config('database', {
  host: Default(String, 'localhost'),
  port: Default(Number, 5432),
  password: Sensitive(Env('DB_PASSWORD', Optional(String))),
});

class Database {
  readonly host = useConfig(DatabaseConfig).host;
  async connect() {}
  async disconnect() {}
}

class UserService {
  constructor(readonly db: Database) {}
}

const ctx = new ContainerContext('app');
ctx.register(provide(Database, async () => {
  const db = new Database();
  await db.connect();
  return db;
}, { onClose: (db: Database) => db.disconnect() }));
ctx.register(provide(UserService, { deps: [Database] }));

await ctx.start(); // validates the graph, resolves singletons
useLogger('app').info('ready', { host: ctx.get(UserService).db.host });
await ctx.close(); // disposes in reverse order
```

`start()` fails on a missing or circular dependency and on a module
requirement that neither the root nor exactly one other mounted module provides
publicly, never on first resolution. A mounted module resolves the public
providers of the others.

## Configuration sources

From highest to lowest priority:

1. A field's `Env(...)` (80)
2. `CONFIG_DATA` (60)
3. Registered extension sources, such as `@putnami/cloud/runtime` (55 secrets, 50 config, enabled by `CONFIG_SERVER_URL`)
4. `conf/.secrets.{env}.yaml` (35, gitignored)
5. `.gen/conf/.env.{env}.yaml` (30, generated, merged from dependencies)
6. `conf/.env.{env}.yaml` (20)
7. `conf/.env.yaml` (10)

A deployed binary activates the remote source statically: import an
`activate.ts` that calls `register(...)` from `@putnami/cloud/runtime` first in
`main.ts`. With `CONFIG_SERVER_URL` set and no source serving it, startup
fails. In the browser bundle, `useConfig` applies `Default()` values without
validation and `tryContext()` returns `undefined`. See `doc/configuration.md`.

## Where the rest is

| Topic | Page |
|-------|------|
| DI guide: modules, scopes, proxies, testing | `doc/dependency-injection.md` |
| Config system: files, priority, remote sources and their token, fresh reads, the browser build | `doc/configuration.md` |
| Structured logging, sinks, level limits, record observation | `doc/logging.md` |
| Error types | `doc/error-handling.md` |
| Async context | `doc/context-management.md` |
| Every export | `doc/api-reference.md` |
| The telemetry credential seam, for runtime package authors | [doc/contributing/telemetry-credential.md](doc/contributing/telemetry-credential.md), in the repository |

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). It owns the
[dependency-injection](specs/dependency-injection.json) and
[typed-configuration](specs/typed-configuration.json) specifications, with the
[precedence and secrets](doc/adr/configuration-precedence-and-name-only-secrets.md)
ADR. The schema vocabulary re-exported here is owned by
[`@putnami/utils`](../utils/README.md). Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md).
