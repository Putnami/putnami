# TypeScript Getting Started

Use TypeScript when the first project is a web app, an API service, or a shared package that should live inside the same Putnami workspace graph as everything else.

This path gives you a runnable project first, then points you to the framework primitives that matter next.

## Prerequisites

The Putnami CLI. You do not install [Bun](https://bun.sh/): `putnami init` uses
a Bun the machine already holds when it fits, and installs one under the Putnami
home otherwise. The workspace records the release in
`package.json#packageManager` and `putnami.lock.json`, and every task runs with
that exact release.

## Pick the project shape

| You need... | Template | What you get |
|-------------|----------|--------------|
| A React SSR application | `typescript-web` | File-based pages, layouts, loaders, actions, islands, static assets |
| An HTTP API service | `typescript-server` | API routing, handlers, tests, application runtime |
| A shared TypeScript package | `typescript-library` | Package exports, tests, workspace dependency wiring |

If you are starting from an empty directory:

```bash
putnami init
```

`putnami init --project <name>` also creates a first project from the
`typescript-server` template, an HTTP API service. For a React application,
add `--template typescript-web`; `putnami init --help` lists every template.

## Create the project

For a web app:

```bash
putnami projects create web --template typescript-web
putnami deps install
putnami serve web
```

For an API service:

```bash
putnami projects create api --template typescript-server
putnami deps install
putnami serve api
```

For a library:

```bash
putnami projects create ui --template typescript-library
putnami deps install
putnami test ui
```

## With Bun alone

Without the Putnami CLI or a workspace, `bun create` starts the same web or
API project from the same templates:

```bash
bun create @putnami web                     # a React SSR application
bun create @putnami api --template server   # an HTTP API service
cd web
bun install
bun dev
```

`bun create @putnami` runs the package `@putnami/create`. The project it creates
pins each `@putnami/*` package to the release that package shipped with, and
runs `bun dev`, `bun test` and `bun run build` with Bun alone. Its `AGENTS.md`
points an agent at each package's `node_modules/@putnami/<package>/AI.md`.

npmjs receives `@putnami/create` at each release. Every build of `main`
publishes it to the `canary` dist-tag of `https://npm.putnami.dev`, which serves
the `@putnami` scope only: to try the canary, map the scope in
`~/.bunfig.toml`, then pass the registry to the project.

```toml
[install.scopes]
"@putnami" = "https://npm.putnami.dev"
```

```bash
bunx @putnami/create@canary web --registry https://npm.putnami.dev
```

## What to look at first

Start with the project shape, then add framework depth only when the app needs it:

1. [Web](/docs/frameworks/typescript/web) for React SSR, routing, loaders, actions, and islands.
2. [API](/docs/frameworks/typescript/api) for HTTP endpoints and server-side handlers.
3. [Configuration](/docs/frameworks/typescript/configuration) when the first environment variable appears.
4. [Dependency injection](/docs/frameworks/typescript/dependency-injection) before runtime wiring becomes implicit.
5. [Testing](/docs/frameworks/typescript/testing) before the project becomes a dependency for another project.
6. [Persistence](/docs/frameworks/typescript/persistence) when the service needs Postgres: the connection, migrations, and tests against the database `putnami test` provides.
7. [Publish & Docker](/docs/frameworks/typescript/extension/publish-and-docker) to build the binary or the container image.

## Daily loop

```bash
putnami serve web
putnami test web
putnami lint,test,build --impacted
```

`--impacted` keeps the feedback loop scoped to the projects affected by your branch.

## Read next

- [TypeScript overview](/docs/frameworks/typescript/overview) for the package map and runtime model.
- [Extension](/docs/frameworks/typescript/extension) for build, test, lint, serve, publish, and Docker behavior.
- [Tooling & Workspace](/docs/tooling-&-workspace) for the shared graph and CLI model.
