# ADR 0098 — Host hooks reach every session

## Decision

An explicit `putnami install`, `init` or `upgrade` writes each declared extension hook into the person's own Claude Code and Codex hook files as well as the workspace's, and never removes one from a user file. Every such hook runs through `putnami host-hook`, a relay that runs the hook in the workspace the event's `cwd` names, through that workspace's own launcher and CLI pin. The relay runs repository code only for a repository in which the person has already run a Putnami command, recorded under their home directory; for any other workspace it runs nothing.

## Why

Hosts do not always read hooks from the checkout a session works in: a desktop worktree session reads the main checkout, and a multi-repository cloud session starts in a parent directory, so workspace-only hooks silently stop. A hook in the user's own file fires in every session, whatever repository it opens, so without the trust rule it would start any repository's launcher or pinned CLI without the host's folder trust. The entries stay in people's home configuration, so every later CLI must keep accepting the `host-hook` command line.

## What would reopen it

Hosts that read project hooks from the session's own checkout in every kind of session, or that apply their own per-repository trust to user hooks.
