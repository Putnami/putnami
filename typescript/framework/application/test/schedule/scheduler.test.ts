import { afterEach, beforeEach, describe, expect, it, setSystemTime } from 'bun:test';
import { ContainerContext, provide, resetDefaultLogger, setRootLogger, tryContext } from '@putnami/runtime';
import { resolve } from '@putnami/runtime/inject';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import { application } from '../../src/application';
import { CronExpressionError } from '../../src/schedule/cron';
import { type ScheduleLease, ScheduleLock } from '../../src/schedule/schedule-lock';
import { type ScheduledRun, Scheduler, type SchedulerClock, STOP_DRAIN_MS } from '../../src/schedule/scheduler';

const FEATURE = 'typescript/scheduled-jobs';

/** A clock whose time moves only when a test advances it. */
class FakeClock implements SchedulerClock {
  private timers = new Map<number, { at: number; callback: () => void }>();
  private nextId = 1;

  constructor(public current: number) {}

  now(): number {
    return this.current;
  }

  setTimer(callback: () => void, delayMs: number): unknown {
    const id = this.nextId++;
    this.timers.set(id, { at: this.current + delayMs, callback });
    return id;
  }

  clearTimer(handle: unknown): void {
    this.timers.delete(handle as number);
  }

  /** Move time forward without firing a timer, as a blocked event loop does. */
  jump(ms: number): void {
    this.current += ms;
  }

  get pending(): number {
    return this.timers.size;
  }

  /** Move time forward, firing each due timer at its own time, and let the runs it starts settle. */
  async advance(ms: number): Promise<void> {
    const target = this.current + ms;
    for (;;) {
      const due = [...this.timers.entries()]
        .filter(([, timer]) => timer.at <= target)
        .sort((a, b) => a[1].at - b[1].at)[0];
      if (!due) break;
      this.timers.delete(due[0]);
      this.current = Math.max(this.current, due[1].at);
      due[1].callback();
      await settle();
    }
    this.current = target;
    await settle();
  }
}

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function settle(): Promise<void> {
  for (let index = 0; index < 20; index++) await Promise.resolve();
}

/** One lock shared by replicas: a lease per job, held until released. */
class MemoryLock implements ScheduleLock {
  readonly holders = new Set<string>();
  acquired = 0;
  released = 0;

  async tryAcquire(job: string): Promise<ScheduleLease | undefined> {
    if (this.holders.has(job)) return undefined;
    this.holders.add(job);
    this.acquired++;
    return {
      release: async () => {
        this.holders.delete(job);
        this.released++;
      },
    };
  }
}

async function contextWith(lock?: ScheduleLock): Promise<ContainerContext> {
  const context = new ContainerContext('test');
  if (lock) context.getRoot().register(provide(ScheduleLock, () => lock));
  await context.start();
  return context;
}

const START = Date.parse('2026-12-01T10:00:30Z');

describe('Scheduler', () => {
  let logger: MemoryLogger;

  beforeEach(() => {
    logger = new MemoryLogger();
    setRootLogger(logger);
  });

  afterEach(() => {
    resetDefaultLogger();
  });

  specTest(
    'a job runs at each occurrence',
    {
      feature: FEATURE,
      requirement: 'occurrence-runs',
      check: 'a-started-application-runs-the-job-at-each-occurrence',
    },
    async () => {
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      const runs: ScheduledRun[] = [];
      scheduler.add(
        '* * * * *',
        async (run) => {
          runs.push(run);
        },
        { name: 'tick', replicas: 'each' },
      );
      scheduler.bind(undefined);
      scheduler.start();
      await clock.advance(29_000);
      expect(runs).toHaveLength(0);
      await clock.advance(1000);
      await clock.advance(120_000);
      expect(runs.map((run) => run.occurrence.toISOString())).toEqual([
        '2026-12-01T10:01:00.000Z',
        '2026-12-01T10:02:00.000Z',
        '2026-12-01T10:03:00.000Z',
      ]);
      expect(runs[0]?.job).toBe('tick');
      await scheduler.stop();
    },
  );

  specTest(
    'an occurrence is skipped while the previous run still runs',
    {
      feature: FEATURE,
      requirement: 'occurrence-runs',
      check: 'an-occurrence-is-skipped-while-the-previous-run-still-runs',
    },
    async () => {
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      let started = 0;
      let finish!: () => void;
      scheduler.add(
        '* * * * *',
        () => {
          started++;
          return new Promise<void>((resolve) => {
            finish = resolve;
          });
        },
        { name: 'slow', replicas: 'each' },
      );
      scheduler.bind(undefined);
      scheduler.start();
      await clock.advance(30_000);
      await clock.advance(60_000);
      expect(started).toBe(1);
      expect(logger.entries.some((entry) => entry.message.includes('its previous run still runs'))).toBe(true);
      finish();
      await settle();
      await clock.advance(60_000);
      expect(started).toBe(2);
      finish();
      await scheduler.stop();
    },
  );

  specTest(
    'a failed run keeps the schedule',
    { feature: FEATURE, requirement: 'occurrence-runs', check: 'a-failed-run-keeps-the-schedule' },
    async () => {
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      let runs = 0;
      scheduler.add(
        '* * * * *',
        async () => {
          runs++;
          throw new Error('boom');
        },
        { name: 'flaky', replicas: 'each' },
      );
      scheduler.bind(undefined);
      scheduler.start();
      await clock.advance(90_000);
      expect(runs).toBe(2);
      expect(logger.entries.filter((entry) => entry.message === 'scheduled job failed')).toHaveLength(2);
      await scheduler.stop();
    },
  );

  specTest(
    'two replicas sharing a lock run an occurrence once',
    {
      feature: FEATURE,
      requirement: 'single-run-across-replicas',
      check: 'two-replicas-sharing-a-lock-run-an-occurrence-once',
    },
    async () => {
      const lock = new MemoryLock();
      const context = await contextWith(lock);
      const clock = new FakeClock(START);
      const runs: string[] = [];
      const replicas = ['a', 'b'].map((replica) => {
        const scheduler = new Scheduler(clock);
        scheduler.add(
          '* * * * *',
          async () => {
            runs.push(replica);
          },
          { name: 'report' },
        );
        scheduler.bind(context);
        scheduler.start();
        return scheduler;
      });
      await clock.advance(30_000 + 2 * 60_000);
      expect(runs).toHaveLength(3);
      expect(lock.acquired).toBe(3);
      await Promise.all(replicas.map((scheduler) => scheduler.stop()));
      expect(lock.holders.size).toBe(0);
      await context.close();
    },
  );

  specTest(
    'the lease outlives a short run by the skew tolerance',
    {
      feature: FEATURE,
      requirement: 'single-run-across-replicas',
      check: 'the-lease-outlives-a-short-run-by-the-skew-tolerance',
    },
    async () => {
      const lock = new MemoryLock();
      const context = await contextWith(lock);
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      scheduler.add('0 * * * *', async () => {}, { name: 'hourly' });
      scheduler.bind(context);
      scheduler.start();
      await clock.advance(Date.parse('2026-12-01T11:00:00Z') - START);
      expect(lock.holders.has('hourly')).toBe(true);
      // A replica whose clock lags 20 seconds finds the lease held.
      await clock.advance(20_000);
      expect(await lock.tryAcquire('hourly')).toBeUndefined();
      await clock.advance(10_000);
      expect(lock.holders.has('hourly')).toBe(false);

      // Every minute: half the 60-second gap is 30 seconds.
      const short = new Scheduler(clock);
      short.add('* * * * *', async () => {}, { name: 'minutely' });
      short.bind(context);
      short.start();
      await clock.advance(60_000 - ((clock.now() / 1000) % 60) * 1000);
      expect(lock.holders.has('minutely')).toBe(true);
      await clock.advance(29_999);
      expect(lock.holders.has('minutely')).toBe(true);
      await clock.advance(1);
      expect(lock.holders.has('minutely')).toBe(false);
      await scheduler.stop();
      await short.stop();
      await context.close();
    },
  );

  specTest(
    'a once job without a schedule lock fails to bind',
    {
      feature: FEATURE,
      requirement: 'stated-per-replica-run',
      check: 'a-once-job-without-a-schedule-lock-fails-start',
    },
    async () => {
      const scheduler = new Scheduler(new FakeClock(START));
      scheduler.add('@daily', async () => {}, { name: 'digest' });
      expect(() => scheduler.bind(undefined)).toThrow(
        `scheduled job "digest" runs once across replicas, and the application provides no ScheduleLock`,
      );
      const context = await contextWith();
      expect(() => scheduler.bind(context)).toThrow(`declare { replicas: 'each' }`);
      await context.close();
    },
  );

  specTest(
    'an each-replica job runs without a lock',
    { feature: FEATURE, requirement: 'stated-per-replica-run', check: 'an-each-replica-job-runs-without-a-lock' },
    async () => {
      const lock = new MemoryLock();
      const context = await contextWith(lock);
      const clock = new FakeClock(START);
      const runs: string[] = [];
      const replicas = ['a', 'b'].map((replica) => {
        const scheduler = new Scheduler(clock);
        scheduler.add(
          '* * * * *',
          async () => {
            runs.push(replica);
          },
          { name: 'warm', replicas: 'each' },
        );
        scheduler.bind(context);
        scheduler.start();
        return scheduler;
      });
      await clock.advance(30_000);
      expect([...runs].sort((a, b) => a.localeCompare(b))).toEqual(['a', 'b']);
      expect(lock.acquired).toBe(0);
      await Promise.all(replicas.map((scheduler) => scheduler.stop()));
      await context.close();
    },
  );

  specTest(
    'a run resolves scoped dependencies from its own scope',
    { feature: FEATURE, requirement: 'run-context', check: 'a-run-resolves-scoped-dependencies-from-its-own-scope' },
    async () => {
      class RunState {
        static created = 0;
        readonly id = ++RunState.created;
      }
      const context = new ContainerContext('test');
      context.getRoot().register(provide(RunState, () => new RunState(), { scope: 'scoped' }));
      await context.start();
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      const seen: number[] = [];
      scheduler.add(
        '* * * * *',
        async () => {
          const first = resolve(RunState);
          expect(resolve(RunState)).toBe(first);
          seen.push(first.id);
        },
        { name: 'scoped', replicas: 'each' },
      );
      scheduler.bind(context);
      scheduler.start();
      await clock.advance(90_000);
      expect(seen).toEqual([1, 2]);
      await scheduler.stop();
      await context.close();
    },
  );

  specTest(
    'a run is traced and logged with its job and occurrence',
    { feature: FEATURE, requirement: 'run-context', check: 'a-run-is-traced-and-logged-with-its-job-and-occurrence' },
    async () => {
      class RunState {}
      const lock = new MemoryLock();
      const context = new ContainerContext('test');
      context.getRoot().register(provide(ScheduleLock, () => lock));
      context.getRoot().register(provide(RunState, () => new RunState(), { scope: 'scoped' }));
      await context.start();
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      let traceId: string | undefined;
      let state: RunState | undefined;
      scheduler.add(
        '* * * * *',
        async () => {
          traceId = tryContext<{ traceId?: string }>()?.traceId;
          state = resolve(RunState);
          clock.current += 250;
        },
        { name: 'traced' },
      );
      scheduler.bind(context);
      scheduler.start();
      await clock.advance(30_000);
      // The run holds both its trace and its DI scope.
      expect(traceId).toMatch(/^[0-9a-f]{32}$/);
      expect(state).toBeInstanceOf(RunState);
      const started = logger.entries.find((entry) => entry.message === 'scheduled job started');
      const ended = logger.entries.find((entry) => entry.message === 'scheduled job ended');
      expect(JSON.stringify(started)).toContain('"job":"traced"');
      expect(JSON.stringify(started)).toContain('2026-12-01T10:01:00.000Z');
      expect(JSON.stringify(ended)).toContain('"durationMs":250');
      await scheduler.stop();
      await context.close();
    },
  );

  specTest(
    'a late timer past the skew tolerance skips the occurrence',
    {
      feature: FEATURE,
      requirement: 'occurrence-runs',
      check: 'an-occurrence-reached-past-the-skew-tolerance-is-skipped',
    },
    async () => {
      const lock = new MemoryLock();
      const context = await contextWith(lock);
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      const runs: string[] = [];
      scheduler.add(
        '0 * * * *',
        async (run) => {
          runs.push(run.occurrence.toISOString());
        },
        { name: 'hourly' },
      );
      scheduler.bind(context);
      scheduler.start();
      // The 11:00 timer fires 31 seconds late: skipped, and the lease is not taken.
      clock.jump(Date.parse('2026-12-01T11:00:31Z') - START);
      await clock.advance(0);
      expect(runs).toEqual([]);
      expect(lock.acquired).toBe(0);
      expect(logger.entries.some((entry) => entry.message.includes('past the skew tolerance'))).toBe(true);
      // The 12:00 timer fires 20 seconds late: within the tolerance, it runs.
      clock.jump(Date.parse('2026-12-01T12:00:20Z') - clock.now());
      await clock.advance(0);
      expect(runs).toEqual(['2026-12-01T12:00:00.000Z']);
      await scheduler.stop();
      await context.close();
    },
  );

  specTest(
    'a lease obtained past the skew tolerance is released without a run',
    {
      feature: FEATURE,
      requirement: 'occurrence-runs',
      check: 'an-occurrence-reached-past-the-skew-tolerance-is-skipped',
    },
    async () => {
      const clock = new FakeClock(START);
      const lock = new MemoryLock();
      const slow: ScheduleLock = {
        tryAcquire: async (job) => {
          clock.jump(31_000);
          return lock.tryAcquire(job);
        },
      };
      const context = await contextWith(slow);
      const scheduler = new Scheduler(clock);
      let runs = 0;
      scheduler.add(
        '0 * * * *',
        async () => {
          runs++;
        },
        { name: 'hourly' },
      );
      scheduler.bind(context);
      scheduler.start();
      await clock.advance(Date.parse('2026-12-01T11:00:00Z') - START);
      expect(runs).toBe(0);
      expect(lock.acquired).toBe(1);
      expect(lock.holders.size).toBe(0);
      await scheduler.stop();
      await context.close();
    },
  );

  specTest(
    'stop waits for a running job and aborts its signal',
    { feature: FEATURE, requirement: 'stop-drain', check: 'stop-waits-for-a-running-job-and-aborts-its-signal' },
    async () => {
      const lock = new MemoryLock();
      const context = await contextWith(lock);
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      let finished = false;
      scheduler.add(
        '* * * * *',
        (run) =>
          new Promise<void>((resolve) => {
            run.signal.addEventListener('abort', () =>
              setTimeout(() => {
                finished = true;
                resolve();
              }, 5),
            );
          }),
        { name: 'long' },
      );
      scheduler.bind(context);
      scheduler.start();
      await clock.advance(30_000);
      expect(lock.holders.has('long')).toBe(true);
      await scheduler.stop();
      expect(finished).toBe(true);
      expect(lock.holders.size).toBe(0);
      await context.close();
    },
  );

  specTest(
    'stop stops waiting for a job that ignores its signal',
    { feature: FEATURE, requirement: 'stop-drain', check: 'stop-stops-waiting-for-a-job-that-ignores-its-signal' },
    async () => {
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      scheduler.add('* * * * *', () => new Promise<void>(() => {}), { name: 'stubborn', replicas: 'each' });
      scheduler.bind(undefined);
      scheduler.start();
      await clock.advance(30_000);
      let stopped = false;
      const stopping = scheduler.stop().then(() => {
        stopped = true;
      });
      await clock.advance(STOP_DRAIN_MS - 1);
      expect(stopped).toBe(false);
      await clock.advance(1);
      await stopping;
      expect(stopped).toBe(true);
      const warning = logger.entries.find((entry) => entry.message.includes('ignore their signal'));
      expect(JSON.stringify(warning)).toContain('stubborn');
    },
  );

  specTest(
    'no occurrence fires after stop',
    { feature: FEATURE, requirement: 'stop-drain', check: 'no-occurrence-fires-after-stop' },
    async () => {
      const clock = new FakeClock(START);
      const scheduler = new Scheduler(clock);
      let runs = 0;
      scheduler.add(
        '* * * * *',
        async () => {
          runs++;
        },
        { name: 'stopped', replicas: 'each' },
      );
      scheduler.bind(undefined);
      scheduler.start();
      await scheduler.stop();
      expect(clock.pending).toBe(0);
      await clock.advance(10 * 60_000);
      expect(runs).toBe(0);
    },
  );
});

describe('Application.schedule', () => {
  afterEach(() => {
    resetDefaultLogger();
  });

  specTest(
    'refuses an invalid expression with the job named',
    {
      feature: FEATURE,
      requirement: 'invalid-declaration',
      check: 'an-invalid-expression-names-the-job-the-expression-and-its-field',
    },
    () => {
      expect(() => application().schedule('61 * * * *', async function report() {})).toThrow(
        'scheduled job "report": invalid cron expression "61 * * * *": minute field "61" is outside 0-59',
      );
    },
  );

  it('refuses a job declared after start', async () => {
    setRootLogger(new MemoryLogger());
    const app = application();
    await app.start();
    try {
      expect(() => app.schedule('@daily', async function late() {}, { replicas: 'each' })).toThrow(
        'scheduled job "late" with cron expression "@daily" is declared after start()',
      );
    } finally {
      await app.stop();
    }
  });

  it('refuses replicas other than once or each', () => {
    expect(() =>
      application().schedule('@daily', async function report() {}, {
        replicas: 'one' as unknown as 'once',
      }),
    ).toThrow(`scheduled job "report" with cron expression "@daily" declares replicas "one": use 'once' or 'each'`);
  });

  it('refuses a job a plugin declares while the application starts', async () => {
    setRootLogger(new MemoryLogger());
    const app = application();
    app.use({
      start: () => {
        app.schedule('* * * * *', async function fromPlugin() {}, { replicas: 'each' });
      },
    });
    await expect(app.start()).rejects.toThrow(
      'scheduled job "fromPlugin" with cron expression "* * * * *" is declared after start()',
    );
  });

  specTest(
    'refuses an unknown time zone',
    { feature: FEATURE, requirement: 'invalid-declaration', check: 'an-unknown-time-zone-is-refused' },
    () => {
      expect(() => application().schedule('@daily', async function report() {}, { timeZone: 'Mars/Olympus' })).toThrow(
        'scheduled job "report" with cron expression "@daily": unknown time zone "Mars/Olympus"',
      );
    },
  );

  specTest(
    'refuses a job without a name or with a taken name',
    {
      feature: FEATURE,
      requirement: 'invalid-declaration',
      check: 'a-job-without-a-name-or-with-a-taken-name-is-refused',
    },
    () => {
      expect(() => application().schedule('@daily', async () => {})).toThrow(CronExpressionError);
      expect(() => application().schedule('@daily', async () => {})).toThrow('scheduled job "@daily" has no name');
      expect(() =>
        application()
          .schedule('@daily', async () => {}, { name: 'twice' })
          .schedule('@hourly', async () => {}, { name: 'twice' }),
      ).toThrow('scheduled job "twice" with cron expression "@hourly" is declared twice');
    },
  );

  specTest(
    'start fails before plugins start when a once job finds no lock',
    {
      feature: FEATURE,
      requirement: 'stated-per-replica-run',
      check: 'a-once-job-without-a-schedule-lock-fails-start',
    },
    async () => {
      setRootLogger(new MemoryLogger());
      let started = false;
      const app = application()
        .use({
          start: () => {
            started = true;
          },
        })
        .schedule('@daily', async function digest() {});
      await expect(app.start()).rejects.toThrow('scheduled job "digest" runs once across replicas');
      expect(started).toBe(false);
      expect(app.isRunning()).toBe(false);
    },
  );

  specTest(
    'no occurrence runs before the application is ready',
    { feature: FEATURE, requirement: 'occurrence-runs', check: 'no-occurrence-runs-before-the-application-is-ready' },
    async () => {
      setRootLogger(new MemoryLogger());
      const runs: string[] = [];
      setSystemTime(new Date('2026-12-01T10:00:59.990Z'));
      const app = application()
        .use({
          start: async () => {
            // Startup crosses the 10:01 occurrence.
            await delay(30);
            setSystemTime(new Date('2026-12-01T10:01:59.990Z'));
          },
        })
        .schedule(
          '* * * * *',
          async (run) => {
            runs.push(run.occurrence.toISOString());
          },
          {
            name: 'tick',
            replicas: 'each',
          },
        );
      try {
        await app.start();
        await delay(30);
        expect(runs).toEqual([]);
        setSystemTime(new Date('2026-12-01T10:02:00.000Z'));
        await delay(30);
        expect(runs).toEqual(['2026-12-01T10:02:00.000Z']);
      } finally {
        await app.stop();
        setSystemTime();
      }
    },
  );

  specTest(
    'two started applications sharing a lock run an occurrence once',
    {
      feature: FEATURE,
      requirement: 'single-run-across-replicas',
      check: 'two-replicas-sharing-a-lock-run-an-occurrence-once',
    },
    async () => {
      setRootLogger(new MemoryLogger());
      const lock = new MemoryLock();
      const runs: string[] = [];
      setSystemTime(new Date('2026-12-01T10:00:59.990Z'));
      const replicas = ['a', 'b'].map((replica) =>
        application()
          .provide(ScheduleLock, () => lock)
          .schedule(
            '* * * * *',
            async () => {
              runs.push(replica);
            },
            { name: 'report' },
          ),
      );
      try {
        await Promise.all(replicas.map((app) => app.start()));
        await delay(30);
        expect(runs).toEqual([]);
        setSystemTime(new Date('2026-12-01T10:01:00.000Z'));
        await delay(30);
        expect(runs).toHaveLength(1);
        expect(lock.acquired).toBe(1);
      } finally {
        await Promise.all(replicas.map((app) => app.stop()));
        setSystemTime();
      }
      expect(lock.holders.size).toBe(0);
    },
  );
});
