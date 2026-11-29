# Generate without the Putnami CLI

`putnami-generate` runs a project's generate step with Bun alone: the API
loaders, OpenAPI, React routes and bundles, the analytics tracker and the route
inventory. It needs neither the Putnami CLI nor a `putnami.workspace.json`.
`putnami build` runs the same hooks through the same command, so the two paths
produce the same files.

It ships with `@putnami/application`, which every Putnami server and web app
depends on:

```bash
bunx putnami-generate
```

or, in `package.json`:

```json
{
  "scripts": {
    "generate": "putnami-generate"
  }
}
```

It runs at build or dev time only. A running application never calls it.

## What it does

1. Prepares `.gen/`, and removes the route fragments and infra scratch
   fragments of the previous run.
2. Finds the `preBuild` hook of each dependency and devDependency that ships a
   `putnami.extension.json`, and runs the hooks in their declared order
   (`@putnami/web` and `@putnami/analytics` first, `@putnami/application`
   last). Each hook gets the context file and the environment `putnami build`
   gives it.
3. Merges what the hooks report. Two hooks that report one export at two paths
   fail the run.
4. Writes the route inventory: `.gen/schema/http-routes.json`, and its
   committed form `schema/http-routes.json`. When a hook reports its routes
   unavailable, the run fails and leaves the committed inventory as it was.

The workspace root it hands the hooks is the nearest directory at or above the
project that holds a `putnami.workspace.json`, or the project itself when there
is none. The project name stamped on each route is the `putnami.json` name, or
the `package.json` name when the project has no `putnami.json`.

`putnami build` also reconciles `infra/requirements.json`, stamps
`.gen/version.json` and writes the bundled serve entry of a packaged workload.
`putnami-generate` does none of these: the hooks' infra fragments stay in
`.gen/infra/`.

## Options

| Option | Meaning |
|---|---|
| `--project <dir>` | Project directory. Default: the working directory. |
| `--mode <mode>` | `build`, `test` or `serve`, passed to each hook. Default: `build`. |
| `--clear` | Remove `.gen/` before generating. |
| `--debug` | Pass `debug` to each hook and print its debug logs. |
| `--jsonl` | Write hook protocol events (logs, then one `summary` or `error`) to stdout instead of text to stderr. |
| `--hooks-only` | Run the hooks and report what they produced. It prepares no `.gen/` and writes no route inventory, and it reports unavailable route evaluations in the summary instead of failing. `putnami build` runs it this way and does both steps itself. |
| `-h`, `--help` | Show the help. |

Two environment variables override what the command finds by itself:
`PUTNAMI_WORKSPACE_ROOT` names the workspace root, and `PUTNAMI_PROJECT_NAME`
names the project. `putnami build` sets both.

The command exits with 0 on success, 1 when a hook fails or the routes are
unavailable, and 2 on a usage error.
