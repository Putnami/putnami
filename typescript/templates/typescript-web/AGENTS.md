# AGENTS.md

This is a Putnami TypeScript server-rendered React web application, run with Bun.

## Commands

One rule picks the command: inside a Putnami workspace (a `putnami.workspace.json` in a parent directory), run `putnami` (`./putnamiw` when the workspace root has it) and never `bun install`, `bun test` or `bun run build`; outside one, run the Bun scripts. `<p>` is this project's name in `putnami projects list`.

| Step | In a workspace | Outside one |
|---|---|---|
| Install | `putnami install` | `bun install` |
| Add a package | `putnami deps add <package> --projects <p>` | `bun add <package>` |
| Serve, restart on a change under `src/` | `putnami serve <p>` | `bun dev` |
| Test | `putnami test --projects <p>`; it starts a throwaway Postgres, or uses the server `PUTNAMI_TEST_PG_URL=<url>` names, never `DATABASE_URL` | `bun test` |
| Type-check | `putnami build --projects <p>` | `bun run typecheck` |
| Production executable | `putnami build --projects <p> --types --compile` | `bun run build` |

Bun runs code with a type error, and its test runner does not check types: type-check after an edit (`putnami build --projects <p>`, or `bun run typecheck` outside a workspace). The `tsconfig.json` is strict, and reads such as `process.env['NAME']` need the bracket form.

## Start here

Run `putnami context pack --task web-app --project <p>` first (when your CLI or `@putnami/web` is older than `--task`, or outside a workspace, read `node_modules/@putnami/web/doc/build-a-web-app.md`): one call prints the page that builds a server-rendered app with a table, a form, its validation, the configuration, a health check and the tests, with the code of each file, then the paths of this project's references.

A workspace where `putnami init` created this project holds a skill per common step under `.agents/skills/putnami-*` (and `.claude/skills/`): a page, a form, a table, a test with a database, a production build. Each shows the code and names its reference; read the one your step needs.

Each `@putnami/*` package this project depends on ships an `AI.md` and guides under `doc/`, in this project's `node_modules`, or the workspace root's when the workspace hoists its packages; `putnami context pack --project <p>` prints where. The paths below are from this project. The primitives of a server-rendered page with data, each with the local page that explains it:

- **Page**: a folder of `src/app/` is a route, `[id]` a parameter; its `page.tsx` exports `page().render(Component)`. `node_modules/@putnami/web/doc/file-based-routing.md`
- **Loader**: `loader.ts` beside the page returns its data, which the page reads with `useLoaderData()`. `node_modules/@putnami/web/doc/data-loading.md`
- **Action and form**: `action.ts` handles the POST of a `<Form method="post">`; `.body({ title: String })` validates it on the server, and the page reads the result with `useActionData()`. `src/app/(examples)/guestbook/` has all three. `node_modules/@putnami/web/doc/forms-and-actions.md`
- **Table and components**: the shell under `src/app/` is plain HTML; `@putnami/ui` (`Table`, `Card`, `Button`, `Input`, layout) serves only the example pages under `src/app/(examples)/`, inside their `ThemeProvider`. The README says how to remove the examples with the kit, or keep the kit for your pages. `node_modules/@putnami/ui/AI.md`
- **Repository and migration**: add `@putnami/database` (see Commands); `Table('name', { ... })` declares a table, a `Repository` reads and writes it, and an inline SQL migration creates it. `node_modules/@putnami/database/AI.md`, then its `doc/entities.md`, `doc/repository.md` and `doc/migrations.md`.
- **Test database**: `provision()` of `@putnami/database` gives the tests an isolated, migrated database. `node_modules/@putnami/database/doc/test-database.md`
- **Tests**: `createTestApp()` of `@putnami/application/testing` serves the app in a test, and `testApp.submitForm(path, fields)` posts a form as a browser does (a bare `fetch` POST gets JSON, not the page); `test/` has an example. `node_modules/@putnami/application/doc/testing.md`
- **Build and start**: `putnami serve <p>` starts it in development. The production executable command (see Commands) compiles for this machine into `.putnami/out/<path>/~build/compile/serve.bundled-<os>-<arch>` under the workspace root, `<path>` being this project's directory from the root (`dist/serve.bundled-<os>-<arch>` outside a workspace). Start it from this directory, which holds the client files it serves: `NODE_ENV=production PORT=8080 <root>/.putnami/out/<path>/~build/compile/serve.bundled-<os>-<arch>`, such as `serve.bundled-linux-x64`. `node_modules/@putnami/application/doc/build.md`

The whole path for a service with Postgres, from the template to a running image: `node_modules/@putnami/database/doc/build-a-postgres-api.md`. <https://putnami.dev/llms.txt> indexes the published documentation, each page as Markdown.
