# CLI telemetry Legitimate Interests Assessment

**Version:** 2.0

**Applies to:** Putnami CLI anonymous usage telemetry.

**Review trigger:** Any change to the event or attribute allowlist requires a
review of this assessment. The vocabulary-guard tests are the engineering
tripwire for that review.

## Purpose test

Putnami uses the counted signals to improve its own CLI: identify commonly
used commands, understand project and job-scale ranges, detect broad failure
categories, measure command duration trends, learn whether a machine's first
`putnami init` and first `putnami serve` succeed, and learn how the CLI runs: by
a person, in CI, or under a coding agent. CI jobs and coding agents are the main
way the CLI runs, so a count that leaves them out misdirects maintenance work.
The information is not used to advertise, profile users, make automated
decisions, or observe an application built with Putnami.

## Necessity test

Each field maps to a concrete product question:

| Field | Decision it informs |
|-------|---------------------|
| Closed command names | Which workflows of the CLI and of Putnami's own extensions warrant maintenance and documentation investment |
| Project and job counts | Which workspace sizes and plans need performance work |
| Flag presence | Which supported execution modes are actively used, without retaining flag values |
| Success and failure category | Whether a broad class of invocation, authentication, API, or execution failures regresses |
| Duration | Whether a release changes the CLI's end-to-end performance profile |
| Interactive marker | Whether human and automation use exhibit materially different behavior |
| CI provider (`ci`) | Which CI systems the CLI must support and document, from a closed list of providers, `other` or `none` |
| Coding agent (`agent`) | Which coding agents drive the CLI, so its output and guidance serve them, from a closed list of agents, `other` or `none` |
| First run of the week and of the month | How many machines use the CLI each week and month, without an identifier |
| CLI version, OS, and architecture | Whether a release or platform-specific regression needs attention; the receiver counts the version as its release number only |
| First-run outcome (`init` or `serve`, and success) | Whether a new user's first workspace and first served application work, recorded once per command and machine; its `ci` and `agent` read the first runs of people apart from those of fresh CI and agent machines |

The design excludes code, file paths, workspace/project names, configuration,
command names that a user or another extension chose, environment values,
error messages, user identity, any identifier, and IP addresses. Those data
are not necessary for the stated purpose. The `ci` and `agent` fields send a
closed value derived from whether a documented environment variable is set,
never the variable's content.

## Balancing test

The field set is limited by a compiled allowlist. The command vocabulary holds
only names that Putnami chose: the eleven development verbs `@putnami/dev`
declares and the public commands that extensions of the `@putnami` scope
declare. The CLI sends a command only when a loaded `@putnami` extension
declares it, so a command that only an extension whose name is outside the
`@putnami` scope declares is never sent, even when its name matches. Only a
name in the closed list can leave the machine. A structured subcommand
(`putnami <group> <sub>`) runs without an observer and records nothing; only a
flat command is recorded. A first-run outcome names one of two fixed commands
and a boolean, at most once per command and machine, and only on a machine
whose notice was shown after it existed.

No identifier leaves the machine. Active machines are counted from two
booleans the CLI computes from the week and month of its last session end,
which it keeps locally; a device identifier an earlier version stored is
removed. The receiver keeps no event and no database: it adds each event to
counters whose attributes are closed values and fixed ranges, and keeps a
bounded number of attribute sets per counter. Without an identifier, no count
can be traced back to a single machine, so the small-group suppression an
earlier receiver applied to rotating identifiers is no longer needed.

The first run that records on a machine prints a one-line notice on stderr,
whether or not stderr is a terminal, so a CI log or an agent transcript shows
it. `putnami telemetry off` deletes the local buffer, the markers and the armed
first runs, and
`DO_NOT_TRACK=1` and `PUTNAMI_TELEMETRY=off` disable telemetry for a run or a CI
job. A run in CI or under a coding agent sends its events before it exits,
within a two-second limit; delivery is fail-silent and never changes a
command's result.

The managed receiver is hosted in `europe-west1` (Belgium) and does not retain
caller IP addresses. These controls limit the impact on users who do not opt
out: what leaves a machine is a set of closed values that describe a run,
never who ran it.
