# CLI telemetry and your rights

Putnami CLI records a small, closed set of usage signals to help maintain and
improve the CLI. This page explains the current processing and the controls
available to you.

## Controller and contact

Fabien Dumay is the controller for the CLI telemetry described here. For
access, rectification, erasure, objection, or telemetry questions, write to
[contact@putnami.com](mailto:contact@putnami.com).

## Purpose and lawful basis

The purpose is product improvement for Putnami's own CLI: understanding broadly
used commands, workload shape, broad failure categories, performance trends, and
whether a machine's first `putnami init` and first `putnami serve` succeed.
The lawful basis is legitimate interests, not consent. Read the versioned
[Legitimate Interests Assessment](https://github.com/Putnami/putnami/blob/main/tooling/cli/doc/cli-telemetry-lia.md)
for the purpose, necessity, and balancing analysis.

The CLI remains fully functional when telemetry is disabled.

## Exact data fields

The client enforces a compiled allowlist before storing or exporting an event.

| Event | Fields |
|-------|--------|
| `session:start` | Public job-command names; project count; job count; `interactive`; `ci`; `agent`; presence-only booleans for `flag.impacted`, `flag.coverage`, `flag.output`, `flag.no-cache`, `flag.projects`, and `flag.watch` |
| `session:end` | `success`; duration in milliseconds; `interactive`; `ci`; `agent`; `firstOfWeek`; `firstOfMonth`; a failure-only `errorCategory` of `usage`, `auth`, `api`, or `failure` |
| `first-run:outcome` | `command`, which is `init` or `serve`; `success`; `ci`; `agent`. Recorded at most once per command and machine |
| OTLP envelope | `event.name`; `cli.version`; `os`; `arch`; `service.name=putnami-cli`; `putnami.framework=go` |

Command names, error categories, `ci`, and `agent` use receiver-enforced closed
vocabularies; unknown extension-defined command names are omitted. `ci` names a
known CI provider, such as `github-actions` or `gitlab`, detected from the
environment variable that provider documents, then `other` or `none`. `agent`
names a known coding agent, such as `claude-code`, detected the same way, then
`other` or `none`. Only the closed value is sent, never the variable's content.
Putnami does **not** collect code, file paths, project or workspace names,
environment variables, configuration, error messages, source-control data, user
identity, any identifier, or caller IP addresses.

## No identifier, and local state

No event carries an identifier of your machine, of you, or of a workspace. To
count active machines, the CLI keeps the UTC week and the UTC month of its last
`session:end` in a local file, and a `session:end` says only whether it is the
first of the week (`firstOfWeek`) and of the month (`firstOfMonth`) on this
machine. A device identifier that an earlier CLI
version stored is removed by the next run and never sent.

The local state lives in three files of your home directory:

```text
~/.putnami-telemetry.json          # explicit state, notice timestamp, first-run markers
~/.putnami-telemetry-periods.json  # the UTC week and month of the last session end
~/.putnami-telemetry-buffer.jsonl  # up to 1,000 events awaiting delivery
```

The local JSONL buffer holds at most 1,000 events. You can inspect it with
`putnami telemetry show`, or `putnami telemetry show --output=jsonl` for one
record per event, and remove it, with the week and month markers and the
first-run marker, with `putnami telemetry off`.

## Notice, opt-out, CI, and agents

Telemetry is on for every job run and for `putnami init`: interactive,
scripted, in CI, and under a coding agent. The first run that records on a
machine prints a one-line notice on stderr, so it also appears in a CI log or an
agent transcript, and writes its timestamp locally. A run in CI or under a
coding agent sends its events before it exits, because its machine may not
survive the run; any other run sends the previous run's events in the
background.

The notice run also writes a first-run marker: the machine's first
`putnami init` and first `putnami serve` after the notice each record one
`first-run:outcome`. An init succeeds when it exits 0, including an init that
skips because the directory is already a workspace. A serve succeeds when one
of its servers reports that it is ready, and fails when it ends before. A
`--dry-run` or `--plan` preview is not a serve. When `putnami serve` runs each
member of a system as its own run, a member reports only that it is ready:
whether the whole system failed is for the run that supervises the members to
report. A machine that saw the notice before the marker existed records no
first run.

You can object at any time with any of these controls:

- `putnami telemetry off` — explicit opt-out; deletes the local buffer, the week and month markers, and the first-run marker.
- `DO_NOT_TRACK=1` — disables telemetry unless an explicit CLI config setting wins.
- `PUTNAMI_TELEMETRY=off` (also `0` or `false`) — disables telemetry unless an explicit CLI config setting wins.

In CI, set `DO_NOT_TRACK=1` or `PUTNAMI_TELEMETRY=off` in the job environment.
`putnami telemetry status` shows the effective state, the rule that decided it,
and the `ci` and `agent` values of the current environment.

## Remote delivery, retention, and location

The CLI sends eligible buffered events to Putnami's managed receiver at
`https://telemetry.putnami.dev`. `PUTNAMI_TELEMETRY_ENDPOINT` remains available
as an explicit override for controlled testing. Delivery is fail-silent and
never changes the command result.

Delivery is at-most-once. Just before it sends a batch, the CLI removes that
exact batch from the local buffer, keeping the events the running command
appends meanwhile, and it never retries it. If the process or the network fails
after that point and before the receiver accepts the request, the batch, at most
the 1,000-event buffer, is lost.

The managed receiver keeps no event and no database, and it does not retain
caller IP addresses. It adds each accepted event to counters whose attributes
are closed values only: commands, flags, run context (`ci`, `agent`,
`interactive`), outcome, OS, architecture, the CLI version reduced to its
release number, the machines active in a week or a month, the first-run
outcomes of `init` and `serve`, and fixed ranges. Project counts, job counts,
and durations are counted only as fixed ranges, such as 6–20 projects or 30
seconds to 2 minutes; no exact value is kept. The receiver is hosted in Google Cloud `europe-west1`
(Belgium), and its counters are stored as metrics by the platform that hosts
it. They contain no event and no identifier, so no count can be traced back to
a single machine. There is no export, no raw-event access, and no way to ask
about a single machine.

## Your rights

You may object through the opt-out mechanisms above. To request access or
erasure, contact the controller. The receiver keeps no data about a single
machine, and the bounded local buffer, which you can delete at any time, is the
only copy of your events.

## Separate application telemetry

This page covers the Putnami **CLI** only. Telemetry in applications built with
the Go or TypeScript frameworks remains separately configured and opt-in; it is
not enabled or controlled by these CLI settings.
