# ADR 0003 — Stable error codes are the Go framework vocabulary

## Decision

The stable error codes are those of `go/framework/errors`: dotted snake_case
such as `http.bad_request`, `not_found` and `internal`, with no `errors.`
prefix. They are the only codes in `x-putnami-client`, the generated-client
IR, protobuf descriptors and the wire. A first-party error body is
`{code, error, message, details?}` in both languages, and the implicit pair is
`{400, http.bad_request}` and `{500, http.internal_server}`, as `FromStatus`
produces.

TypeScript's PascalCase `ErrorResponseCode` is an authoring name, mapped
exhaustively to the stable code, never a wire identifier. A declared error
without a stable code is a generation error.

## Why

A generated client picks the declared error by `body.code`. Two declared errors
often share a status, so a missing or respelled code collapses typed errors
into a generic one. Every deployed Go service already writes these bytes:
another spelling would rewrite the error body of each of them, while aligning
TypeScript changed only its first-party endpoints.

## What would reopen it

A cross-language error vocabulary that both runtimes and their deployed
services could adopt together in one coordinated contract version.
