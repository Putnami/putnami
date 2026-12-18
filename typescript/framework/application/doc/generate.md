# Generate without the Putnami CLI

`putnami-generate` runs a project's generate step with Bun alone: the API
loaders, OpenAPI, React routes and bundles, the analytics tracker and the route
inventory. It needs neither the Putnami CLI nor a `putnami.workspace.json`.
`putnami build` runs the same hooks through the same command, so the hooks
write the same files on both paths.

It ships with `@putnami/application`, which every Putnami server and web app
depends on:

```bash
bun run putnami-generate
```

`bun run` runs the bin of the installed package and never downloads one;
`bunx` would fetch a package of that name from the registry when none is
installed. In `package.json`:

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
5. Merges the infra fragments the hooks wrote under `.gen/infra/` into the
   committed `infra/requirements.json`, in the bytes `putnami build` writes, so
   a project generated with Bun alone declares its database, events, storage
   and secrets. With no fragment that declares a resource, it removes the file.
   A fragment that does not parse, and a conflicting value, are reported and
   skipped.

The workspace root it hands the hooks is the nearest directory at or above the
project that holds a `putnami.workspace.json` (or a legacy `.putnamirc.json`),
or the project itself when there is none. The project name stamped on each
route is the `putnami.json` name (or `.putnamirc.json`), or the `package.json`
name when the project has neither.

## The serve entry of an application

For an application whose `package.json` has no `./serve` export, the
`@putnami/application` hook uses `src/serve.ts` when it exists, else writes
`.gen/src/serve.ts`, which boots the app entrypoint (`main`, else
`src/main.ts`, `src/app.ts` or `src/index.ts`). It then adds the `./serve`
export to `package.json` and keeps the package root its importers resolved
before: a package without `exports` gets `"."` mapped to the file Bun resolves
the project directory to (its `main`, with or without the extension, or a
directory's index), and a string or a conditions map becomes the `"."` entry.
Without `main`, the root index Bun picks from the project directory prefers
`index.ts` to `index.js`, where an importer through `node_modules` prefers
`index.js`: declare `main` when both exist.

A project whose `type` is not `application`, such as a library, gets neither
the entry nor the export: the type of `putnami.json` (or `.putnamirc.json`),
else of the `putnami` section of `package.json`, as the CLI reads it. Neither
does a test app (`createTestApp`, `BuildOptions.writeServeExport: false`).

A library whose `package.json` an earlier version gave a `./serve` export and
no `"."` entry fails to resolve for its importers: remove that `exports` field
and the `.gen/src/serve.ts` file.

## What only `putnami build` writes

These need the CLI's scheduler or its packaging step, and `putnami-generate`
writes none of them:

- `.gen/version.json`, the build stamp, and `.gen/generate-result.json`, the
  manifest of the generate step;
- `.gen/schema/capabilities.json`: `@putnami/application` publishes the
  capability manifest only from the build stamp, so a run without the CLI
  publishes none;
- `.gen/requirements.json` and `.gen/infra/runtime.json`, the workload
  aggregate and its runtime defaults;
- the bundled serve entry of a packaged workload, `.gen/src/serve.bundled.ts`
  and the modules beside it;
- the copies of `options.generate.assets` that the CLI makes before the hooks
  run ([its shape](static-files.md#serve-a-file-from-outside-the-project)). The `@putnami/application` hook copies the same entries, so a project
  that depends on it gets them on both paths; a project that does not gets
  them only from the CLI.

Every other file under `.gen/`, and the committed `schema/http-routes.json`,
is the same on both paths for a project in one place. The client bundles name
their chunks by a hash that covers the project's path, so a copy of the project
elsewhere gets the same code under other chunk names.

## Options

| Option | Meaning |
|---|---|
| `--project <dir>` | Project directory. Default: the working directory. |
| `--mode <mode>` | `build`, `test` or `serve`, passed to each hook. Default: `build`. With `--hooks-only`, any mode, passed through as given. |
| `--clear` | Remove `.gen/` before generating. |
| `--debug` | Pass `debug` to each hook and print its debug logs. Without it, the command prints each hook's info, warn and error logs to stderr. |
| `--jsonl` | Write hook protocol events (logs, then one `summary` or `error`) to stdout instead of text to stderr. |
| `--hooks-only` | Run the hooks and report what they produced. It prepares no `.gen/` and writes no route inventory, and it reports unavailable route evaluations in the summary instead of failing. `putnami build` runs it this way, with `--jsonl`, and does both steps itself. |
| `-h`, `--help` | Show the help. |

Two environment variables override what the command finds by itself:
`PUTNAMI_WORKSPACE_ROOT` names the workspace root, and `PUTNAMI_PROJECT_NAME`
names the project. `putnami build` sets both.

The command exits with 0 on success, 1 when a hook fails or the routes are
unavailable, and 2 on a usage error. With `--jsonl`, the last line is the
`summary`, whose `data` carries `protocol` (1), `exports`, `assets`,
`hookCount`, `statuses` and `unavailable`, or one `error` event. The CLI refuses
a summary of another protocol. The package declares the protocol it speaks in
its `package.json`, `putnami.generateRunnerProtocol`, and the CLI reads it
before it starts the command: a release that declares another protocol, or none,
never runs, and the CLI runs the hooks itself, one by one, and warns once.

A hook that outlives its `timeoutMs` (120 seconds by default) is killed and
fails the run. Once a hook has exited, the command waits at most 5 seconds for
its output to close: a process the hook left running with its output open fails
the hook, as it does under the CLI, and cannot hold the run open.
