# ADR 0006 — Version 1 of the collaboration contracts is stable

## Decision

The module is `stable` from release 0.5.0, as the workspace-root
`putnami.support.json` records. Within a contract version a document never
changes: every request, result, response, envelope and binding valid under it
stays valid with the same meaning. A new member, a new required operation, a
narrowed value or a new outcome opens a new version, with two exceptions: a
new optional operation may join a version, and so may an optional member the
catalog lists as declared for an operation. A provider returns a declared
result member only when its manifest names it, and the CLI removes a declared
request member from a request to a provider that does not. A later version may
include an earlier one unchanged, and a provider that declares the later
version is offered the earlier one too.

`fixtures/v1/` holds version 1 documents as written on 2026-11-07, and a test
pins each file's SHA-256: changing one fails the test, and the fix is a new
version. Until 1.0, a minor release may end a version only with a migration in
its release notes; from 1.0, a version stays readable for 12 months after its
successor ships. The Go helpers (`Serve`, `ReadProviderOffer`, `providertest`)
and the guides follow the module's Go API and are outside the promise.

## Why

Teams outside this repository, Putnami Cloud first, serve and read these
documents through the published module, and a strict reader refuses a member
it does not know, so an unannounced change breaks them. A declared member
reaches only a party that declared it, so it joins without making every
provider and caller select a new version for members most providers cannot
fill.

## What would reopen it

Losing every consumer across a repository boundary, or the frozen corpus,
which demotes the module to `preview` under the support catalog's criteria; or
a change that can only be made by editing a version 1 document.
