# ADR 0002 — The engine asks the workspace's credential provider for one credential per purpose

## Decision

The engine asks the one extension that declares `credential-provider`
(protocol version 1, capability `credential-v1`) for one credential per
purpose, `read` or `publish`, over a strict JSONL RPC, and only for the
purposes the process enables with `--providers` or `PUTNAMI_PROVIDERS`. The CLI
reads `PUTNAMI_PROVIDERS` once and removes it from its environment, and a
portable execution request carries the enabled purposes so the executing engine
enables exactly the caller's. A credential names the `hosts` it serves and its
`expiresAt`; the engine attaches the bearer only to an `https` request, or
`http` to a loopback host, without userinfo, whose host and port match.
Absence lets a request use its native credentials. A refusal or a failure fails
the work that needed the credential, with no fallback.

A hosted run hands the provider its run credential in the `initialize` member
`runCredential`, over stdin only. A provider keeps it in memory, never in a
file, an environment variable, an argument, a child's environment or a log. An
engine that holds a malformed run credential fails the request instead of
falling back. A bearer never reaches an output.

## Why

A host-keyed call lets the engine choose where a bearer goes; asking by purpose
lets the issuer state the scope. A hosted run must use the credentials its
caller allowed and nothing else, so a source the engine discovers on its own,
or a fallback after a refusal, is outside the caller's control.

## What would reopen it

A purpose the closed set cannot name, or an issuer that cannot state the hosts
its credential serves.
