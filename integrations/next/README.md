# @putnami/next

`@putnami/next` adopts a Next.js app as a Putnami project and helps move it to
a Putnami TypeScript project, one route, one folder or all at once.

- **Adopt**: `putnami init --from next` declares the extension, and each
  directory below the repository root with a Next.js config, a `next`
  dependency and a `build`, `lint` or `test` script becomes an application
  project. `putnami build`, `lint` and `test` run the app's own
  `build`, `lint` and `test` scripts through its package manager, so the app
  keeps working before any route moves. Next.js keeps its own cache. An app
  at the repository root moves under `apps/<name>`, since the workspace root
  is never a project.
- **Plan and migrate**: `putnami next plan` maps each route and file of the
  app to its Putnami counterpart, in the order to move them, lists what has
  none and the files no route reaches, and records an entry ported by hand;
  `putnami next migrate` moves a route handler or a page, a folder of them or
  every one, into the Putnami
  project, with the files beside them, or copies another file the routes left
  on Next.js still use, rewrites the imports the move breaks, adds the
  packages the moved code imports and runs the codemods on it. Both run the
  TypeScript engine under `tools/` with Bun.
- **Agent content**: the extension ships the `migrate-from-next` skill and its
  references, which an agent follows to move the app behind characterization
  tests written against Next.js first.

It is a delegated stack extension: a manifest, the Next.js stack profile
(`profile.json`), the entrypoint of the stack core,
[`tooling/stacks`](../../tooling/stacks/doc/01-design.md#delegated-stacks), the
`run-script` command its steps run, the adoption task `init --from next`
runs first, which moves an app at the repository root under `apps/<name>`, a
workspace sync task that writes each
app's `putnami.json`, and the check that fails `putnami validate` when one is
stale. The core knows Next.js only by the names of its config files and of that
task, for `init --from next`.

See [the reference](doc/01-next.md).
