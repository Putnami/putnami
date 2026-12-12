# A task that reads no extension pin keeps its key across a pin move

## Decision

A task declares `extensionPins: "none"` when it reads and writes no extension
pin. Its key holds the workspace root's `putnami.workspace.json` and
`putnami.lock.json` without the pins. Every other byte of both files stays in
the key, and so does every byte of every other file. A task that does not
declare it keeps every byte, as before.

| File | What a task that reads no pin keys | What it does not key |
|---|---|---|
| `putnami.workspace.json` | every byte, the `extensions` names included | the version constraint of each `extensions` object entry |
| `putnami.lock.json` | every byte, the `extensions` names included | each `extensions` entry: its version, integrities, manifest hash, source and task contract |

```mermaid
flowchart TD
  input["a task input selects a file:<br/>by name, by a glob,<br/>by a workspace pattern or a git: cut"]
  input --> root{"the workspace root's<br/>putnami.workspace.json<br/>or putnami.lock.json?"}
  root -->|"no"| raw["every byte"]
  root -->|"yes"| listed{"an input selector<br/>lists the file?"}
  listed -->|"yes: the extension said it reads it"| raw
  listed -->|"no"| declared{"the task declares<br/>extensionPins none?"}
  declared -->|"no"| raw
  declared -->|"yes"| shape{"a JSON object whose<br/>extensions member has<br/>a known shape?"}
  shape -->|"no"| raw
  shape -->|"yes"| unpinned["every byte but the pin values:<br/>each extensions entry keeps its name"]
```

A pin reaches a task in two ways besides its bytes, and the key holds both.
The build that runs the task reaches its key through the extension's
implementation digest, or its version when it has none (see
[Caching](../10-caching.md#extension-implementation)). The builds of the other
extensions reach a task that reads the project graph of its job context:
they report its project types, its edges and its module-graph edges. Such a task declares a `git:`
input, which makes its key fold the workspace membership, as every task that
keys on the candidate cut already does. A task that reads no graph folds no
membership:

```mermaid
flowchart LR
  pin["pin move:<br/>putnami.workspace.json<br/>putnami.lock.json"] -->|"installs"| build["the build of the<br/>task's extension"]
  pin -->|"installs"| other["the builds of<br/>other extensions"]
  build -->|"implementation digest"| key["task key"]
  other -->|"probe answers: the membership,<br/>for a task with a git: input"| key
  pin -. "read as bytes only by a task<br/>that reads a pin" .-> key
```

The projection keeps the layout of every byte it keeps, so a source-rewriting
task that declares it still keys every edit it could make to the text it
reads. A file whose top level is not one JSON object, or whose `extensions`
member has a shape the projection does not know (a constraint that is not a
string, an array in the lock), keeps every byte. A nested
`putnami.workspace.json`, such as a sample's, is not the root's and keeps
every byte. A root that the workspace names through a symbolic link is
compared by the directory it resolves to, since a `git:` input names its files
under the physical directory Git lists. A file an input selector lists keeps
every byte, even when another pattern of the same task also selects it: the
extension that answers the selector said the task reads it.

CLI contract 35 reads the member, and it raises no floor. A reader below 35
decodes a manifest without the members it does not know, so it keys every
byte of both files: the wider key, never a stale one. A manifest that
declares the member keeps the stamp its other vocabulary requires, so a
workspace whose CLI predates 35 still loads a later `@putnami/sdd` or
`@putnami/cloud`, as contract 26 did for a probe's `self`.

## The first-party tasks

| Task | Reads a pin | Reads the graph | Declares `none` |
|---|---|---|---|
| `@putnami/sdd` `architecture-validate`, `decisions-validate`, `verdict-policy-validate` | no | yes: a `membership` input, `git:putnami.workspace.json` | yes |
| `@putnami/sdd` `specs-ratchet-validate`, `specs-validate`, `recipes-validate`, `project-decisions-validate`, `codeowners-sync`, `docs-links-validate`, `feature-coverage-validate` | no | yes: a `git:` input they already declared | yes |
| `@putnami/sdd` `agent-attribution-validate` | no | no: it reads the squash message and the workspace options | yes |
| `@putnami/sdd` `features-validate` | yes: an evidence source bound at the workspace root records the bytes of every file it covers, these two included | yes | no |
| `@putnami/sdd` `version-pins-validate` | yes: it compares the pins themselves | no: it reads the files that hold a pin and the candidate cut's listing | no |
| `@putnami/cloud` `cloud-validate-config-project` | no | no: it reads its own project's files, the workspace name and the `@putnami/cloud` options | yes |
| `@putnami/cloud` `cloud-image-layers-check` | yes: the warm store layer it verifies holds the extensions the lock pins | no | no |
| `lint-docs` of every language extension (`docslinks.ExtensionPins` of the SDK) | no: it reads links and their targets | yes: `git:**` | yes |
| `@putnami/clientgen` `clientgen-workspace-check` | no: it reads committed sources and manifests | yes: `git:**` | yes |

`TestAPinMoveReKeysOnlyTheFirstPartyTasksThatReadIt` holds the table: each
task that declares `none` keys the membership or is one of the two that read
no graph.

`decisions-validate` read the workspace config's disable list through its
`decisions:workspace` selector, which keyed every byte. The selector no
longer lists that file: its `membership` input keys it, without the pins. A
root decision whose check names the file still makes the selector list it, so
a decision about a pin re-keys the task.

Measured by the same test over every first-party manifest, on a probe
workspace that pins `@putnami/sdd` and `@putnami/cloud`: moving the pin of
either moves the file-input digest of 3 of the 109 cached tasks, the three that
read a pin, against 28 when both files are keyed whole. The 25 that keep their
digest are the sdd and cloud tasks above, the `lint-docs` task each language
extension shares from the SDK, and `clientgen-workspace-check`; each declares
`none`. The test composes each key from the task's declared file inputs only.
The rest of a key moves with a pin only through what the pin installs: the
implementation digest of the moved extension's own tasks, and the membership,
when the new build reports another graph.

The declaring tasks are held to their declaration by behavior, not only by
manifest tests: the sdd steps, the cloud config check and the shared
`lint-docs` each answer byte for byte the same after a pin move.

## Why

A rebuilt extension runtime is byte-reproducible: the published archives of
two canaries differ only in the manifest's version, and moving one pin leaves
each task's implementation digest unchanged. Yet a pin move on Putnami Cloud
re-keyed most of the tasks the moved extensions serve (`cloud` 140 of 145,
`sdd` 49 of 51). Those re-keys come from task inputs that hold the whole workspace config
or lock, where the pin line moved. Those tasks read options and the project
graph, not the pin. Keying the pin twice, once through the implementation
digest and once as bytes, re-ran them after every bump.

The declaration is the task's, because only the task knows what it reads. A
default that dropped the pins from every key would serve a stale hit to a task
that reads one, such as the image layer check or an evidence binding, and to
any third-party task written before the rule. Declaring the members a task
reads instead, as a list of JSON pointers per input, would fit the two files
no better: the tasks above read several members each, and the git: cut has no
place to name them.

Folding the membership into the key of every task that declares `none` was
tried and rejected because the key would then hold facts the task does not
read: the per-project `cloud-validate-config-project` reads its own project,
and its key would move in every project on any project's configuration. A key
holds what its task reads; the `git:` input names the graph where a task reads
it, with the mechanism that already keys it.

A `git:` input has one cost outside a Git work tree: the key cannot list the
candidate cut, so the task runs uncached there, as every task with a `git:`
input already does. `architecture-validate`, `decisions-validate` and
`verdict-policy-validate` were cached in such a workspace before and are not
now; inside a Git work tree, where CI and the remote cache run, nothing
changes.

## What would reopen it

A first-party task that declares `none` and reads a pin, a task that reads the
graph without keying the membership, a pin that lives in another member or
another file, or a fact of another extension's build that a task reads from
its job context outside the membership.
