# Version pins

A workspace writes the Putnami version it builds with in several files.
`putnami upgrade` writes the workspace file with the lock, the root
`package.json` and `go.work`; a pin moved by hand, or a copy in a member
manifest that upgrade never moves, leaves them apart. `putnami validate` checks
that every pin names one version.

`@putnami/dev` declares the check as the one step of its `validate` command,
`validate~@putnami/dev~version-pins`, which runs once per run
(`workspace-once`). Every language extension depends on `@putnami/dev`, so
every workspace that loads one runs it, whether or not it adopts spec-driven
development. The language extensions run every other `validate` step.

## What it compares

| Pin | Places compared |
|---|---|
| An extension or template that `putnami.workspace.json` pins to an exact release | That release and the one `putnami.lock.json` records |
| An `@putnami/*` npm package pinned to an exact version | `dependencies`, `devDependencies`, `optionalDependencies`, `peerDependencies`, `overrides`, `resolutions`, `catalog` and `catalogs` (also under `workspaces`) of every `package.json` |
| A `go.putnami.dev` module replaced with a version | The `replace` of `go.work` and of the `go.mod` of each module `go.work` uses |

| Situation | Result |
|---|---|
| Every pin names one version, or the workspace pins nothing | Passes |
| A range, a channel, `latest`, an empty constraint, a local path, `workspace:*` or `catalog:` | Not a pin: passes, so a source workspace passes |
| An exact pin the lock does not record yet | Passes: `putnami install` records it |
| Two packages or modules at two different builds | Passes: a channel resolves each one on its own |
| A `go.mod` `require` that differs from the `go.work` replace | Passes: in a `go.work` workspace the replace decides |
| One pin at two versions | Fails with `dev.version_pins_disagree` at the first file, naming each place and version |
| A file that holds pins and does not parse | Fails with `dev.version_pins_unreadable` at the file, without the rule |

Each conflict names the step that aligns its kind of pin, and the failure
ends with the rule:

| Pin | Step |
|---|---|
| Extension | `putnami extensions install <name>@<version>`, or `putnami upgrade --extensions` |
| Template | `putnami templates update`, or `putnami upgrade --extensions` |
| npm package | Reference it with `catalog:` in the member manifests, or drop their pin: `putnami upgrade --deps` moves the root pin only |
| Go module | Drop its replace from each `go.mod`: `go.work` overrides it, and `putnami upgrade --deps` moves the `go.work` replace only |

```text
version pins: 1 pin(s) name more than one version:
  extension @putnami/go: putnami.lock.json#extensions pins 0.6.3-20261209155402-4bc47363c, putnami.workspace.json#extensions pins 0.6.3-20261211102706-996340e23
    Run `putnami extensions install @putnami/go@<version>` to keep one release, or `putnami upgrade --extensions`: each writes putnami.workspace.json and putnami.lock.json together.
Pins move only through `putnami upgrade`; do not edit a pin by hand.
```

An npm version with fewer than three numeric parts, such as `0.7`, is a
range, not a pin. A `package.json` that does not parse fails only when it
names an `@putnami/` package; a symbolic link is not read. Catalogs in
`pnpm-workspace.yaml` are not read.

The step reads no network. Inside a Git work tree it lists the `package.json`
files from the candidate cut its job context carries, so an ignored manifest
is neither read nor judged, and it never enters `.gen`, `.git`, `.putnami`,
`dist`, `node_modules`, `out`, `testdata` or `vendor`. The rule is the
requirement `version-pins-agree` of the
[development-verbs specification](../specs/development-verbs.json).

## Caching

```json
"inputs": {
  "root": { "from": "project", "files": ["putnami.workspace.json"] },
  "candidateFiles": { "from": "runtime" },
  "pins": { "from": "workspace", "files": ["putnami.workspace.json", "putnami.lock.json", "go.work", "package.json", "**/package.json", "**/go.mod", "!**/.gen/**"] }
}
```

The step compares the extension pins, so it does not declare
`extensionPins: none`: its key holds `putnami.workspace.json` and
`putnami.lock.json` whole, and moving a pin runs it again. Each pattern
spells out the file name, and the key folds the listing of the candidate cut.
The `root` port names the root's own manifest only so that the project side of
the key is not empty: an empty side keys every file under the root, so a README
or spec edit would re-run the step.

## Exit codes

A pin that names two versions and a file that holds pins and does not parse
exit 2, the usage class of an invalid configuration. A job context that names
no workspace root exits 2 as well.
