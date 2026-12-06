# ADR 0003 — Authored architecture documents are promised; derived findings are not

## Decision

Version 1 of the documents a team writes and commits is fixed: the domain
manifest (`putnami.architecture.json`), the adoption baseline
(`architecture.baseline.json`) and the waivers (`architecture.waivers.json`). A
file valid under `protocolVersion: 1` stays valid. A change that would reject
one opens version 2, which ships with a `putnami architecture migrate` command
that rewrites version 1 files. The frozen corpus under `fixtures/v1/` holds the
promise.

Derived output, finding IDs, diagnostic codes, the snapshot and detector
coverage, is outside the promise and may change in any release that names the
change. Because a baseline or a waiver names finding IDs, `validate-workspace`
warns with `architecture.finding_ids_not_promised` when a workspace commits
one; the warning never fails the gate.

## Why

Teams declare their architecture to protect their repository from regressions,
and other repositories, Putnami Cloud included, parse those manifests with the
published module. A file that stops validating on upgrade breaks the gate it
was written for. Detection still grows, so freezing finding IDs would block
every detector improvement behind a version bump.

## What would reopen it

Detection stable enough to freeze finding IDs and coverage, which is what
promoting the module to `stable` requires.
