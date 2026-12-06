# ADR 0003 — A build request authorizes its own proposal and nothing more

## Decision

A request to build an outcome authorizes the work toward it and the
publication of the run's own proposal through `putnami change finalize`: a
draft once the plan is settled, a pushed checkpoint at each milestone, and
ready for review once the final gate passes and the dossier is verified.
`--local`, a mandate that says to stay local, `--dry-run`, or a workspace
with no bound proposals provider keeps the run local.

It authorizes nothing else. Choosing backlog work, claiming a task, merging
and deploying each need the owner's explicit mandate. The repository policy
cannot grant authority: a member such as `publication.autoMerge` acts only
inside a publication the mandate already authorized, and leaves the merge to
the repository's own rules
([repository policy](../../src/skills/build/references/policy.md)).

## Why

The owner who asks for an outcome asks for the proposal that delivers it: a
run that stops at a local verdict makes them ask again, and a draft from the
plan on lets reviewers follow the work and keeps a pushed checkpoint when the
host is interrupted.

Everything past the run's own proposal acts on shared state the owner
controls, so it stays behind the owner's word. A policy describes the
repository; a file in the repository is not a mandate.

## What would reopen it

An owner who wants build to stop at a local verdict by default, or a need
for an external action that a run may take without being asked: either
changes what the agent may do on the owner's behalf, and is the owner's
decision.
