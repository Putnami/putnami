# ADR 0001 — One self-reported change evidence document, whose version 1 changes only by addition

## Decision

The change evidence document carries one change: its subject (code host,
repository keyed by host and numeric project id when the host has one, commit,
base, change request), its CI run, the changed files, the components they
belong to and the components that depend on them, tests and coverage per
component, the dependency changes read from lockfiles, and the reader
diagnostics. It carries no verdict and no trust claim: whatever produced it, a
reader treats it as self-reported. It is strict, internally consistent and
bounded: unknown members fail closed, every reference resolves, every count
adds up and every list has a cap. Ecosystems stay open slugs.

Version 1 changes only by addition: a new optional member of a closed object, a
new value of a closed vocabulary, a looser bound, or a validation rule that
refuses no document version 1 accepted. Anything else opens version 2. A
reader updates before its producers write an addition. `fixtures/v1/` keeps a
frozen copy of the promised schema and frozen documents pinned by digest, and a
test holds the current schema and the strict reader's bounds to them.

## Why

Teams that keep their own CI produce the document in a job this repository
does not run, inside the open-source CLI, so source code never leaves the job;
Putnami Cloud or any other reader receives the summary. Adopters keep the
document as a CI artifact and build readers on it, so a document written today
must stay valid in every later release of version 1.

## What would reopen it

A change the addition rule cannot express, which opens version 2 with a read
window or a migration.
