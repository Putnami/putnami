# ADR 0013 — SDD is a standalone extension, not part of the CLI

## Decision

Specification-driven development (features, specs, architecture, contracts and their `validate` steps) ships as `@putnami/sdd`, an ordinary extension, and the core CLI contains no SDD engine or command. The extension learns about the workspace only from the versioned job-context wire: it never loads the workspace itself, imports CLI internals or runs `putnami`. A fact it needs that the wire lacks is an additive protocol change, and the meaning of specs and architecture lives in the public protocols.

## Why

A workspace that authors no specs should not pay for them in binary size, help and completion, and a built-in command cannot be scheduled as a gate job without a planner special case. A second workspace loader would be a second definition of membership and of what changed, and a validator that disagrees with the orchestrator produces findings nobody can act on. Holding a first-party extension to the same wire as any other keeps that wire sufficient for every extension author.

## What would reopen it

A check the extension cannot express through the job-context wire without a private read, or a need to run these checks where no extension can be installed.
