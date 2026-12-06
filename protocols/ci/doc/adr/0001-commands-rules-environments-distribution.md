# ADR 0001 — `putnami.ci.json` declares commands, rules, environments and distribution

## Decision

A repository tells its runner what to run and what to publish in
`putnami.ci.json`, a JSON document with `version: 3` and a closed root.
`commands` and `flags` build one `putnami <commands> --impacted` invocation.
`rules`, first match wins, each select one trigger (`branches`, `tags` or
`pullRequests`) and list the channels a publish advances; a rule carries no
deploy. `envs` declare environments that follow a channel. `distribution`
carries what the repository declares to its release-set provider: namespace,
visibility chain, protected channels and mirrors. `runner` is open and owned by
the runner implementation.

A new optional member is additive: a document that does not declare it keeps
its canonical bytes and SHA-256 digest. The document is decoded with unknown
members refused, so a consumer pins a module release that knows a member before
a repository declares it.

## Why

Deploy tied to a branch rule cannot express a stable channel a person moves,
an environment that follows a channel, a progressive rollout or a preview per
pull request. Runners and release-set providers live outside this repository
and read committed documents, so a member's meaning and the canonical digest
cannot change under them. The workspace config stays free of these concerns,
because extensions work without Cloud.

## What would reopen it

A concern the document cannot carry additively, which opens version 4 with a
migration.
