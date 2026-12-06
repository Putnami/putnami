# ADR 0092 — Repository rules live in `.agents/constraints.md`

## Decision

In a user's repository, Putnami writes the guidance block of `AGENTS.md` and `CLAUDE.md`, the agent content the workspace opts into and the host hooks it declares, and no generated context directory or file. The repository's durable rules for people and agents live in `.agents/constraints.md`, which people create and edit; the guidance block points to it, and Putnami only reads it. Putnami never migrates or deletes files an older release wrote under `.AI/`.

## Why

A tool installed into someone else's repository should add as little as it can justify, and a generated context file goes stale between regenerations. Users are told to create the constraints file at this path, so moving it would force every workspace to move its file. Guessing that a file Putnami once wrote is no longer wanted is the one mistake that loses a user's work.

## What would reopen it

Agent hosts converging on another standard location for repository rules that the guidance block cannot simply point to.
