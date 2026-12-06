# ADR 0002 — A fork's evidence is relayed by the base repository, which runs none of the fork's code

## Decision

A pull request run from a fork observes the change as any run does and keeps
its evidence document as an artifact. A second workflow of the base
repository, started by `workflow_run` when the first completes, runs no code
of the fork: it downloads the artifact and runs
`putnami observe --from-evidence <file> --upload --publish` with its own ID
token and `GITHUB_TOKEN`.

The document is untrusted input. `--from-evidence` relays only in a job a
`workflow_run` event started for a `pull_request` run. It takes the
repository, its numeric id and its host from the job, and the run, its head
commit and its head branch from the event payload; it finds the pull request
in the payload, or, for a fork, asks the GitHub API for the open pull request
whose head is the run's head owner, branch and commit. It refuses a document
that names another repository or pull request, that does not validate, or
that exceeds 64 MiB. It accepts only the run's head commit, with a base the
API answers as its ancestor, or the test merge commit GitHub keeps for the
pull request; it relays no branch name of a fork. It quotes every text of the
document's analyses as a code span, and the job log prints counts and
observe's own diagnostics only.

## Why

GitHub runs a fork's pull request workflow with no ID token and a read-only
`GITHUB_TOKEN`, so the fork's own run cannot upload or publish. A
`pull_request_target` job holds the base repository's credentials but runs the
fork's code with them, which hands those credentials to the fork. Binding the
document to the run, and never to what the document claims, keeps a fork from
posting on another pull request or recording a commit it chose.

## What would reopen it

GitHub granting a fork's pull request run a credential scoped to that pull
request, which would let the fork's run upload and publish its own evidence.
