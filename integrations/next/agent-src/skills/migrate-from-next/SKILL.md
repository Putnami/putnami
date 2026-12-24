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
lint,test,build` passes, and `putnami next plan` reports no route left on
Next.js. Everything else serves that.

## Order of work

Do the steps in this order. Each names its reference.

1. **Adopt.** At the root of the repository, `putnami init --from next`; in a
   workspace that already exists, add `--apply`. An app at the repository
   root moves under `apps/<name>`: commit that move alone, after the package
   manager's install at the root. Keep the migration's notes in `migration/`
   at the root: the move leaves that folder where it is. Do what the report
   leaves to edit, and check what it cannot see
   ([tooling.md](references/tooling.md#after-the-adoption)). Run `putnami
   build,test,lint` once: it runs the app's scripts. A check that fails must
   fail the same way on the commit before the adoption: note it, and go on;
   any other failure comes from the move, and is fixed first.
2. **Oracle, on Next.js.** Write or complete the characterization tests and
   get them green against the Next.js app before any change. They reach the
   app through HTTP and the browser only, so they survive the move
   ([oracle.md](references/oracle.md)). Commit: this commit is the start of
   the migration.
3. **Target project.** `putnami projects create <name> --template
   typescript-web --path apps/<name>`, with a name other than the Next.js
   app's directory, then wire it into the TypeScript settings
   ([tooling.md](references/tooling.md)). Delete the template's example
   pages and its test. Its `layout.tsx`, `not-found.tsx` and `error.tsx`, as
   long as nobody edits them, give way to the app's when `migrate` ports
   those. Its extension installs the Bun the next two commands
   run with.
4. **Plan.** `putnami next plan --to apps/<name> --md migration-plan.md`. It
   lists each route, page, layout, server action, middleware, auth and
   shared module with its Putnami path and its row of
   [mapping.md](references/mapping.md), in the order to port them, whether
   each is ported, and the guided steps each needs; then the `next.config`
   keys with their counterpart, and the files no entry reaches, by kind
   ([services.md](references/services.md#files-no-route-reaches)). Read "No
   counterpart" first: each line is a decision to settle, or a gap to accept
   and say so. An entry ported by hand, such as auth, is recorded with
   `putnami next plan --ported <file>`, in `next-ported.json` beside the
   app, and then reads ported.
5. **Port.** `putnami next migrate <what> --to apps/<name>` prints the moves
   and the diff; run it again with `--apply`. `<what>` is the app directory,
   `src/app` or `app`, which moves every route handler, page and layout in one
   run; `route` or `page`, for every entry of that kind; a folder; or one route
   or file, to go step by step. Never loop over the
   entries of the plan. What cannot move, such as an intercepting route, stays
   and is listed under "Not carried". A route handler or a page moves: it leaves the
   Next.js app, with the files beside it, its tests included, that nothing
   left in the app imports. Every other entry, a shared, auth or action module, the
   middleware or a layout, is copied, since the routes left on Next.js still
   use it: its row then reads ported, and its Next.js copy goes in step 8. A
   shared module needs no command of its own: the first entry that imports
   it copies it. Migrate copies the modules what it ports imports that the
   project lacks, each at one place whichever move copies it, rewrites the
   imports the move breaks, the project's imports of a moved file included,
   adds the packages the moved code imports to the project's `package.json`
   ([tooling.md](references/tooling.md)), and runs the codemods; `putnami
   lint --projects <name>` formats what they wrote, and `putnami install`
   installs what it added. It names the files left in the app that import a
   moved file: move them next. Run the oracle against the Putnami app, which
   forwards to the Next.js app what it does not serve yet
   ([oracle.md](references/oracle.md#during-the-move)).
   It prints what it did under "Done", and under "Left by hand" each step
   that is left, once, in the run that writes the file; it leaves out what
   the project settles already, such as a value `conf/.env.yaml` declares
   public. Do what it lists as left by hand with the reference each line names: auth
   ([auth.md](references/auth.md)), middleware
   ([middleware.md](references/middleware.md)), pages and layouts
   ([pages.md](references/pages.md)), services and the rest
   ([services.md](references/services.md)).
6. **Build and run.** `putnami build --projects <name>` lists every type
   error at once; fix them, then build the production executable
   (`putnami build --projects <name> --types --compile`) and run the oracle
   against it. Fix the app, not the oracle: change a test only when it pins
   a duration or a detail no user sees, and say why in the commit.
7. **Carry the rest.** When `putnami next plan` reports no route left,
   `putnami next migrate --rest --to apps/<name>`, then with `--apply`. It
   copies every file of the app no route or page reaches: unit tests, scripts,
   database files, `public/`, tool configs, with the `package.json` scripts
   that do not run Next.js and the packages they run. It names each file it
   leaves, and why ([services.md](references/services.md#files-no-route-reaches)).
   What the build script ran before `next build` runs before `putnami build`
   ([services.md](references/services.md#steps-before-the-build)).
8. **Finish.** When nothing is left to carry, move any
   part of the oracle still in the Next.js app's directory to the root,
   beside the suite the adoption kept there, edit the lines of that suite
   `--rest` listed, then delete its Next.js files
   (`next.config.*`, `app/`, the middleware, and the shared, auth and action
   modules the project holds copies of: the plan reads them ported), the
   bridge middleware and `next-ported.json`, remove `next`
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
- Commit each run once the project builds: a broken step is then one revert
  away. Every `migrate` is idempotent: a moved route or page is no
  entry of the plan any more, a copied entry reads ported, which means its
  counterpart exists, not that it left Next.js, and a copied module is not
  copied twice.
