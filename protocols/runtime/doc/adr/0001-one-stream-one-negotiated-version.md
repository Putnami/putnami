# ADR 0001 — One runtime event stream speaks one version, negotiated before its first line

## Decision

A job subprocess writes its JSONL events in exactly one protocol version,
chosen once before its first line and stamped on every event; mixing versions
in a stream is a validation error (`mixed-protocol-version`). The invoker
advertises the highest version it accepts in `PUTNAMI_RUNTIME_EVENTS`.
`NegotiatedVersion` is total: absent, blank, unparsable or below 2 gives
version 2, the lowest version an emitter writes, and a value above the highest
known version gives the highest. An emitter answers at the advertised version,
never under it. The variable name and the clamping live in `negotiation.go`.

## Why

A reader that switches on the event `type` cannot tell "this runtime never
reports readiness" from "this runtime reports it and I do not understand it"
unless the stream names its vocabulary. The environment, not the job context
file, reaches the workload an extension spawns. Extensions are built and
released outside this repository.

## What would reopen it

A consumer that needs capabilities finer than a version, which needs its own
handshake.
