# ADR 0006 — A declared error's schema describes `details`, and provider prose reaches a consumer only on opt-in

## Decision

`x-putnami-client.errors[].schema` describes the `details` member of the
first-party error envelope and nothing else; the envelope
`{code, error, message, details?}` is a constant no provider re-declares. A
client validates the declared schema against `details`, and an absent or
non-conforming `details` where a schema is declared is a contract violation
(`client.response`). The generated typed payload is `details`; the code and the
status reach the caller through the framework error object. An error with no
details declares no schema. The SSE terminal error is the same envelope plus
`status`.

A client carries the provider's `message` only when its service binding sets
`carryRemoteMessage`; otherwise the message is empty or a local line. A
carried message is redacted of the call's own credential material: each
occurrence of a secret, raw, in standard base64 or in raw URL base64, becomes
`[REDACTED]`, and a message that is one base64 value disclosing a secret is
replaced whole. `error` is never carried.

## Why

If one client validated the schema against the whole body and another against
`details`, a valid error from one provider would be refused by the other
client. `message` is provider prose: a consumer that only logs or forwards a
failure must not widen what it exposes, and the deployment, not the provider,
decides whose prose it may show, so the opt-in sits on the binding beside its
`url` and `allowInsecure`.

## What would reopen it

A structured, schema-described error message that redaction could reason
about as it does about `details`.
