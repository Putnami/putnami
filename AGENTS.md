# AGENTS.md

<!-- putnami:guidance v2 begin sha256:53077a89718a72509d66ee9f7dbd2ad163ecb2d7c915ae53e6131b053b433f4d -->
This is a Putnami workspace.
- Build, test, lint, install, add dependencies, and generate with `./putnamiw` when present, otherwise `putnami`. Never call npm, bun, go, pip, or cargo directly for those. `lint` rewrites Go, TypeScript and Python files: to only check, as beside a running `serve`, pass `--fix=false`.
- While iterating, select the projects you changed with `--projects <a>,<b>`; unlike `--impacted`, it skips every project that depends on them. Before declaring work complete, run `putnami lint,test,build,validate --impacted --enforce-coverage` once, when feasible.
- Discover code through the CLI, then grep: `putnami projects list|describe|owner|deps|why` for the project graph, `putnami context map|pack` to orient on the workspace or a project, and `putnami <verb> --impacted --dry-run` for what a change affects and which of its tasks the cache serves. Use grep for literal text.
- Before you write code for an app task, run `putnami context pack --task <name> --project <p>` first: one call prints the page `doc/build-a-<name>.md` of a `@putnami/*` package the project depends on, such as `web-app` of `@putnami/web` or `postgres-api` of `@putnami/database`, then the paths of its references; an unknown name lists the tasks the project's packages ship.
- Browser tests: `putnami test --projects <p> --e2e` serves the project, on a fresh database when it has one, and runs the Playwright suite of its `playwright.config.ts`, also one whose `testDir` is outside the workspace. Never start Playwright by hand.
- To build an HTTP API with Postgres, follow https://putnami.dev/docs/how-to/build-a-postgres-api-in-go (Go) or `doc/build-a-postgres-api.md` of `@putnami/database` (TypeScript, published at https://putnami.dev/docs/how-to/build-a-postgres-api-in-typescript), under the `node_modules` of a project that depends on it, which `putnami deps add @putnami/database --projects <p>` makes: the template, the framework docs, the database, migrations, tests and the Docker image.
- Framework reference: a project's own `AGENTS.md` first, when it has one, then `putnami context pack --project <p>`, which prints the path of the `AI.md` of each `@putnami/*` package the project depends on, with token estimates; each package ships its guides beside it, under `doc/`; the Go framework modules ship an `AI.md` at their root, in the Go module cache. https://putnami.dev/llms.txt indexes the docs, each page as Markdown.
- Before a common task (an endpoint, a table, a page, a migration, a client), read `.agents/skills/build/references/recipes.md`: each recipe names its primitives and shows its code.
- Skills and agents that an extension's agent content installs under `.agents/`, `.claude/` and `.codex/` are managed by Putnami. To customize one, copy it under another name; edited managed files are preserved and reported, never overwritten.
- Read `.agents/constraints.md` when it exists.
- Settled decisions are recorded one per file in `decisions/<id>.json`: the root `decisions/` binds every project, a project's own binds that project. Read the decision before you change a settled choice. A decision binds through its check: a change that does better changes its file in the same pull request, with the evidence. Record a new decision in a new file named by a slug id, only with a check that holds it.
<!-- putnami:guidance v2 end -->

No commit, pull request, comment or document names an agent, a model or a session link.
