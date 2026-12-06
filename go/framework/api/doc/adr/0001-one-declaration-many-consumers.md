# ADR 0001 — One declaration names an operation, and its canonical id is the same on every contract and wire

## Decision

`go.putnami.dev/api` holds the single declaration of an endpoint. The api
plugin binds it to a transport and is the only source of route metadata:
OpenAPI, Protobuf, the Connect bridge and the client generators read its route
set, never an inventory of their own.

`CanonicalOperationID(method, path)` is the one derivation of an operation's
identity: the lower-cased method, then the path segments, each capitalized and
joined by `_`, with the `{}` and `[]` parameter markers and the catch-all
marker removed; the root path is the method alone (`GET /users/{id}` is
`getUsers_Id`). The OpenAPI `operationId`, the generated client descriptor,
the first-party WebSocket `init` frame, the response-cache key, error decoding,
telemetry and the design graph all carry it. A provider refuses an `init` whose
operation id differs from the upgraded route's. Language symbols derive from
the declaration on top of it and never replace it.

## Why

A deployed client carries the ids it was generated with, and a provider
matches them on admission; every artifact joins on the same id. Two
derivations would attribute one operation under two ids, and the disagreement
would show only on a live call.

## What would reopen it

A new contract version that ships a migration for the generated clients
already deployed. Changing the derivation renames every operation in every
artifact at once, so it is a breaking change of the wire.
