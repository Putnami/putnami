# ADR 0001 — The GitHub provider's references, idempotency marker and credential handling are a persisted contract

## Decision

A task or a proposal is `{"source": "github:<owner>/<name>", "id": "<number>"}`,
lowercase, with the host before the repository on a host other than
`github.com`; a review is `review-<id>`. A binding serves one repository: a
reference another source issued is `not_found`, and a request naming another
repository is `invalid`.

A keyed `tasks.create` or `proposals.review` ends the body of the item it
produces with the hidden comment
`<!-- putnami-idempotency k=<sha256 of operation and key> d=<sha256 of the request> -->`.
An update keeps it and a read never shows it. Only an item the credential's
account opened answers for a key: the same request digest returns it, another
digest is a conflict.

The credential is found as `gh` finds it: `GH_TOKEN`, then `GITHUB_TOKEN`, for
`github.com`; `GH_ENTERPRISE_TOKEN`, then `GITHUB_ENTERPRISE_TOKEN`, only for
the host `GH_HOST` names; otherwise `gh auth token --hostname`. It goes only to
the API root derived from `settings.host`: settings cannot name a URL, and the
only override, `PUTNAMI_GITHUB_API_URL`, accepts a loopback address alone. A
token must consist of letters, digits, `_`, `.` and `-`, and the runtime
removes it, and every string shaped like a GitHub token, from everything it
writes.

## Why

References are stored by the callers that receive them, and the marker lives
in issues and reviews that outlive any version of the provider. A provider
that changed either would stop finding its own items: a stored reference would
resolve to nothing, and a repeated keyed create would open a duplicate. The
token belongs to the person or the pipeline that runs the provider, and the
orchestrator cannot redact a token read from the `gh` keyring.

## What would reopen it

A collaboration contract version that changes the shape of every provider's
references, or a GitHub API that accepts an idempotency key on create, which
would let the marker go.
