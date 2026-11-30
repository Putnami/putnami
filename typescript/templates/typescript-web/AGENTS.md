# AGENTS.md

This is a Putnami TypeScript server-rendered React web application, run with Bun.

- `bun install` installs it, `bun dev` serves it and restarts on a change under `src/`, `bun test` runs its tests, `bun run typecheck` type-checks it and `bun run build` type-checks it, then builds it.
- Bun runs code with a type error, and `bun test` does not check types: run `bun run typecheck` after an edit. The `tsconfig.json` is strict, and reads such as `process.env['NAME']` need the bracket form.
- Framework reference: `@putnami/<package>/AI.md` under `node_modules`, for each `@putnami/*` package in `package.json`: the project's own `node_modules`, or the workspace root's, where a workspace installs it. <https://putnami.dev/llms.txt> indexes the documentation, each page as Markdown.
- Inside a Putnami workspace, `putnami serve`, `putnami test` and `putnami build` run the same steps.
