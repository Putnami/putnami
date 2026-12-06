# ADR 0001 — The Linear provider's references, derived issue ids and credential handling are a persisted contract

## Decision

A task is `{"source": "linear:<organization urlKey>", "id": "<issue UUID>"}`,
and its `key`, such as `ENG-42`, is for people. The UUID stays when an issue
moves to another team; the identifier does not. A reference another source
issued, or an id that is not a UUID, is `not_found` without a request.

A keyed create gives the new issue the id derived from the SHA-256 of the
team's id and the idempotency key, shaped as a UUID v4, and ends its
description with `` <!-- `putnami-idempotency d=<sha256 of the request>` --> ``,
which Linear shows as a line of text. A repeat reads the issue by that id: the
same request digest returns it, another digest is `idempotency.mismatch`, and
Linear refuses a second issue with an id it holds.

The credential is `LINEAR_API_KEY`, and the provider reads no other variable
or file. The key goes only to `https://api.linear.app/graphql`, or to the
loopback URL `PUTNAMI_LINEAR_API_URL` names; it must consist of letters,
digits, `_`, `.` and `-`, and the runtime removes it, and every string shaped
like a Linear key, from everything it writes.

## Why

References are stored by the callers that receive them, and the derived ids
and markers live in Linear issues that outlive any version of the provider. A
provider that changed the derivation would answer a repeated key with a second
issue. Linear answers a read by id at once, unlike its lists, so the id is the
one lookup that cannot miss a fresh issue. The key belongs to the person who
runs the provider.

## What would reopen it

A Linear API that accepts an idempotency key, or a collaboration contract
version that changes the shape of every provider's references.
