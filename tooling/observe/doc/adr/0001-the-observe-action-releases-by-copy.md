# ADR 0001 — The observe action is published as `Putnami/observe-action`, a copy of its source here

## Decision

The action's source is `tooling/observe/action/`: `action.yml`, the
`observe.sh` script it runs and its README, which this repository's gate tests
against a fake CLI. The public repository `Putnami/observe-action`, which the
GitHub Marketplace lists, holds only releases.

The workflow `observe-action-release.yml`, dispatched by hand from `main` only,
runs in the GitHub environment `observe-action`, which holds the only token
that writes to `Putnami/observe-action`. Its `release.sh` replaces that
repository's root with the action and the licence, tags `vX.Y.Z` and moves
`vX` in one atomic push, and refuses a version that is not `X.Y.Z` or that
exists.

A workflow uses `Putnami/observe-action@v1` and gets the newest compatible
release. A release that breaks an input or a default takes the next major tag.

## Why

The Marketplace lists an action only from the root `action.yml` of a public
repository that holds one action, and every workflow that uses it names that
coordinate and its major tag. Keeping the source beside `putnami observe`
lets a change to the command and to its action land, tested, in one pull
request.

## What would reopen it

The Marketplace listing an action from a directory of another repository, or
the action needing releases this repository's gate cannot test.
