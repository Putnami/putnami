# ADR 0141 — Telemetry counts CI and agent runs and sends no identifier

- **Status**: accepted
- **Scope**: `@putnami/cli` (`internal/telemetry`, `internal/cli`), feature
  `cli/usage-telemetry`

## Context

CLI usage telemetry was off when `CI` was set. A non-interactive run, such as
a script or a coding agent, recorded only after an interactive run had shown
the notice on the same machine, and the notice run itself sent nothing. A run
in a CI job or in an agent's sandbox is usually the only run of its machine,
so it was never counted, although CI jobs and coding agents are the main way
the CLI runs.

Each event carried a random device identifier that rotated every UTC month.
The receiver kept it only to count distinct machines.

## Decision

1. Every job run and `putnami init` record usage unless `putnami telemetry
   off`, `DO_NOT_TRACK=1` or `PUTNAMI_TELEMETRY=off` says otherwise. CI no
   longer turns it off.
2. The first run that records on a machine prints the one-line notice on
   stderr, whether stderr is a terminal or not, so a CI log or an agent
   transcript shows it. That run may send.
3. Each session event and each first-run outcome carries `ci` and `agent`,
   closed values detected from the environment variables each CI provider and
   coding agent documents, then `other` and `none`. A first-run outcome of a
   fresh CI or agent machine is reported like any other, and reads apart by
   these two values.
4. No identifier leaves the machine. The CLI keeps the UTC ISO week and the
   UTC month of its last session end in a file of their own,
   `~/.putnami-telemetry-periods.json`, which a released CLI never rewrites,
   and a session end says whether it is the machine's first of its week and
   of its month. An identifier an earlier CLI stored is removed.
5. A run whose `ci` or `agent` is not `none` sends its buffer, its own events
   included, before it exits, within the two-second limit, even when a signal
   ended it: its machine may be reclaimed once it exits, as ADR 0115 decides
   for session reports. Any other
   run keeps sending the previous buffer in the background and leaves its own
   events for the next run.

## Rejected alternatives

- **A detached sender, as ADR 0115 does for session reports.** A telemetry
  batch is one small request: a process per run costs more than the request,
  and a CI machine may be reclaimed before the detached process sends.
- **Sending before exit in every run.** An interactive user would wait for the
  request after every command, up to two seconds on a network that drops it.
- **A notice only on a terminal.** A CI log or an agent transcript would never
  show it, and those runs are now counted.
- **Keeping a rotating identifier for distinct counts.** Two booleans give the
  weekly and monthly active machines without one.

## Consequences

- A CI job or an agent run waits for one request before it exits, at most two
  seconds.
- A fresh CI machine prints the notice on every job, because it has no
  configuration from an earlier run.
- Distinct machines are counted per UTC week and month only.
