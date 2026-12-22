# AGENTS.md

This is a Putnami TypeScript server-rendered React web application with Postgres tables, run with Bun.

## Commands

One rule picks the command: inside a Putnami workspace (a `putnami.workspace.json` in a parent directory), run `putnami` (`./putnamiw` when the workspace root has it) and never `bun install`, `bun test` or `bun run build`; outside one, run the Bun scripts. `<p>` is this project's name in `putnami projects list`.

| Step | In a workspace | Outside one |
|---|---|---|
| Install | `putnami install` | `bun install` |
| Add a package | `putnami deps add <package> --projects <p>` | `bun add <package>` |
| Serve, with its database | `putnami serve <p>` | `DATABASE_URL=<url> bun dev` |
| Test, on an isolated database | `putnami test --projects <p>` | `DATABASE_URL=<url> bun test` |
| Type-check | `putnami build --projects <p>` | `bun run typecheck` |
| Production executable | `putnami build --projects <p> --types --compile` | `bun run build` |

A test runner takes the `127.0.0.1` address `putnami serve <p>` prints: Node does not resolve `.localhost` names, and localhost:3000 is an index of the members unless `--port 3000`.

Bun runs code with a type error, and its test runner does not check types: type-check after an edit. The `tsconfig.json` chain adds `noImplicitOverride`, `noPropertyAccessFromIndexSignature` (read `process.env['NAME']`), `noImplicitReturns` and `noFallthroughCasesInSwitch` to `strict`; moved code can turn one off in this project's `tsconfig.json`.

Files of the project's `public` folder are served only once `src/main.ts` adds `staticFiles()` from `@putnami/application`, as `.use(staticFiles())`.

## Start here

Read `node_modules/@putnami/web/doc/build-a-web-app.md` first: it builds this kind of app, a table, its page, its form and their tests, with the code of each file. `putnami context pack --project <p>` prints where the guides of each `@putnami/*` package it depends on are.

## Layout

A starting point, to change as the app grows: what changes together sits in one folder. `src/items/` holds the items table with its migration (`src/items/items.table.ts`) and the service that reads and writes it (`src/items/items.service.ts`); `src/app/` holds the pages, as src/api/ does the endpoints once the app has some. `src/main.ts` registers the table and service, and a loader or action injects the service. A small app does not need every piece: while there is no logic to share, a route can inject the repository, `repositoryToken(ItemsTable)`; a service earns its place when two routes need the same logic or a rule must hold.

`items` and `tags` are placeholders: rename one, or copy it for the next table, with its pages (`src/app/`, `src/app/tags/`) and its test (`test/app.test.ts`).

Later, if it helps: a folder that needs its own URL prefix, access guard or private providers can become a `module()` (`node_modules/@putnami/application/doc/plugins.md`), and code that a second app uses, that another team owns or whose imports the tooling must check can become its own project.
