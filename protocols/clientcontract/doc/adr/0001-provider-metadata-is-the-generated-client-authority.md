# ADR 0001 — Provider metadata is the generated-client authority

## Decision

Version 1 `x-putnami-client` metadata, which a provider publishes in its
contract document, is the one authority a generated client reads for what
OpenAPI and Proto do not record: service identity and audience, value-free
credential profiles, ordered transports, security and authorization
requirements, declared errors, idempotency, resilience, and a deterministic
projection of the protobuf descriptor that keeps exact field numbers, enum
values, oneofs, maps and presence.

The marker makes a document first-party and strict. An unknown field, an
unsupported schema keyword, incomplete metadata, an invalid reference or an
inconsistent transport declaration is an error, so a reader that does not know
a member fails closed. Credential values stay outside the protocol and every
generated artifact. A member a runtime must honor ships with reader support in
Go and TypeScript and with a runtime capability the generated manifest
requires.

## Why

Each consumer that reconstructs the operational contract on its own drifts from
the others, and OpenAPI cannot reconstruct a protobuf binary wire: a client
derived from JSON property order would look valid and speak another wire.
Generated clients are deployed in consumers' repositories, so the metadata they
read is a public format, and failing closed is the only safe answer to a
member a reader does not know.

## What would reopen it

A portable standard that carries these semantics, exact protobuf identity
included, which both runtimes could read in place of the vendor metadata.
