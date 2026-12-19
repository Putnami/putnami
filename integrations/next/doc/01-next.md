# Run a Next.js app with Putnami

`@putnami/next` turns a Next.js app into a Putnami project whose build, lint
and test run the app's own scripts. The app keeps working while you move it to
a Putnami TypeScript project, route by route, with the `migrate-from-next`
skill the extension ships.

## Adopt it

At the root of the repository, where the app's `next.config` lies:

```bash
putnami init --from next
```

`init` writes a workspace that declares `@putnami/next`, installs it, opts the
workspace into its agent content, and runs `putnami projects sync`. In a
workspace that already exists, `putnami init --from next` previews what it
would declare, and `--apply` writes it; opt into the skill with
`extension:@putnami/next` in `agentArtifacts`.

Each directory that holds a `next.config.js`, `.mjs`, `.cjs`, `.ts` or `.mts`
and a `package.json` that depends on `next` becomes an application project,
named by its package name.

The workspace root is never a project, so `init --from next` first moves an
app that sits at the root of the repository under `apps/<name>`, `<name>` being
its package name without a scope; a rerun with `--apply` does the same. It
moves every root entry but the repository's own files (Git, CI and editor
settings, `README.md`, the license), the lockfiles, the package manager's
workspace files and patches, the toolchain pins, the code owners and
Renovate, changesets and Git hook settings, the `putnami.*` files and what Putnami
and the agent hosts write, and the directories that hold a `package.json`, a
`putnami.json` or a `putnami.extension.json` at any depth: another package or
project of the repository. An app that is also the root of its package
manager's workspace is not moved: move it by hand. The app gets a copy of the
root `.gitignore`, whose patterns anchored at the root would no longer reach
it. It then writes a root
`package.json` with the app's `packageManager`, `engines`, `overrides`,
`resolutions` and `pnpm` settings, and lists `apps/<name>` as the workspace's
member: in its `workspaces`, or under pnpm in the `packages` of
`pnpm-workspace.yaml`. Under Yarn, an app without a `version` gains
`"version": "0.0.0"`, which Yarn classic requires of a member. A
`pnpm-workspace.yaml` in a form the move does not edit, such as one with a
directive or a flow mapping, stops init and asks you to move the app by hand. In a workspace that already declares `@putnami/next`, a
rerun of `init --from next` without `--apply` reports the move and writes
nothing. Run the package manager's install at the root afterwards, and commit
the move alone. When
`apps/<name>` exists, init stops and asks you to move the app by hand.

A directory whose `putnami.json` names other extensions is left to them: a
project you create for the migrated app is not adopted.

## What each command runs

| Command | Runs |
|---|---|
| `putnami build` | The app's `build` script |
| `putnami lint` | The app's `lint` script |
| `putnami test` | The app's `test` script |

Each runs in the app's directory with its package manager: the
`packageManager` field of the nearest `package.json` that has one, else the
manager of the nearest lockfile (`pnpm-lock.yaml`, `yarn.lock`, `bun.lock`,
`package-lock.json`), looking up to the workspace root, else npm. Before it,
the task checks that `node` runs. The package manager resolves `next` as the
script would, from the app's own `node_modules` or a hoisted one: install the
app's dependencies with its package manager first.

An app without one of the scripts runs nothing for that command, and the sync
disables it in the app's `putnami.json`. An app with none of the three is no
project. Putnami caches no result: Next.js
keeps its own cache, and the task always runs.

## The sync and validate

`putnami projects sync` writes in each app's `putnami.json` the extension, the
`next` tag, `disable.jobs` for each missing script, and, for an app below the
workspace root, the root lockfile as a file that selects it.
When an app goes, such as once its Next.js config is deleted at the end of a
migration, the sync removes the extension, the tag, the jobs and the file
patterns from its `putnami.json`. A `package.json` that cannot be read beside a
Next.js config fails the sync, naming the file.
`putnami validate` fails with `next.sync_stale` when a sync would change one,
such as after a script is added: run `putnami projects sync` and commit the
result.

## Migrate the app

The `migrate-from-next` skill gives the order of work: write characterization
tests against the Next.js app first, create the Putnami project, move the
routes, then run the same tests against the Putnami app. Its references map
each Next.js construct to its Putnami counterpart for the current release, and
list what has none.

When no route is left on Next.js, delete the Next.js files and remove the
extension with `putnami extensions remove @putnami/next`.
