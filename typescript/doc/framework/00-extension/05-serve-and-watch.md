# Serve & Watch

`serve` starts a TypeScript development server and keeps generated output current while you work.

## Entrypoint resolution

The extension resolves the application entrypoint from:

1. `./serve` in `package.json` exports
2. `--entrypoint <path>`
3. a fast build fallback when no serve export exists

```bash
putnami serve .
putnami serve . --port 4000
putnami serve . --entrypoint src/server.ts
```

`putnami serve`, the compiled binary and the container image all run
`src/serve.ts` (the `./serve` export) and resolve the same `conf/` config,
`putnami.port` included. A `PORT` variable, which an image sets, still outranks `putnami.port`. See
[What the compiled binary runs](/docs/frameworks/typescript/extension/publish-and-docker#what-the-compiled-binary-runs).

## Options

| Option | Use |
|--------|-----|
| `--entrypoint <path>` | Override the serve entrypoint |
| `--watch <boolean>` | Enable or disable watch mode |
| `--port <number>` | Choose the HTTP port |
| `--debug` | Forward `LOG_LEVEL=debug` to the application |
| `--no-services` | Disable multi-service discovery |
| `--inspect`, `--inspect-wait`, `--inspect-brk` | Enable Bun inspector modes |

## Without the CLI

A project the `typescript-server` and `typescript-web` templates create runs with Bun alone, without the Putnami CLI or a `putnami.workspace.json`. `@putnami/application` ships the commands its scripts call:

```bash
bun dev          # putnami-dev: generate, serve under Bun's watch, generate again on each change
bun test         # createTestApp runs the generate step when an output is missing or stale
bun run build    # putnami-build: the production executable, --image for the container build context
```

`putnami serve` reloads the server through Bun's watch. `bun dev` also pushes edits to the open browser without a reload: see [Hot updates in development](/docs/frameworks/typescript/web#hot-updates-in-development). The details are in the [`putnami-dev`](https://github.com/putnami/putnami/blob/main/typescript/framework/application/doc/dev.md) and [`putnami-build`](https://github.com/putnami/putnami/blob/main/typescript/framework/application/doc/build.md) guides; tests are in [Testing](/docs/frameworks/typescript/testing#tests-without-the-cli).

## Multi-service mode

Declare runtime service dependencies in `package.json`:

```json
{
  "putnami": {
    "runsWith": ["catalogue-api", "profile-api"]
  }
}
```

Then run:

```bash
putnami serve web-app --watch
```

Putnami starts the web app and its declared services together. If `runsWith` is absent, serve walks the dependency graph for projects with `./serve` exports.

## Port conflicts

The serve job checks for port conflicts before starting. Conflicts are resolved interactively, or automatically in CI, and the selected port is saved to project config for future runs.
