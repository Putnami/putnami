# AGENTS.md

This is a Putnami TypeScript server-rendered React web application with a Postgres table, run with Bun.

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

## Start here

Read `node_modules/@putnami/web/doc/build-a-web-app.md` first: it builds this kind of app, a table, its page, its form and their tests, with the code of each file. `putnami context pack --project <p>` prints where the guides of each `@putnami/*` package it depends on are.

The `items` table is a placeholder: rename it in `src/db/items.ts` (the table, its migration and its type), in the repository its loader and action inject (`src/app/loader.ts`, `src/app/action.ts`), on its page (`src/app/page.tsx`) and in its test (`test/app.test.ts`).
