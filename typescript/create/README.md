# @putnami/create

Creates a Putnami TypeScript application with Bun alone: no Putnami CLI, no
workspace.

```bash
bun create @putnami my-app                    # a server-rendered React web application
bun create @putnami my-api --template server  # an HTTP server with API routes
cd my-app
bun install
bun dev
```

`bun create <name>` runs the package `create-<name>`, and a scope alone names
`<scope>/create`: `bun create @putnami` runs this package. `bunx @putnami/create`
runs it too, and takes a version or a dist-tag: `bunx @putnami/create@canary my-app`.

## Options

| Option | Effect |
|--------|--------|
| `<directory>` | The project directory: new, or empty. Its name is the package name. |
| `--template <name>` | `web` (the default) or `server`. |
| `--registry <url>` | Writes a `bunfig.toml` that resolves the `@putnami` scope from this registry. A URL with a user or a password is refused: give Bun the credential through `~/.bunfig.toml` or the environment. |

## What it creates

The project holds the files of the `typescript-web` or `typescript-server`
template, the templates `putnami projects create` renders, and a `.gitignore`.
Its `tsconfig.json` holds the compiler options a Putnami workspace's root
would give it, since the project has no workspace to extend.
Its `package.json` declares `typescript`, a `typecheck` script that runs
`tsc --noEmit`, and a `build` script that type-checks the project before it
builds it, so `bun run typecheck` and `bun run build` refuse a type error that
`bun test` does not see. It names each `@putnami/*` package at the exact
version this `@putnami/create` was released with, so a project created from a
release runs the framework of that release.

## The canary channel

Every build of `main` publishes the `@putnami/*` packages, this one included,
to the `canary` dist-tag of `https://npm.putnami.dev`, which serves the
`@putnami` scope only. npmjs receives them at each release. To create a
project from the canary, resolve the scope from that registry in
`~/.bunfig.toml`, then pass the same registry to the project:

```toml
[install.scopes]
"@putnami" = "https://npm.putnami.dev"
```

```bash
bunx @putnami/create@canary my-app --registry https://npm.putnami.dev
```

## Documentation

The templates and their promises: <https://putnami.dev/docs>.
