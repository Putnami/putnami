# ADR 0003 — Publication runs over the provider session, and no repository process holds a publish bearer

## Decision

When the engine and the credential provider negotiate `publication-v1` at
`initialize`, the engine publishes over the provider session. `resolve` reads
channel heads. `open` declares the plan tuple, the namespace, the source
revision, the advanced channels and every selected member with its version and
selection fingerprint, after every barrier task succeeded and before any
upload. `release` sends the release request with its ancestry statement and
evidence. `planDigest`, the SHA-256 of the plan's compact JSON, is the
idempotency key: a provider releases at most once per plan. A channel moves
only forward from its head, apart from an empty channel, the immutable channel
and a baseline channel.

When `uploader-v1` is negotiated beside it, the provider uploads each member
from the engine's publication outbox after checking every file's size and
digest, and the engine holds no publish bearer. Otherwise the engine asks for a
`publish` credential only after `open` and uploads in its own process. The
`credential-provider/v1` strictness and refusal grammar hold, with larger
bounds for the publication operations.

## Why

A publish job runs repository code, and every process that code starts would
hold any publish credential the job held. Declaring the plan before any upload
lets the provider scope the bearer to it and know what the run meant to
publish, from which commit, and whether each channel goes forward. The echo of
a capability, not a flag, states what the provider serves.

## What would reopen it

A provider that cannot read the engine's outbox or verify the evidence it is
sent, or a plan protocol that binds more of the publication than the tuple.
