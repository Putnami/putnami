# Develop with AI assistants

Use AI coding assistants like Claude Code, Codex, Cursor, or GitHub Copilot to build Putnami applications faster. When you initialize a workspace, Putnami inserts one short block into your assistant entrypoints (`AGENTS.md` and `CLAUDE.md`) that teaches tools your project's CLI commands and conventions. Everything else in those files is yours.

## What you get

`putnami init` writes one thing for assistants at the workspace root, and, for an app project, the app skills below:

- **`AGENTS.md` / `CLAUDE.md`** — one delimited Putnami block. A new `CLAUDE.md` is only `@AGENTS.md`; an existing file keeps every line outside the block, and an edited block is preserved, never overwritten
The block is short on purpose. It states:

- **CLI commands** — use `./putnamiw` when present, otherwise `putnami`; never npm, bun, go, pip, or cargo for build, test, lint, install, dependency, or generation work; `lint` rewrites files, and `--fix=false` only checks
- **Selection** — iterate with `--projects <a>,<b>`, and run the gate once with `--impacted` before declaring work complete, plus `--enforce-coverage` when the workspace's extensions declare it
- **Discovery** — discover code through the CLI first: `putnami projects list|describe|owner|deps|why` for the project graph, `putnami context map|pack` to orient, and `putnami <verb> --impacted --dry-run` for what a change affects; file search is for literal text
- **Task pack** — in a workspace that loads the TypeScript extension, first: `putnami context pack --task <name> --project <p>` before writing code for an app task, which prints in one call the page `doc/build-a-<name>.md` of a `@putnami` package the project depends on (`web-app`, `postgres-api`) and the paths of its references
- **Browser tests** — in a workspace that loads the TypeScript extension, `putnami test --projects <p> --e2e`, which serves the project and runs its Playwright suite, one outside the workspace included
- **Service recipe** — in a workspace that loads the Go or TypeScript extension, a link to [Build a Postgres API in Go](/docs/how-to/build-a-postgres-api-in-go) or [in TypeScript](/docs/how-to/build-a-postgres-api-in-typescript), from the template to a running image; for TypeScript, first the copy `@putnami/database` ships at `doc/build-a-postgres-api.md`, under the `node_modules` of a project that depends on it, and the `putnami deps add` command that installs it
- **Framework reference** — in the same workspaces, where each framework package's `AI.md` lives: for TypeScript, a project's own `AGENTS.md` first, then `putnami context pack --project <p>`, which prints the path of each `AI.md` the project depends on, since a workspace installs a project's packages under that project; for Go, the root of each framework module in the Go module cache; and [`/llms.txt`](/llms.txt), which links each page as Markdown and names [`/llms-full.txt`](/llms-full.txt), the TypeScript docs in one file, with its size
- **Recipes** — when the workspace installs the build skill, `.agents/skills/build/references/recipes.md`, whose recipes name their primitives and show their code
- **Skills** — the skills and agents an extension's agent content installs under `.agents/`, `.claude/` and `.codex/` are managed by Putnami
- **Your rules** — read `.agents/constraints.md` when it exists

`.agents/constraints.md` is a file *you* write when you have durable project rules to state; Putnami only reads it. A workspace that kept its rules in `.AI/constraints.md` moves the file with `git mv .AI/constraints.md .agents/constraints.md`.

Putnami does not copy the framework guides into your repository: the app skills hold only the code of each step and point at them.

## App skills

When it creates a `typescript-web`, `typescript-web-database` or `typescript-server` project, `putnami init` also writes the app skills of `@putnami/typescript` under `.agents/skills/` and `.claude/skills/`: one skill per common step of an app, a page with its loader, a form with its action, a table with its repository and migration, a test with a database, and the production build. An assistant reads each skill's name and description up front and its body, the code and the reference it comes from, only at the step that needs it. Putnami manages them like any agent content: `putnami upgrade` follows the extension's release; a skill you edited is never overwritten: the upgrade names it and stops writing agent content until you restore or move it.

## Context, tools, and workflows are separate layers

Putnami onboarding has two independent layers:

| Layer | Drives |
|---|---|
| the Putnami block in `AGENTS.md` / `CLAUDE.md` | the commands, selection rules, and discovery routing the assistant follows; plus your own `.agents/constraints.md` when you write one |
| the agent content of `@putnami/contributor` | repeatable workflows such as planning, implementing, checking, and reviewing |

You need a Putnami workspace (preferably with its pinned `./putnamiw` wrapper)
and a coding assistant that can discover the generated entrypoint or installed
skills. You do **not** need an account with a source host, work-item tracker, or
review service to use the core workflows. Connectors for those services are
optional and are installed only when you want that automation.

An assistant uses `./putnamiw` (or `putnami` when the workspace has no wrapper)
and focused file reads. The pinned Putnami command is authoritative for
discovery, build, test, lint, validation, dependency, and install workflows.
Putnami serves no protocol server and writes no host registration.

Source hosting and work-item tracking are independent choices. A team may use
either, combine services from different vendors, or configure neither. The core
never infers one from the other.

## Agent workflows

Repeatable workflows, such as planning, building, checking and reviewing a
change, come from `@putnami/contributor`. It is in Labs:
[Agent workflows](/docs/labs/agent-workflows) shows how to install it and what
each workflow does.

## Reach the workspace

An assistant reaches the workspace through the CLI:

| Need | Command |
|---|---|
| Orientation | `putnami context map`, `putnami context pack` |
| Projects | `putnami projects list`, `putnami projects describe <project>` |
| Owner of a path | `putnami projects owner <path>` |
| Dependencies | `putnami projects deps <project> [--dependents] [--transitive]` |
| Why a change reaches a project | `putnami projects why <from> <to>` |
| What a change would run, and what the cache serves | `putnami <verb> --impacted --dry-run` |

An earlier Putnami wrote a `putnami` entry to `.mcp.json`. `putnami install` and `putnami upgrade` remove that entry when it is the one Putnami wrote, and delete the file when nothing else remains. An entry you changed stays as you wrote it, with a warning, and a file that does not parse stays untouched.

### Putnami Cloud in a hosted agent session

A hosted agent session (an ephemeral container with no browser) often holds a
workspace machine token in `PUTNAMI_CLOUD_TOKEN`. Sign the person in as well,
so the agent reads what only a person may read:

```bash
putnami cloud login --no-open --output=jsonl
```

The command writes one record before it waits, with `user_code`,
`verification_uri`, `verification_uri_complete` and `expires_in`, so the host
can hand the code to an approver. It exits 0 once the code is approved. From
then on the signed-in session wins over `PUTNAMI_CLOUD_TOKEN` for every
`putnami cloud` command, and `putnami cloud whoami` names the credential in
use. `whoami`, `status`,
`login` and `logout` start no job, and a build whose cache credential cannot
write says so once instead of warning on every task.

When the person's MCP connection approves the code, the session is delegated
to the agent for one workspace: `putnami cloud whoami` reports it as signed in
through an MCP connection, on delegated routes only. A command whose route the
delegated session does not admit says so and names the MCP read tool that
reads the same data, such as `query_logs` or `list_runs`. A delegated session
mints no registry token: package installs keep the machine's existing registry
credentials, and `putnami cloud token --for npm|go|oci|put` says why it prints
none.

## Polyglot workspaces

If you add extensions after the initial setup, regenerate the guidance block and the managed skills:

```bash
putnami extensions install @putnami/go
putnami context generate
```

`context generate` keeps an edited block and reports it. To restore the block,
run `putnami context generate --force`; it never touches text outside the block.


## Orient in a project with agent context

When an assistant (Claude, Codex, or any other tool) needs to understand a single project — where its composition roots are, which contracts and capabilities it exposes, which source is worth reading first, and how it is tested — Putnami can hand it those framework-owned facts directly instead of making it enumerate the repository.

### `putnami context pack`

```bash
putnami context pack --project <project-id>
putnami context pack --output=json
```

`context pack` aggregates one project's facts **by reference** and prints the document: identity and dependency graph, composition roots (application main, describe entrypoint), capability/contract/infra/migration references (path + digest), representative source **ranges** (never file content), a tests section (conformance packs or a machine-readable absence reason), adjacent docs, and a config-schema reference. After each document it lists the `AI.md` of every `@putnami` package the project depends on, with a token estimate, so an agent reads the framework reference it needs and no other. Omit `--project` to print every project's document. `--output=json` returns the documents as data, and those `AI.md` files as `references`.

It writes no file. The document embeds content digests and the workspace revision, so a stored copy would churn on every commit and go stale behind the code. Every run builds it again from the working tree.

### `putnami context pack --task`

```bash
putnami context pack --task web-app --project <p>
```

For a task, the pack prints content instead of references, in one call under 15 KB: the page `doc/build-a-<name>.md` of a `@putnami` package the project depends on, whole, then the `AI.md` and guides of each `@putnami` package it depends on and the skills installed under `.agents/skills`; a page that alone exceeds the bound prints whole, without them, with a warning. `web-app` is the page of `@putnami/web`, `postgres-api` the page of `@putnami/database`, so the task follows the installed version of the package. Without `--project`, it reads the one project whose packages ship the page. A task no package ships lists the tasks they ship. `--output=json` returns the task, the project, the page's path and bytes, and the printed content. `putnami init` names this command first in the brief it ends with, and the guidance it writes makes it the first step.

### `putnami context pack --files`

```bash
putnami context pack --files sites/putnami.dev/putnami.json,go/framework/parallel/parallel.go
putnami context pack --impacted
```

For a change, the pack prints only the checks that apply to the files it touches, and no document: each decision whose check reads one of them, with the check; each requirement a test of the file, or the file's own test, proves, with its checks and, for a threshold requirement, its budget; and, for a dependency declaration such as `go.mod`, `package.json` or `putnami.json`, the architecture domain of its project and the domains it may depend on. Each section names the command that runs its checks, `putnami validate-workspace` or `putnami test --projects <p>`, and lists at most a fixed number of entries, then counts the rest. `--impacted` reads the files the change carries against `--baseline`. A file no check binds prints one line that says so. `--output=json` returns the same entries, each with a stable `key` and its `line`.

When the workspace installs the `@putnami/contributor` agent hooks, Claude Code receives the same lines after each `Edit`, `Write`, `MultiEdit` or `NotebookEdit`, for the edited file, each check once per session.

## Say what you want built, once

Framework facts tell an assistant how your project is composed; they never say what a change is *for*. That is what a spec holds — intended outcomes, non-goals, and the sentences your team agreed to — in one small, strictly validated file per feature. See [Write a feature spec](/docs/labs/spec-driven-development/write-a-feature-spec).

## Prompt recipes

Here are prompts that work well with AI assistants in a Putnami project.

### Web applications (typescript-web)

**Pages and routing:**

- "Add a page at /dashboard that shows a welcome message"
- "Add a page at /users/[id] that displays user details"
- "Add a layout for the /admin section with a sidebar navigation"

**Data loading:**

- "Add a loader to the dashboard page that fetches stats from /api/stats"
- "Add a loader to /users/[id] that fetches user data by ID"

**Forms and actions:**

- "Add a form on /settings that lets users update their name and email"
- "Add a contact form at /contact with name, email, and message fields"

**API endpoints:**

- "Add a /api/users REST API with GET (list) and POST (create) endpoints"
- "Add a GET /api/users/[id] endpoint with UUID validation"
- "Add pagination with page and limit query params to GET /api/tasks"

### API services (typescript-server)

- "Add CRUD endpoints for a tasks resource with UUID ids"
- "Add request validation to the POST /api/tasks endpoint — require name (string) and priority (int)"
- "Add a GET /api/health endpoint that returns the server version"
- "Add an endpoint that accepts file uploads"

### Database and persistence

- "Connect to PostgreSQL and create a users table with id, name, and email"
- "Add a tasks table with id, title, done status, and created date"
- "Create a repository for the users table with find-by-email support"

### Authentication

- "Add OAuth2 authentication and protect the /dashboard route"
- "Add session-based auth with a login page"

### Go services (go-server)

- "Add a /health endpoint that returns JSON"
- "Add CRUD handlers for a tasks resource"
- "Add request logging middleware"

### Python services (python-server)

`python-server` is experimental and explicit opt-in. It is not a default path
and has no Go or TypeScript parity promise; first run
`putnami deps add @putnami/python`, then create it with
`putnami projects create <name> --template python-server`.

- "Add a /tasks endpoint with GET and POST methods"
- "Add a Pydantic model for task validation"

## Customizing shared AI rules

Create `.agents/constraints.md` to add project-specific rules. The Putnami block already tells assistants to read it when it exists, and Putnami never writes or overwrites it, so the file stays entirely yours.

Good things to add:

- **Business rules** — "Tasks belong to projects. A user can only see tasks in their projects."
- **Naming conventions** — "Use camelCase for TypeScript, snake_case for database columns."
- **Architecture decisions** — "This app uses a modular architecture. Each module has its own api/, web/, and data/ directories."
- **External dependencies** — "We use Stripe for payments. The API key is in the STRIPE_API_KEY env var."

## Tips for effective prompting

1. **Be specific about resource names** — "Add a users endpoint" works better than "add an endpoint"
2. **Mention validation requirements** — "name is required, email must be valid" helps the AI use the right schema types
3. **Reference sample projects** — For complex patterns, point the AI to `typescript/samples/13-fullstack-app` or other samples
4. **Start simple, iterate** — "Add a page at /dashboard" then "Add a loader that fetches user stats" works better than one giant prompt
5. **Use `putnami serve` to verify** — After changes, run the app and check the result
