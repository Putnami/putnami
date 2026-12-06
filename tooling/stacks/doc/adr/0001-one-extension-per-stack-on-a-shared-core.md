# ADR 0001 — Each stack ships as its own extension on a shared core

## Decision

Each stack that Putnami runs through a stack profile ships as its own
extension, named after its stack and kept in its language root:
`@putnami/rust`, `@putnami/php`, `@putnami/java`, `@putnami/swift`,
`@putnami/dart`, `@putnami/dotnet` and `@putnami/ruby`. A workspace declares
the extension of its stack by that name, and a project overrides the stack's
profile in its own `putnami.json`, under that extension's option namespace.

Each of these extensions is a manifest, an embedded stack profile and a call
to the shared core, `go.putnami.dev/tooling/stacks`, which answers the
workspace probe, resolves the profile with the project's override, answers
the input selectors and runs the tasks. The design is in
[the design note](../01-design.md).

## Why

A team looks for its stack under the stack's own name, and its options stay
where they are if that stack later gets a full extension. One generic
extension for every stack would hold every project's options in one namespace
and move them on that day. Writing each stack as a full extension instead
would repeat the probe, the selectors, the runner and the report reading for
every stack; the core writes them once.

The extension names and their option namespaces are what an adopting
workspace commits, in its declarations and in each project's `putnami.json`:
renaming or merging them changes the files of every adopter.

## What would reopen it

A stack whose builds neither a profile nor the core's hooks can express, or a
decision to stop publishing the stacks under their own names, which needs a
migration of every adopting workspace.
