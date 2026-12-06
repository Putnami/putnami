# ADR 0071 — An extension command calls the core over a host RPC channel

## Decision

An interactive extension command gets answers only the core has, such as a routed collaboration call or a verified report, through a JSON-RPC 2.0 channel the core opens for that one launch. The channel is a Unix socket in a private, user-only directory named by `PUTNAMI_HOST_RPC`, and every request carries the random token from `PUTNAMI_HOST_RPC_TOKEN`. Planned jobs, provider tools and hosted runs get no channel, and no nested process inherits one. The wire types live in a protocol package shared by the host and the SDK client: methods are added and listed by `host.hello`, and an existing method never changes without a new protocol version.

## Why

Extensions built on the SDK client depend on these methods and their wire shape, so a change forces each of them to migrate. Running the CLI again as a subprocess would load the workspace again, could resolve other providers than its parent, and costs a process start on every call. A planned job is cached, and its cache key cannot cover answers it might ask the core for.

## What would reopen it

A method whose params or result must change, or a need to give the channel to planned jobs, either of which needs a new protocol version that every SDK client follows.
