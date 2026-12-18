# AGENTS.md

A Putnami TypeScript server-rendered React web app, run with Bun.

## Commands

One rule picks the command: inside a Putnami workspace (a parent holds `putnami.workspace.json`), run `putnami` (`./putnamiw` when the workspace root has it) and never `bun install`, `bun test` or `bun run build`; outside one, run the Bun scripts. `<p>` is this project's name in `putnami projects list`.

| Step | In a workspace | Outside one |
|---|---|---|
| Install | `putnami install` | `bun install` |
| Add a package | `putnami deps add <package> --projects <p>` | `bun add <package>` |
| Serve, restart on a change under `src/` | `putnami serve <p>` | `bun dev` |
| Test | `putnami test --projects <p>`: a throwaway Postgres, or the server `PUTNAMI_TEST_PG_URL=<url>` names, never `DATABASE_URL` | `bun test` |
| Type-check | `putnami build --projects <p>` | `bun run typecheck` |
| Production executable | `putnami build --projects <p> --types --compile` | `bun run build` |

A test runner takes the `127.0.0.1` address `putnami serve <p>` prints: Node does not resolve `.localhost` names, and localhost:3000 is an index of the members unless `--port 3000`.

Bun runs code with a type error, tests included: type-check after each edit. The `tsconfig.json` chain adds `noImplicitOverride`, `noPropertyAccessFromIndexSignature` (read `process.env['NAME']`), `noImplicitReturns` and `noFallthroughCasesInSwitch` to `strict`; moved code can turn one off in this project's `tsconfig.json`.

The production executable is `.putnami/out/<path>/~build/compile/serve.bundled-<os>-<arch>` under the workspace root, `<path>` this project's directory (`dist/serve.bundled-<os>-<arch>` outside one). Start it from here, beside its client files: `NODE_ENV=production PORT=8080 <executable>`.

Files of the project's `public` folder are served only once `src/main.ts` adds `staticFiles()` from `@putnami/application`, as `.use(staticFiles())`.

## Start here

Run `putnami context pack --task web-app --project <p>` first: it prints `node_modules/@putnami/web/doc/build-a-web-app.md`, which builds a server-rendered app from a table to its tests, with its code, then this project's references. Outside a workspace, read it.

Skills per step: `.agents/skills/putnami-*`. Each `@putnami/*` package ships an `AI.md` and guides under `doc/`: `putnami context pack --project <p>` prints where.
