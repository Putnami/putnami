# Serve in development without the Putnami CLI

`putnami-dev` serves a project in development with Bun alone. It runs the
generate step (`putnami-generate`, see [generate](generate.md)), serves the
project, and on each change under `src/` generates again and restarts the
server, so a new route file answers without a manual restart. It needs neither
the Putnami CLI nor a `putnami.workspace.json`.

It ships with `@putnami/application`, and the `typescript-server` and
`typescript-web` templates declare it as their `dev` script:

```json
{
  "scripts": {
    "dev": "putnami-dev"
  }
}
```

```bash
bun dev
```

It runs at dev time only. A production request never reaches it.

## What it does

1. Runs the generate step in `serve` mode, as `putnami serve` does.
2. Serves the project's serve entry in a child Bun process,
   `bun run --no-orphans --port=<port> <entry>`, with `NODE_ENV=development`
   (unless set), `PORT` and `PUTNAMI_PROJECT_ROOT`.
3. Watches `src/`. A change waits 50 ms for the changes saved with it, then
   the generate step runs again while the server keeps serving; once it
   succeeds, the server restarts. A change saved while the step runs runs it
   once more afterwards.
4. When the generate step fails, it prints the error and the server keeps
   serving the previous build; the next change tries again. A server that
   exits on its own starts again after the next change.

The serve entry is the `./serve` export of `package.json` (a path, or a
condition map read as `bun`, `import`, then `default`), else `src/serve.ts`.

## Options

| Option | Meaning |
|---|---|
| `--project <dir>` | Project directory. Default: the working directory. |
| `--port <n>` | Port to serve on. Default: `PORT`, else 3000. |
| `--entry <file>` | Serve entry, relative to the project. |
| `--debug` | Pass `debug` to each hook and print its debug logs. Without it, the command prints the hooks' warnings and errors. |
| `-h`, `--help` | Show the help. |

It exits with 0 on SIGINT or SIGTERM, after it stopped the server, 1 when the
project has no serve entry, and 2 on a usage error.

## A start without generated routes

A scanned `api()` or `react()` route folder needs its generated loader under
`.gen/`. When the folder exists and neither a preloaded module, a registered
loader (a packaged workload) nor the generated loader is there, `start()` fails
with `MissingGeneratedRoutesError`, whose message names the command that
writes the loader, `bun run putnami-generate`, instead of serving none of
those routes. `putnami serve`, `putnami build` and `putnami-dev` run the
generate step first, so they never meet it.
