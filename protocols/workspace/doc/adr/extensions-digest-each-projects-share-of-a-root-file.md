# Extensions digest each project's share of a root file

## Decision

An extension's workspace adapter lists in `rootShares` the workspace-root
files its runtime shares out, such as `bun.lock`. To key a task on one of
them, core asks the runtime through `<executable> __putnami root-share`, over
the probe's transport: the request carries the file's bytes and the projects
the extension's probe watches the file for, and the answer gives, for each
asked project, the SHA-256 of the part of the file it installs, or says why
the extension cannot for that project; a cause of the file itself, such as
bytes it cannot parse, is said once for the file. Each share is a function of
the file's bytes and its project alone, whatever other projects the request
asks, so core keeps each project's share by the file's digest, asks every
project in one call, and asks again only when the file moves. A project the
extension cannot attribute keys the whole file alone; an extension that does
not list the file, answers the file unattributed, or fails keys every project
on the whole file, as before.

## Why

Core does not read lockfiles, by design, so it keys a task on the whole
lockfile, and a one-line change for one project moves the cache key of every
task of every project that installs from it. Only the extension that owns the
format can tell which part each project installs. A digest keeps that
knowledge in the extension, beside the root-impact comparison that selects
the same projects, and the whole-file fallback keeps today's key wherever no
extension can say.

## What would reopen it

A share no single extension can digest, because projects of several
extensions install one part of the file, or a lockfile too large to send in
one bounded document.
