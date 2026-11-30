# Scheduled jobs

`application().schedule(expression, job, options?)` runs a job at each
occurrence of a cron expression, from the moment the application is ready
until it stops. The parser and the scheduler are the framework's own: no
third-party package is involved.

```ts
import { application, type ScheduledRun } from '@putnami/application';
import { sql } from '@putnami/database';

declare const sessions: { purgeExpired(options: { signal: AbortSignal }): Promise<void> };
declare function sendDigest(run: ScheduledRun): Promise<void>;

export const app = () =>
  application()
    .use(sql())
    .schedule('0 * * * *', async function purgeExpiredSessions({ signal }) {
      await sessions.purgeExpired({ signal });
    })
    .schedule('30 7 * * MON-FRI', sendDigest, { name: 'digest', timeZone: 'Europe/Paris' });
```

## Expressions

Five fields, separated by spaces:

| Field | Values |
|-------|--------|
| minute | 0-59 |
| hour | 0-23 |
| day of month | 1-31 |
| month | 1-12 or `JAN`-`DEC` |
| day of week | 0-7 or `SUN`-`SAT`, 0 and 7 both Sunday |

Each field takes `*`, a value, a range `1-5`, a list `1,15,30` and a step
over `*` or a range: `*/15`, `9-17/2`. `5/10` steps from 5 to the end of the
field. Names are case-insensitive. When the day of month and the day of week
are both restricted (neither starts with `*`), a day matching either runs:
`0 0 13 * FRI` runs on the 13th and on every Friday.

The macros `@yearly` (or `@annually`), `@monthly`, `@weekly`, `@daily` (or
`@midnight`) and `@hourly` stand for `0 0 1 1 *`, `0 0 1 * *`, `0 0 * * 0`,
`0 0 * * *` and `0 * * * *`.

Seconds, years and the `L`, `W` and `#` extensions of some cron dialects are
not supported.

## Time zones

An expression reads in UTC unless `timeZone` names an IANA time zone. When a
daylight-saving change skips a local time, an occurrence at that time does not
run; when it repeats one, the occurrence runs once, at its first instant.

## Names and errors

A job's name is `options.name`, or the name of its function. It keys the
job's lease across replicas, and its logs and span carry it, so it must be
stable across deployments and unique in the application.

`schedule()` throws a `CronExpressionError` when it is declared, with the job
and the expression named, for an expression it cannot parse (the field and
the text it refused are named too), an expression that never occurs such as
`0 0 30 2 *`, an unknown time zone, a `replicas` other than `'once'` and
`'each'`, a job without a name, a name already taken, and a job declared
once `start()` began, such as from a plugin's `start()`. A declaration inside `app()` therefore fails the process at start.

## Replicas

With several replicas, each holds the same schedule. `replicas` decides who
runs an occurrence:

- `'once'`, the default: the replica that obtains the job's lease from the
  application's `ScheduleLock` runs it, the others skip it. `sql()` from
  `@putnami/database` provides a `ScheduleLock` on the primary datasource, a
  Postgres session advisory lock on
  `hashtext('putnami.schedule:' || datasource || ':' || name)`, unless the
  application provides its own. The leases of a replica share one reserved
  connection, held while any lease is. A statement that fails on that
  connection retires it, and the next lease reserves another while the
  retired one waits for its last lease. Size the datasource's pool at three
  connections or more when a job queries it. Without a `ScheduleLock`, `start()`
  fails before migrations, naming the job.
- `'each'`: every replica runs every occurrence, with no lease. Use it for
  work that is local to a replica, such as warming a cache.

The lease is held until the run ends and at least until the occurrence plus
a skew tolerance of 30 seconds, or half the gap to the next occurrence when
that is shorter. A replica whose clock lags by less than the tolerance finds
the lease held; one that lags by more can run the occurrence again. Keep the
replicas' clocks synchronized. A replica that reaches an occurrence later than
the tolerance, because its timer fired late or its lease came slowly, skips
it with a warning, so a late replica never runs what another already ran.
Clock lag and delay add up: a replica runs an occurrence a second time only
when the two together exceed the tolerance. The same skip applies to a job
declared with `replicas: 'each'`: an occurrence reached that late counts as
missed.

Two workloads that share a database and a datasource name should not give a
job the same name: they would share its lock.

Another backend provides its own lock:

```ts
import { application, type ScheduleLease, ScheduleLock } from '@putnami/application';

class RedisScheduleLock implements ScheduleLock {
  async tryAcquire(job: string): Promise<ScheduleLease | undefined> {
    // Take the lease on `job` without waiting; undefined when another replica holds it.
    return undefined;
  }
}

application().provide(ScheduleLock, () => new RedisScheduleLock());
```

`sql()` leaves a `ScheduleLock` the application provides in place.

## Runs

A run receives `{ job, occurrence, signal }`. It resolves dependencies from a
DI scope of its own, so a `scoped` provider such as a `UnitOfWork` is fresh
for each run, and runs in a span named `job <name>`, a new trace root. The
`schedule` logger records its start, its end with `durationMs`, or its
failure, with the job and the occurrence.

- An occurrence that comes while the previous run of the same job still runs
  in this process is skipped, with a warning.
- A run that fails is logged; the schedule goes on.
- An occurrence missed while the process was down, or reached past the skew
  tolerance, is not caught up, and a failed run is not retried.

## Stopping

`stop()` fires no further occurrence, aborts the `signal` of each running
job, and waits for those runs to end, at most 5 seconds (`STOP_DRAIN_MS`),
before it runs the shutdown hooks and stops the plugins, so a job still has
its database. It then releases every lease it holds. A job that ignores its
signal is logged by name and no longer awaited, so the rest of the shutdown
still fits the application's 10-second deadline.

## Reading an expression

`parseCron(expression)` returns the parsed `CronSchedule`, and
`nextOccurrence(schedule, after, timeZone?)` the first occurrence after a
date; `assertTimeZone(timeZone)` checks a time zone. They throw the
`CronExpressionError` that `schedule()` throws. `SKEW_TOLERANCE_MS` is the
30-second bound of the tolerance.

```ts
import { nextOccurrence, parseCron } from '@putnami/application';

const next = nextOccurrence(parseCron('30 7 * * MON-FRI'), new Date(), 'Europe/Paris');
```

## Testing

A test drives occurrences with `setSystemTime` from `bun:test`: the scheduler
reads the time from `Date.now()` and waits with timers.

```ts
import { setSystemTime, test } from 'bun:test';
import { application } from '@putnami/application';

declare function purge(): Promise<void>;

test('purges every hour', async () => {
  setSystemTime(new Date('2026-12-01T09:59:59.990Z'));
  const app = application().schedule('0 * * * *', purge, { name: 'purge', replicas: 'each' });
  await app.start();
  setSystemTime(new Date('2026-12-01T10:00:00.000Z'));
  await Bun.sleep(30);
  // assert the purge ran
  await app.stop();
  setSystemTime();
});
```

`setSystemTime` freezes the clock: arm the application a few milliseconds
before the occurrence, as above, since a timer set for a later occurrence
waits in real time.
