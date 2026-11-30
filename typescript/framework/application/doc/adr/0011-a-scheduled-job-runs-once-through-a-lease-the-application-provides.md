# ADR 0011 — A scheduled job runs once through a lease the application provides

- **Status**: accepted
- **Scope**: `@putnami/application` (`schedule/`), `@putnami/database`
  (`schedule-lock.ts`)

## Context

`application().schedule(expression, job)` runs a recurring job at each
occurrence of a five-field cron expression. A service runs as several
replicas, and each replica holds the same schedule: without coordination,
every replica runs every occurrence. The framework packages carry no
third-party runtime dependency, so the cron parser is the framework's own,
and `@putnami/application` does not depend on `@putnami/database`, which
depends on it.

## Options

1. **A claim table**: each replica inserts `(job, occurrence)` and the one
   whose insert succeeds runs it. Exact whatever the clock skew, but it
   needs a framework-owned table, its migration and its retention in every
   application's database.
2. **An advisory lock behind a contract**: `@putnami/application` declares
   `ScheduleLock`, an injectable that grants a lease on a job name or
   refuses it; `sql()` provides it, unless the application provides one, as a
   Postgres session advisory lock. The
   lease is held until the run ends and at least until the occurrence plus a
   skew tolerance, so a replica whose clock lags by less than the tolerance
   finds it held.
3. **Leader election**: one replica runs every job. It needs a lease
   renewed for the life of the process, and one slow job delays the others.

## Decision

Option 2. A job declares `replicas: 'once'`, the default, or
`replicas: 'each'`. A `'once'` job takes a lease named after the job before
each run and skips the occurrence without it. The skew tolerance is 30
seconds, or half the gap to the next occurrence when that is shorter.
`start()` fails, before migrations, when a `'once'` job finds no
`ScheduleLock`, and the error names the `'each'` option: a per-replica run
is always stated, never a silent fallback.

## Consequences

- An application with `sql()` gets single runs with no table and no
  migration; another backend provides its own `ScheduleLock`.
- A replica whose clock lags by more than the tolerance can run an
  occurrence a second time; the guide states it, and option 1 stays open
  if that bound proves too loose.
- The leases of a replica share one reserved connection, held while any
  lease is. A statement that fails on it retires it: its leases are lost
  with it, and while the last of them drains, a new connection serves new
  leases, so a replica can hold two pooled connections for a while.
  The lock key names the datasource and the job, like the migration lock.
- A replica that reaches an occurrence later than the tolerance, by a late
  timer or a slow lease, skips it: the tolerance bounds both clock skew and
  delay.
- An occurrence missed while no replica ran is not caught up.
