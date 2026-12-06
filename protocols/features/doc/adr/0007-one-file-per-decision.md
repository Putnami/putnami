# ADR 0007 — A scope holds one file per decision

## Decision

A scope, the workspace root or a project directory, holds its decisions in a
`decisions/` directory, one `decisions/<id>.json` file per decision with its
own `protocolVersion` and the `putnami-decision.json` schema. The file name is
the id followed by `.json`, and the file still states its id. An id that
another scope holds, or that differs from one only in case, is refused. Paths
a decision names stay relative to the scope directory. The single
`decisions.json` array stays a supported form, and a scope that holds both
forms fails.

## Why

Two pull requests that each append to one array conflict at its closing
bracket, and decisions are settled concurrently. One file per decision merges
without a conflict, and the diff names the decision in its path.
`decisions.json` shipped in a release, so dropping it would make a workspace's
decisions vanish from the gate without a failure.

## What would reopen it

A reader that cannot list a directory, or a layout in which one file per
decision is no longer the unit of review.
