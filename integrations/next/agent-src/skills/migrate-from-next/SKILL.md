---
name: migrate-from-next
description: Migrate a Next.js App Router app to a Putnami TypeScript project with @putnami/next, route by route, behind characterization tests written against Next.js first, when asked to move a Next.js app to Putnami
---

# Migrate a Next.js app to Putnami

`@putnami/next` adopts a Next.js App Router app as a Putnami project and moves
it to a Putnami TypeScript project one route at a time. Until a route moves,
`putnami build`, `test` and `lint` run the app's own Next.js scripts, so the
app keeps working throughout.

The migration is done when the oracle, the characterization tests written
against the Next.js app, is green against the Putnami app, `putnami
lint,test,build` passes, and no route is left in the Next.js app.
Everything else serves that.

## Order of work

Do the steps in this order. Each names its reference.

1. **Adopt.** At the root of the repository, `putnami init --from next`; in a
   workspace that already exists, add `--apply`. An app at the repository
   root moves under
   `apps/<name>`: commit that move alone, after the package manager's install
   at the root. Run `putnami build,test,lint` once: it runs the app's scripts
   and must pass before anything else moves.
2. **Plan.** List what the app holds: each route handler and its methods,
   page, layout, `"use server"` module, the middleware and its matcher, the
   `next.config` keys, the client modules that read `process.env`, and the
   Vercel and Next.js packages. Give each its row of
   [mapping.md](references/mapping.md), and order them: shared modules,
   auth, middleware, route handlers, server actions, layouts, pages. Read
   the rows with no counterpart first: each is a decision to settle, or a
   gap to accept and say so.
3. **Oracle, on Next.js.** Write or complete the characterization tests and
   get them green against the Next.js app before any change. They reach the
   app through HTTP and the browser only, so they survive the move
   ([oracle.md](references/oracle.md)). Commit: this commit is the start of
   the migration.
4. **Target project.** `putnami projects create <name> --template
   typescript-web --path apps/<name>`, with a name other than the Next.js
   app's directory, then wire it into the package
   manager and the TypeScript settings
   ([tooling.md](references/tooling.md)). Delete the template's example
   pages and its test.
5. **Move, in plan order.** Move each entry's files under the project's
   `src/` and apply its row, with the reference it names, in this order:
   auth ([auth.md](references/auth.md)), middleware
   ([middleware.md](references/middleware.md)), pages and layouts
   ([pages.md](references/pages.md)), services and the rest
   ([services.md](references/services.md)).
6. **Build and run.** `putnami build --projects <name>` lists every type
   error at once; fix them, then build the production executable
   (`putnami build --projects <name> --types --compile`) and run the oracle
   against it. Fix the app, not the oracle: change a test only when it pins
   a duration or a detail no user sees, and say why in the commit.
7. **Finish.** When no route is left in the Next.js app, delete its
   Next.js files (`next.config.*`, `app/`, the middleware), remove `next`
   and the other Next.js and Vercel packages from the manifests (or delete
   the Next.js app's directory once nothing in it is used), and remove the extension with `putnami extensions remove
   @putnami/next`. Then `putnami lint,test,build --impacted`.

## Rules

- Generic decisions come from the references. A construct they do not name
  is a gap: make the smallest change that keeps the oracle green, and record
  it in the commit that makes it.
- Keep the app's behavior, not its implementation: a cookie name, a
  redirect status or an absolute `Location` may change when no user sees
  it.
- A workaround for a current Putnami gap ([gaps.md](references/gaps.md))
  says so in a comment, so that a search finds it once the gap closes.
- Commit each moved entry once the project builds: a broken step is then
  one revert away.
