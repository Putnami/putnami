---
name: putnami-build-for-production
description: Build a Putnami TypeScript app for production, start the executable and package its container image
---

# Build and start for production

## Build

```bash
putnami build --projects <project> --types --compile
```

`--types` type-checks `src/` (a type error fails the build) and `--compile`
writes the production executable for this machine under
`.putnami/out/<project-path>/~build/compile/` of the workspace root, such as
`serve.bundled-linux-x64`; `<project-path>` is the project's directory from
the root. Outside a workspace, `bun run build` (the `putnami-build` script)
writes `dist/serve.bundled-<os>-<arch>`.

## Start

The executable embeds the app and `conf/.env.yaml`. A web app serves its
client files from `.gen/public` under its working directory, which the build
fills in the project: start it from the project directory. The rest of its
configuration comes from the environment:

```bash
cd <project-path>
NODE_ENV=production PORT=8080 DATABASE_URL=postgres://user:pass@db.internal:5432/app?sslmode=disable \
  <workspace-root>/.putnami/out/<project-path>/~build/compile/serve.bundled-linux-x64
```

- `PORT` sets the port. `conf/.env.<env>.yaml` holds per-environment values;
  never commit secrets there.
- Keep `?sslmode=disable` only for a Postgres server without TLS.
- An app on `@putnami/database` with `sql({ autoApply: true })` applies its
  migrations at startup, before it listens.
- `putnami serve <project>` is the development server: it reloads on save,
  and is not the production build.

## Package the image

The image ships the executable with its client assets, so it is the way to
run it elsewhere. Turn the image channel on in the project's `putnami.json`:

```json
{ "options": { "package": { "docker": true, "port": 8080 } } }
```

```bash
putnami package --projects <project>
```

The image runs the executable on a distroless base, with
`NODE_ENV=production`. Outside a workspace, `bun run build -- --image` stages
the same build context in `dist/`, for `docker build dist`.

## Reference

- `node_modules/@putnami/web/doc/build-a-web-app.md`, section "Build and start"
- `node_modules/@putnami/application/doc/build.md`
- `node_modules/@putnami/database/doc/build-a-postgres-api.md`, steps 6, 8
  and 9
