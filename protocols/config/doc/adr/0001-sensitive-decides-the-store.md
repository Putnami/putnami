# ADR 0001 — `sensitive` decides the store, and the schema decides what may be written

## Decision

`FieldSchema.Sensitive`, derived from code at build time by the Go and
TypeScript extractors, is the single routing authority: a sensitive field
belongs in the envelope-encrypted secrets store, every other field in the
plaintext config store, and both resolve into one typed tree at runtime.
Sensitivity is the same in every environment.

Writes are checked against the registered schema (`policy.go`): a sensitive
field written through the config store, anywhere in nested values, is an error,
as are an unknown path, an unknown field, a wrong value type and an invalid map
key; a non-sensitive field written through the secrets store is a warning. The
helpers return diagnostics and the caller decides what is fatal. The protocol
carries no secret material: `SealedEnvelope` is
`{keyUri, wrappedDek, nonce, ciphertext}`, and the package performs no
cryptography.

## Why

A database host and its password are one config block read through one access
path, but only the host may sit in plaintext. Deciding at write time, per
environment or by a convention inside values routes the same field two ways,
and the wrong answer is a leak. A field attribute is reviewed with the code
that reads the field.

## What would reopen it

A value whose sensitivity cannot be known from the code that reads it. Marking
an existing field sensitive is a storage migration this protocol does not
model.
