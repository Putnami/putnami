# ADR 0001 — Job context version 2 members are optional, and a version 1 document may not carry them

## Decision

The orchestrator writes the job execution context and an extension subprocess
reads it. A document without `protocolVersion` is version 1, and that absence
is the only discriminator. A version 2 member may be optional, never
unconstrained: when present it is validated (absolute paths, staging roots
that neither nest nor coincide, an `identity.key` that agrees with its
structured members, extension-namespaced `project.metadata`, object-valued
`workspace.options`). A version 1 document that carries a version 2 member is
refused (`job.unexpected_field`).

Consumers are lenient: `Parse` and `ParseFile` ignore unknown fields. Producers
and conformance are strict: `ParseStrict` and `ParseAndValidate` refuse them.
The version 1 corpus in `fixtures/valid` is frozen, and new members live in
`fixtures/v2/`. Removing a version 2 member, or a runtime input name the
context carries, is breaking.

## Why

The CLI and an extension binary release independently, and a recorded context
may be read long after it was written. A version 1 consumer that ignored a
member a version 2 consumer trusts would act differently on the same bytes.
Other SDKs validate against the version 1 corpus, so changing it breaks parsers
this repository does not own.

## What would reopen it

A change no optional member can express, which opens version 3.
