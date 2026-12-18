# Extensions answer which projects a root-file change reaches

## Decision

An extension's workspace adapter lists in `rootImpact` the workspace-root
files its runtime compares, such as `bun.lock` or `go.work`. When
`--impacted` sees one of them change, core asks the runtime through
`<executable> __putnami root-impact`, over the probe's transport: the request
carries the file's bytes at the diff base and the projects the extension's
probe watches the file for, and the answer names the ones that read a changed
part, or says why the extension cannot attribute the change. Core drops a
project's claim on the file only when every extension that watches the file
for it answered and none attributed the change to it. An extension that does
not list the file, answers it unattributed, or fails keeps every project it
watches the file for, and the run says so.

## Why

Core does not read lockfiles, package manifests or module workspaces, by
design, so without an answer a one-line change to one of them reaches every
project that watches it, and adding one dependency to one project re-runs the
whole workspace. Only the extension that owns the format can tell which
project reads which part. A comparison keeps that knowledge in the extension,
as the pin and runtime comparisons do, and the fallback keeps today's wider
selection wherever no extension can say.

## What would reopen it

A root file that no single extension can attribute, because projects of
several extensions read one changed part of it, or a lockfile too large to
send in one bounded document.
