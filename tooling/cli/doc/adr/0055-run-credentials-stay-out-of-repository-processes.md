# ADR 0055 — Run credentials stay out of repository processes

## Decision

On a hosted run, no process the repository controls can read a run credential: the registry bearer, the cache token or the token of a remote engine. The runner hands the credential to the engine on an inherited file descriptor; the engine keeps it in memory only, makes itself non-dumpable, strips every credential variable from its children, and passes it over RPC only to providers that run as native executables from the artifact store the CLI verified against the lock. Path extensions, and extension dependencies the workspace does not declare, serve no credentialed provider. Every credentialed step ends before the first repository process starts.

## Why

Hooks, tests, install scripts and `./putnamiw` run as the same user as the engine, so a credential in an environment, the home directory, the workspace or readable process memory is a credential the repository holds. A repository process can also rewrite any program the engine starts later, so custody has to end when repository code starts. A workspace that builds its own CLI is the one exception: its engine and provider runtimes come from the tree under test, so a runner gives it the credential only for a tree it trusts as much as that engine.

## What would reopen it

A runner that isolates repository processes from the engine at the operating-system level, such as a separate user or sandbox, so custody could rest on that boundary instead of on process order.
