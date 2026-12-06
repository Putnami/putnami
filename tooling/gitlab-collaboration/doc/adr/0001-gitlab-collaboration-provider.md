# ADR 0001 — The GitLab provider's references, hidden markers and credential handling are a persisted contract

## Decision

Both contracts bind one GitLab project. A task is
`{"source": "gitlab:<host>/<project path>", "id": "<iid>"}`, all lowercase,
with the host always present; a proposal is a merge request of the same
project and source, with the id `!<iid>`. A proposal's head is a branch of the
bound project: a fork's head is `invalid`, and a merge request opened from a
fork never answers.

A keyed create ends the description with
`<!-- putnami-idempotency k=<sha256 of operation and key> d=<sha256 of the request> -->`,
each hash written as two words of 32 hex digits, which GitLab's search
indexes. A review is a note holding its body, the hidden comment
`<!-- putnami-review verdict=<verdict> commit=<sha> -->` and that idempotency
marker. Only an item the credential's account wrote answers for a key: the
same request digest returns it, another digest is a conflict.

A body is data, never a command. Before writing a description or a note, the
provider inserts a zero-width space before every line that starts with a
slash, and before a zero-width space that starts a line, so GitLab runs no
quick action from it; a read removes exactly one.

The credential is `GITLAB_TOKEN` for the host `GITLAB_HOST` names
(`gitlab.com` when unset), else the token `glab config get token --host <host>`
prints, else `CI_JOB_TOKEN` in a pipeline whose `CI_SERVER_HOST` is the bound
host. It is sent only to `https://<host>/api/v4`, or to the loopback root
`PUTNAMI_GITLAB_API_URL` names, and the runtime removes it, and every string
shaped like a GitLab token, from everything it writes.

## Why

References are stored by the callers that receive them, and the markers and
escapes live in GitLab items that outlive any version of the provider. A
provider that changed them would stop finding its own items, so a repeated
keyed create or review would write a duplicate, and would read back bodies
that differ from what callers wrote. GitLab runs a quick action from any
description or note line that starts with a slash, which would change a state
behind the provider's revision check.

## What would reopen it

A GitLab API that accepts an idempotency key, or a review object with a body
and a verdict, or a collaboration contract version that changes the shape of
every provider's references.
