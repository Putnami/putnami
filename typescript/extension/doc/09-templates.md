# Templates

The TypeScript extension provides three project templates for scaffolding new projects in a Putnami workspace.

## Overview

- Scaffold production-ready project structures with a single command
- Three templates for different use cases: library, API server, and web application
- Templates include source files, test files, and TypeScript configuration
- Template variables (`<%= projectName %>`, `<%= putnamiVersion %>`) are interpolated at creation time

## Usage

```bash
putnami projects create <name> --template <template-name>
```

## Available Templates

### `typescript-library`

A reusable TypeScript library package with exports.

```bash
putnami projects create my-lib --template typescript-library
```

**Generated structure:**

```text
my-lib/
├── src/
│   ├── index.ts              # Library entry point
│   └── hello.ts              # Example module
├── test/
│   └── hello.test.ts         # Example test
├── tsconfig.json
├── putnami.json
└── package.json
```

**package.json:** Sets `main: "src/index.ts"` and `exports: { ".": "./src/index.ts" }`.
No external dependencies. `exports` is the library's public surface: another
project imports the root alone, and `putnami validate` fails an import of any
other path. Add a key to `exports` to publish a subpath; see
[Import boundaries](11-validate.md#import-boundaries).

**Use case:** Shared utilities, domain models, or any reusable code consumed by other workspace projects via `workspace:*` dependencies.

### `typescript-server`

An HTTP API server built on `@putnami/application`.

```bash
putnami projects create my-api --template typescript-server
```

**Generated structure:**

```text
my-api/
├── src/
│   ├── main.ts               # Application bootstrap
│   ├── serve.ts              # Server entry point (./serve export)
│   └── api/
│       ├── get.ts            # GET route handler
│       └── post.ts           # POST route handler
├── test/
│   └── api.test.ts           # API integration test
├── tsconfig.json
├── putnami.json
└── package.json
```

**package.json:** Exports `./serve` pointing to `src/serve.ts`. Depends on `@putnami/application`.
`putnami serve`, the compiled binary and the image all run `src/serve.ts`.

`putnami init <name> --template server` creates a `typescript-server` project.

**Use case:** JSON APIs, backend services, microservices.

### `typescript-web`

A React web application with server-side rendering (SSR) built on `@putnami/web`.

```bash
putnami projects create my-app --template typescript-web
```

In a new workspace, `putnami init --project my-app --template typescript-web`
creates the workspace and this project in one command.

**Generated structure:**

```text
my-app/
├── src/
│   ├── main.ts               # Application bootstrap
│   ├── app/
│   │   ├── layout.tsx        # Root layout, plain HTML
│   │   ├── page.tsx          # Home page
│   │   ├── error.tsx         # Error boundary
│   │   ├── not-found.tsx     # 404 page
│   │   └── (examples)/       # Example pages, a route group
│   │       ├── examples-shell.tsx # Their shell, with @putnami/ui
│   │       ├── counter.tsx   # Interactive client component
│   │       ├── about/
│   │       │   └── page.tsx  # About page, at /about
│   │       └── guestbook/
│   │           ├── page.tsx  # Guestbook page, at /guestbook
│   │           ├── loader.ts # Data loader
│   │           └── action.ts # Form action
├── test/
│   ├── app.test.ts           # Application test
│   └── examples.test.ts      # Example pages test
├── tsconfig.json
├── putnami.json
└── package.json
```

**package.json:** Depends on `@putnami/application`, `@putnami/web`, `@putnami/ui`, `react`, and `react-dom`.

The app's shell, the root layout, the home page and the error and not-found
pages, is plain HTML. Only the example pages under `src/app/(examples)/` use
`@putnami/ui`. The project's README gives the step that removes them, their test
and the package together; the template proof applies that step and checks that
the project still lints, type-checks and passes its tests.

**Use case:** Full-stack web applications with React SSR, file-based routing, loaders, and actions.

### Imports between folders

The `putnami.json` of `typescript-server`, `typescript-web` and
`typescript-web-database` turns on one check of `putnami lint` and `putnami
validate`: a folder of `src/` that has an `index.ts` is imported through it.
Give a folder an `index.ts` and the check holds it; a folder without one stays
open. To turn the check off, remove `imports-through-index` from
`putnami.json`. [Folders of one project](11-validate.md#folders-of-one-project)
gives the details. A project that exists already, or that an import migrates,
gets no check until it adds the line.

### `typescript-web-database`

The shell of `typescript-web` with two small Postgres tables and no example
pages: `putnami init my-app --template web-database` creates it. What changes
together sits in one folder: `src/items/` and `src/tags/` each hold a table
with its inline migration, the service that reads and writes it through its
repository, and the `index.ts` other folders import. `src/app/` holds the pages: the home page lists and adds items, and
`/tags` lists and adds tags, each through a loader and a validated action that
call the service. It is a starting point, to change as the app grows. `test/app.test.ts` serves the
app on an isolated database from `provision()`. It depends on
`@putnami/database` and not on `@putnami/ui`. Its README names the folders to
rename or copy for your own tables.

It is `preview` in the workspace support catalog: its files, the shape of its
table and the wiring of its test may still change before it becomes stable,
and a change to them is named in the release notes.

## Skills for coding agents

When `putnami init` creates a `typescript-web`, `typescript-web-database` or `typescript-server` project, it opts the workspace
into the agent content of this extension (`extension:@putnami/typescript` in
`agentArtifacts`) and writes its app skills under `.agents/skills/` and
`.claude/skills/`, one per common step of an app:

| Skill | Step |
|---|---|
| `putnami-add-page` | A page with its loader and a route parameter |
| `putnami-add-form-action` | A form with the action that validates its POST |
| `putnami-add-table` | A Postgres table with its repository and migration |
| `putnami-test-with-database` | A test against an isolated, migrated database |
| `putnami-build-for-production` | The production build, its start and its image |

A coding agent reads each skill's name and description up front and its body,
at most 4 KB of code and the reference it comes from, only when its step needs
it. A library, or a workspace without a project, opts into none.

The CLI manages the skills like any agent content: `putnami install` writes
the release the lock pins, and `putnami upgrade` follows the extension. A skill
you edit is never overwritten: the upgrade names it and writes no agent content
until you restore the file or move your copy. To customize one, copy it under
another name. A workspace made without these
templates opts in with `putnami extensions install @putnami/typescript`.

## What each template promises

Each template declares its own feature in its `putnami.features.json`:
`typescript/library-template`, `typescript/server-template` and
`typescript/web-template`, each with `tooling/project-scaffolding` as parent.
Its spec states the promise: a project created from it passes the Biome check of
`putnami lint`, the type-check and its own tests, before you edit a line. The
`typescript/templates/proof` project renders each template against this
repository's framework and observes those checks whenever a template or the
framework changes.

## Boundaries

- **Scope**: Scaffolding new project directories with starter files and configuration
- **Out of scope**: Updating existing projects, migrating between templates
- **Dependencies**: Requires the `putnami projects create` command from the CLI
- **Extension points**: None. Templates are static file trees with variable interpolation.
