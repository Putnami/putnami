# ADR 0002 — One typed execution request, one provider RPC, one session bundle

## Decision

A version 1 execution request freezes what the submitting engine resolved:
typed parameters, flags with their explicit-versus-default distinction, the
commit the selection's baseline named, and the expected plan, which the
executing engine compares before it schedules anything. Placement is never a
request member. The execution-input digest covers source, invocation,
selection and environment under its own domain and is never a task cache key.

The provider RPC is its own contract: JSONL with correlation ids, bytes through
a content-addressed exchange directory, an explicit protocol version and echoed
capabilities. A provider implements `submit`, `lookup`, `cancel` and `follow`;
one idempotency key is one attempt, and a client asks `lookup` before every
submit. A provider that is not ready or not negotiated fails the run: the CLI
never falls back to local execution. `PUTNAMI_RUNNER_REQUEST` hands the bound
request to the pinned entrypoint, and the executing engine removes it from its
environment before any task runs. The session bundle returns the executing
engine's session directories by digest, and an importer never overwrites a
different record under an existing id.

## Why

A provider must carry a run without inventing flag semantics, rerunning impact
analysis or replacing a baseline, and a lost acknowledgement, a reconnect or a
cancel must never create a second attempt or an ambiguous outcome. Providers
are implemented outside this repository.

## What would reopen it

A lifecycle a provider cannot implement with these operations, which opens a
new protocol version.
