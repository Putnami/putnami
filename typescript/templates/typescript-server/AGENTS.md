# AGENTS.md

This is a Putnami TypeScript HTTP server with API routes, run with Bun.

## Commands

One rule picks the command: inside a Putnami workspace (a `putnami.workspace.json` in a parent directory), run `putnami` (`./putnamiw` when the workspace root has it) and never `bun install`, `bun test` or `bun run build`; outside one, run the Bun scripts. `<p>` is this project's name in `putnami projects list`.

| Step | In a workspace | Outside one |
|---|---|---|
| Install | `putnami install` | `bun install` |
| Add a package | `putnami deps add <package> --projects <p>` | `bun add <package>` |
| Serve, restart on a change under `src/` | `putnami serve <p>` | `bun dev` |
| Test | `putnami test --projects <p>` | `bun test` |
| Type-check | `putnami build --projects <p>` | `bun run typecheck` |
| Production executable, for this machine | `putnami build --projects <p> --types --compile`: `.putnami/out/<path>/~build/compile/serve.bundled-<os>-<arch>` under the workspace root, `<path>` being this project's directory | `bun run build`: `dist/serve.bundled-<os>-<arch>` |

Bun runs code with a type error, and its test runner does not check types: type-check after an edit (`putnami build --projects <p>`, or `bun run typecheck` outside a workspace). The `tsconfig.json` chain adds `noImplicitOverride`, `noPropertyAccessFromIndexSignature` (read `process.env['NAME']`), `noImplicitReturns` and `noFallthroughCasesInSwitch` to `strict`; moved code can turn one off in this project's `tsconfig.json`.

## Reference

A workspace where `putnami init` created this project holds a skill per common step under `.agents/skills/putnami-*` (and `.claude/skills/`): a table, a test with a database, a production build. Each shows the code and names its reference; read the one your step needs.

Each `@putnami/*` package this project depends on ships an `AI.md` and guides under `doc/`, in this project's `node_modules`, or the workspace root's when the workspace hoists its packages; `putnami context pack --project <p>` prints where. The paths below are from this project: start with `node_modules/@putnami/application/AI.md`. The path for a service with Postgres, from the template to a running image: `node_modules/@putnami/database/doc/build-a-postgres-api.md`, once `@putnami/database` is added (see Commands). <https://putnami.dev/llms.txt> indexes the published documentation, each page as Markdown.
