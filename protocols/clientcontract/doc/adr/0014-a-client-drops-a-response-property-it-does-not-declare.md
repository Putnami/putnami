# ADR 0014 — A client drops a response property it does not declare

## Decision

A generated client that reads a document the provider authors, a success body,
a server-stream message, a provider-owned WebSocket frame or a declared error's
`details`, drops every property a closed object does not declare and validates
every declared property as strictly as ever. A dropped property is absent from
the result and never reaches redaction or the typed error. A union selects on
the value as sent first; only a value that matches no variant is matched again
without its undeclared properties, and it must then match exactly one.

Documents the client sends stay strict, and byte-for-byte sinks such as
`WithSuccessBody` keep the provider's bytes. Removing a property, making one
required, changing a declared type or adding a discriminator value stays a
breaking change.

## Why

Adding an optional response property is a compatible change for a provider. If
clients refused it, a provider that rolls out first would take down every
consumer still running an earlier client until each one is regenerated and
redeployed. Providers rely on this rule to deploy before their consumers, so
withdrawing it would break them.

## What would reopen it

A contract versioning scheme that negotiates the response shape per call, so
that a client never receives a property it does not declare.
