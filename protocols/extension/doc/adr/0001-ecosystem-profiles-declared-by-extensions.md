# ADR 0001 — Extensions own ecosystems, and the CLI names none

## Decision

An extension declares each ecosystem it publishes to as a profile under
`ecosystems` in `putnami.extension.json`: its id, the coordinate and version
rules a release set and a registry enforce, its channel model, the JSON schema
of its entry in the workspace `registries` section, and the command that
publishes it. A profile has exactly one owner. Another extension that publishes
to the ecosystem lists it under `uses` and never redeclares it; resolution
refuses a second owner, even an identical copy, and a `uses` entry nothing
declares.

The CLI builds its ecosystem list from the installed extensions and the
built-in profiles of the extension SDK. No ecosystem name appears in the CLI,
the release-set protocol or the distribution backend: a publish job reports
each artifact it produced, and the release set reads it through the profile.

## Why

Adding a language must take a manifest, a publish job and a registry, never a
change to the CLI or to the protocols every published extension and release
set depends on. Only the extension knows its ecosystem's coordinates, versions
and registry configuration, and one owner per profile keeps the release set
and the registries validating a coordinate with the same rules.

## What would reopen it

An ecosystem whose coordinates, versions or publication cannot be stated as
data in a profile, so that the core would have to run code that knows it.
