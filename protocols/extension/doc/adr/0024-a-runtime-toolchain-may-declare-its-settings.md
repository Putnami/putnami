# ADR 0024 — A runtime toolchain may declare its settings

- **Status**: accepted
- **Date**: 2026-12-02
- **Amends**: the consequences of CLI
  [ADR 0102](../../../../tooling/cli/doc/adr/0102-planning-reads-recorded-facts.md):
  planning an unchanged workspace also starts the settings command of each
  toolchain that declares one
- **Scope**: `go.putnami.dev/protocol/extension` (`protocols/extension`), the
  `runtime.toolchains` section of a manifest; CLI contract 34
  (`go.putnami.dev/protocol/cli`, `protocols/cli/contract.go`); the CLI's
  runtime toolchain resolution and task cache key (`tooling/cli`,
  `internal/jobs/toolchain`); the Go extension's manifest

## Context

A runtime toolchain's identity keys every task that uses it: the declaration,
the locked version, the host platform and the platform integrity. It says
which compiler runs, not how the compiler is configured. Many toolchains read
settings that change what they produce from the environment and from their
own configuration files. Go reads `GOFLAGS`, `CGO_ENABLED`, `GOOS`, `GOARCH`,
`GOEXPERIMENT` and more from the process environment, and, when a variable is
unset or empty, from its environment file (`go env -w`). A run with
`GOFLAGS=-tags=sometag` restored binaries built without the tag.

A task's `env` input keys the CLI's process variable only: it misses a value
the toolchain takes from its own configuration file. The core names no
language (CLI ADR 0078 §7), so it cannot read Go's environment file, and an
input selector's answer may not depend on the environment (workspace
ADR 0004). Only the toolchain knows the value it really uses.

## Decision

1. **`settings`** is an optional member of a runtime toolchain declaration:
   `{"args": [...]}`, one to sixty-four arguments, none empty and none holding
   a token. It names a command of the toolchain's executable whose standard
   output describes the settings that change what the toolchain produces under
   the environment it runs in. Go declares
   `go env GOFLAGS GOOS GOARCH CGO_ENABLED ...`.
2. **The core runs it once per run** for each toolchain it resolves to an
   available candidate, after the candidate qualifies, in an empty directory
   of its own, so no repository file shapes the answer, with the environment
   the toolchain's jobs receive: the run's environment, the toolchain's
   environment bindings, and the executable's directory first on `PATH` when
   the declaration prepends it. It runs under the probe's deadline and keeps
   at most 64 KiB of output. Its answer is never recorded between runs, since
   it depends on the environment and on the toolchain's own configuration
   files, which no record witnesses: a run the machine worker answers from
   memory (CLI ADR 0116) runs the command again before it answers.
3. **The answer keys every task that uses the toolchain.** The core folds the
   digest of the trimmed standard output, or of the refusal when the command
   exits non-zero, into the task cache key beside the toolchain identity. A
   refusal does not fail the run: the task runs and meets the same
   configuration. A command that gives no answer, because it does not start,
   times out, keeps its output open or is killed by a signal, keys the run
   apart from every other. The
   toolchain identity, the identity computed from the lock alone and the
   prepared runtime's digest stay unchanged, so a prepared runtime still
   matches its lock.
4. **The member enters as additive contract 34**
   (`RuntimeToolchainSettingsContract`). `DeclaresRuntimeToolchainSettings`
   is the predicate, and `RequiredCLIContract` includes the rung. A reader
   below 34 would drop the member and key the task without the settings, the
   stale hit this member exists to remove, so it refuses the stamp instead.

## Rejected

- **An `env` input per variable on each task.** It keys the process variable
  only and misses a value set with `go env -w`.
- **The settings inside the toolchain identity.** The identity computed from
  the lock alone must equal the resolved one for a prepared runtime and a
  runtime comparison; an environment-dependent identity would break both.
- **A core reader of Go's environment file.** The core names no language.

## Consequences

- A Go task keys on the values `go` really uses: a changed `GOFLAGS`, whether
  the variable or `go env -w`, rebuilds, and an unchanged one restores.
- A run that plans a task of such a toolchain starts its settings command
  once per toolchain, cache hits and held answers included: about 8 ms for
  `go env`, which itself starts the C compiler once to read the cgo
  defaults. Planning an unchanged workspace therefore starts more than its
  git calls (CLI ADR 0102, amended).
- The answer is the machine's own. A task keyed on it shares an entry with
  another machine only when both answer the same, and a job that runs on
  another machine (CLI ADR 0117) runs under that machine's settings, not
  under those its key names: such a placement must key on the executing
  machine's answer, which this decision does not provide.
- The Go extension is stamped 34, and a CLI below 34 refuses it with the
  remedy.
