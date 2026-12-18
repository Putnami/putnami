# Extensions digest each project's share of a root file

## Decision

An extension's workspace adapter lists in `rootShares` the workspace-root
files its runtime shares out, such as `bun.lock`. Core asks the runtime
through `<executable> __putnami root-share`, over the probe's transport: the
request carries the file's bytes and the projects the extension's probe
watches the file for, and the answer gives, for each asked project, the
SHA-256 of the part of the file it reads, or says why the extension cannot
for that project; a cause of the file itself, such as bytes it cannot parse,
is said once for the file. Each share is a function of the file's bytes and
its project alone, whatever other projects the request asks, so core keeps
each project's share by the file's digest, asks every project in one call,
and asks again only when the bytes move.

Core derives both uses from that one answer:

- a task keys on its project's share instead of the whole file;
- `--impacted` asks the shares of the file at the diff base and in the tree,
  and drops a project's claim on the file only when every extension that
  watches the file for it gave the same digest on both sides.

A project the extension cannot attribute keys the whole file and is
selected; an extension that does not list the file, answers the file
unattributed, or fails keys every project on the whole file and selects
every project it watches the file for, and the run says why. A file the diff
base or the tree lacks selects every project that watches it.

## Why

Core does not read lockfiles, package manifests or module workspaces, by
design, so without an answer it keys a task on the whole file, and a
one-line change for one project moves the key of every task of every project
that reads it and re-runs the whole workspace under `--impacted`. Only the
extension that owns the format can tell which part each project reads.

An earlier contract asked a second call, `rootImpact`, which projects a
change reaches. Two answers to one question could disagree: a project could
be selected while its key stayed, or keep its selection out while its key
moved. One digest per project makes the key and the selection agree by
construction, and an extension implements one call. A state digest cannot
tell a removed entry from one that was never there, so core, which owns
`putnami.workspace.json`, keeps every project that watches it when an
`includes` entry was removed: a project it held leaves the graph its
dependents read. The workspace root project reads the whole file and is
never asked.

## What would reopen it

A share no single extension can digest, because projects of several
extensions read one part of the file, or a file too large to send in one
bounded document.
