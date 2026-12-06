# ADR 0001 — One protocol owns the code-host vocabulary, and the Putnami note marker never changes

## Decision

`go.putnami.dev/protocol/codehost` owns the code-host slugs (`github`,
`gitlab`, `generic`), the display vocabulary of each, the public host defaults
and the marker of Putnami's note on a change request. `vocabulary.json` is the
document every reader is held to: the Go package and
`@putnami/codehost-protocol` carry the table in code, and their tests compare
it with the document and one fixture corpus. `protocols/evidence` takes its
slugs from this module.

The marker is `<!-- putnami-observe:summary -->`.

## Why

The slugs travel in evidence documents and in the Cloud console, and copies of
them drifted. Published notes already carry the marker: a reader that looked
for another value would no longer find them, and a writer would post a second
note beside each.

## What would reopen it

A code host whose change-request notes cannot hold an HTML comment. Changing
the marker needs a migration of every published note.
