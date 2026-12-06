# ADR 0001 — Collaboration goes through provider-neutral contracts a workspace binds

## Decision

Contributor workflows reach work items, change proposals, mission memory and
agent missions through the `tasks`, `proposals`, `memory` and `missions`
contracts of `go.putnami.dev/protocol/collaboration`, each versioned on its
own. The catalog in `collaboration.go` defines every operation's access,
requirement, destructiveness, precondition rule and documents. A provider is an
extension that declares, under `providers` in its manifest, the contract
version and operations it serves; the CLI runs it as a subprocess that reads
one request and writes one response, with no host RPC channel.

A workspace binds each contract to one provider and one version in
`options.collaboration` of `putnami.workspace.json`, and nowhere else. Putnami
never selects a provider the binding does not name, and never substitutes
another when it fails. Outcomes are closed: `ok`, `not_found`, `conflict`,
`unsupported`, `invalid`, `denied`, `unavailable`, `unresolved`. The route
never retries: a mutation whose provider started and gave no valid answer is
`unresolved`, never retryable, and names the read or idempotent repeat that
reconciles it. Every operation that adds an item is keyed, and a precondition
the provider cannot enforce is refused, never dropped.

Credentials stay with the provider. Requests, bindings and envelopes carry
none; a binding with a credential-named setting or a URL with credentials is
refused; provider standard error never reaches an envelope; and the route
redacts credential-named environment values and URL userinfo from every
message and result.

## Why

A workspace must work with any tracker or hosting service, or none, and move
its memory or missions to another backend by editing one block, without
rewriting skills. Providers and readers outside this repository implement these
documents, so their shape and failure semantics are a public contract, and a
caller acts safely on a failure only when uncertainty is explicit and a write
is never repeated behind its back. A credential in a workspace document or an
envelope would leak into repositories and agent transcripts.

## What would reopen it

A backend whose semantics the closed outcomes and per-contract operations
cannot express, or a workspace that needs several providers behind one
contract.
