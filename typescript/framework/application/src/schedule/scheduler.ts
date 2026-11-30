import { type ContainerContext, useLogger } from '@putnami/runtime';
import { startTelemetrySpan } from '../telemetry/client-telemetry';
import { assertTimeZone, CronExpressionError, type CronSchedule, nextOccurrence, parseCron } from './cron';
import { type ScheduleLease, ScheduleLock } from './schedule-lock';

/** `'once'` runs an occurrence on one replica; `'each'` runs it on every replica. */
export type ScheduledJobReplicas = 'once' | 'each';

export interface ScheduleOptions {
  /**
   * The job's name: its lease key across replicas, and the name its logs and
   * span carry. Defaults to the job function's name.
   */
  name?: string;
  /** The IANA time zone the expression reads in. Defaults to `UTC`. */
  timeZone?: string;
  /**
   * `'once'` (the default) runs each occurrence on the one replica that
   * obtains the job's lease from the application's {@link ScheduleLock}.
   * `'each'` runs it on every replica and takes no lease.
   */
  replicas?: ScheduledJobReplicas;
}

/** What a run of a scheduled job receives. */
export interface ScheduledRun {
  /** The job's name. */
  readonly job: string;
  /** The occurrence this run stands for. */
  readonly occurrence: Date;
  /** Aborts when the application stops. */
  readonly signal: AbortSignal;
}

export type ScheduledJob = (run: ScheduledRun) => Promise<void> | void;

/** The longest a replica holds a lease past the occurrence, absorbing a lagging clock. */
export const SKEW_TOLERANCE_MS = 30_000;

/** The longest stop() waits for running jobs, below the application's shutdown deadline. */
export const STOP_DRAIN_MS = 5000;

/** The longest delay a timer accepts. */
const MAX_TIMER_MS = 2 ** 31 - 1;

/** The scheduler's source of time; tests pass their own. */
export interface SchedulerClock {
  now(): number;
  setTimer(callback: () => void, delayMs: number): unknown;
  clearTimer(handle: unknown): void;
}

const systemClock: SchedulerClock = {
  now: () => Date.now(),
  setTimer: (callback, delayMs) => setTimeout(callback, delayMs),
  clearTimer: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
};

interface JobState {
  readonly name: string;
  readonly schedule: CronSchedule;
  readonly timeZone: string;
  readonly replicas: ScheduledJobReplicas;
  readonly job: ScheduledJob;
  timer?: unknown;
  running?: Promise<void>;
  controller?: AbortController;
}

interface HeldLease {
  readonly lease: ScheduleLease;
  timer?: unknown;
}

/**
 * Runs an application's scheduled jobs: one timer per job, armed for its next
 * occurrence while the application runs.
 */
export class Scheduler {
  private readonly jobs = new Map<string, JobState>();
  private readonly held = new Set<HeldLease>();
  private readonly releasing = new Set<Promise<void>>();
  private context?: ContainerContext;
  private lock?: ScheduleLock;
  private started = false;
  private bound = false;

  constructor(private readonly clock: SchedulerClock = systemClock) {}

  get size(): number {
    return this.jobs.size;
  }

  /**
   * Declare a job. `closed` refuses it once the application began starting.
   *
   * @throws {CronExpressionError} when the expression, the time zone, the
   *   replicas or the name cannot be scheduled, or once the scheduler is bound
   */
  add(expression: string, job: ScheduledJob, options: ScheduleOptions = {}, closed = false): void {
    const name = options.name ?? job.name;
    const declared = `scheduled job "${name || expression}" with cron expression "${expression}"`;
    if (this.bound || this.started || closed) {
      throw new CronExpressionError(
        `${declared} is declared after start(): declare every job before the application starts`,
      );
    }
    if (!name) {
      throw new CronExpressionError(
        `scheduled job "${expression}" has no name: pass { name } or a named function, its lease key across replicas`,
      );
    }
    if (this.jobs.has(name)) {
      throw new CronExpressionError(`${declared} is declared twice: give each job a name of its own`);
    }
    const replicas = options.replicas ?? 'once';
    if (replicas !== 'once' && replicas !== 'each') {
      throw new CronExpressionError(`${declared} declares replicas "${String(replicas)}": use 'once' or 'each'`);
    }
    const timeZone = options.timeZone ?? 'UTC';
    let schedule: CronSchedule;
    try {
      schedule = parseCron(expression);
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      throw new CronExpressionError(`scheduled job "${name}": ${detail}`);
    }
    try {
      assertTimeZone(timeZone);
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      throw new CronExpressionError(`scheduled job "${name}" with cron expression "${expression}": ${detail}`);
    }
    this.jobs.set(name, { name, schedule, timeZone, replicas, job });
  }

  /**
   * Bind the started DI context: runs take their scope from it, and jobs
   * declared with `replicas: 'once'` their lease from its {@link ScheduleLock}.
   *
   * @throws {Error} when a `'once'` job finds no ScheduleLock
   */
  bind(context: ContainerContext | undefined): void {
    this.bound = true;
    this.context = context;
    this.lock = undefined;
    const once = [...this.jobs.values()].filter((job) => job.replicas === 'once');
    if (once.length === 0) return;
    if (context?.has(ScheduleLock)) {
      this.lock = context.get(ScheduleLock);
      return;
    }
    const names = once.map((job) => `"${job.name}"`).join(', ');
    throw new Error(
      `scheduled job ${names} runs once across replicas, and the application provides no ScheduleLock: ` +
        `use sql() from @putnami/database, provide a ScheduleLock, or declare { replicas: 'each' } to run it on every replica`,
    );
  }

  /** Arm every job for its next occurrence. */
  start(): void {
    if (this.started) return;
    this.started = true;
    for (const job of this.jobs.values()) {
      try {
        this.arm(job, this.clock.now());
      } catch (error) {
        useLogger('schedule').error('scheduled job not armed: it has no next occurrence', error, { job: job.name });
      }
    }
  }

  /**
   * Fire no further occurrence, abort the running jobs' signals, wait for
   * those runs to end, at most {@link STOP_DRAIN_MS}, then release every lease
   * still held. A run still going then is logged by name and no longer awaited.
   */
  async stop(): Promise<void> {
    this.bound = false;
    if (!this.started) return;
    this.started = false;
    const running: Promise<void>[] = [];
    for (const job of this.jobs.values()) {
      if (job.timer !== undefined) this.clock.clearTimer(job.timer);
      job.timer = undefined;
      job.controller?.abort(new Error('the application is stopping'));
      if (job.running) running.push(job.running);
    }
    await this.drain(running);
    for (const held of [...this.held]) this.release(held);
    await Promise.allSettled([...this.releasing]);
  }

  private async drain(running: Promise<void>[]): Promise<void> {
    if (running.length === 0) return;
    let timer: unknown;
    const expired = new Promise<boolean>((resolve) => {
      timer = this.clock.setTimer(() => resolve(true), STOP_DRAIN_MS);
    });
    const ended = Promise.allSettled(running).then(() => false);
    const timedOut = await Promise.race([ended, expired]);
    this.clock.clearTimer(timer);
    if (timedOut) {
      const still = [...this.jobs.values()].filter((job) => job.running).map((job) => job.name);
      useLogger('schedule').warn('stopped without waiting for scheduled jobs that ignore their signal', {
        jobs: still.join(', '),
        waitedMs: STOP_DRAIN_MS,
      });
    }
  }

  private arm(job: JobState, from: number): void {
    const occurrence = nextOccurrence(job.schedule, new Date(from), job.timeZone).getTime();
    this.wait(job, occurrence);
  }

  private wait(job: JobState, occurrence: number): void {
    const delay = Math.max(0, occurrence - this.clock.now());
    job.timer = this.clock.setTimer(() => this.wake(job, occurrence), Math.min(delay, MAX_TIMER_MS));
  }

  private wake(job: JobState, occurrence: number): void {
    job.timer = undefined;
    if (!this.started) return;
    const now = this.clock.now();
    if (now < occurrence) {
      this.wait(job, occurrence);
      return;
    }
    try {
      // An occurrence the process slept through is not caught up: the next one
      // is the first after now.
      this.arm(job, Math.max(occurrence, now));
    } catch (error) {
      useLogger('schedule').error('scheduled job stopped: it has no next occurrence', error, { job: job.name });
    }
    this.fire(job, occurrence);
  }

  private fire(job: JobState, occurrence: number): void {
    const fields = { job: job.name, occurrence: new Date(occurrence).toISOString() };
    if (job.running) {
      useLogger('schedule').warn('scheduled job skipped an occurrence: its previous run still runs', fields);
      return;
    }
    const run = this.execute(job, occurrence, fields).finally(() => {
      job.running = undefined;
      job.controller = undefined;
    });
    job.running = run;
  }

  /**
   * The instant past which this process no longer runs an occurrence: the
   * occurrence plus the skew tolerance, so a late timer or a slow lease never
   * runs an occurrence another replica already ran and released.
   */
  private deadline(job: JobState, occurrence: number): number {
    return occurrence + this.skewTolerance(job, occurrence);
  }

  private late(deadline: number, fields: Record<string, string>): boolean {
    if (this.clock.now() <= deadline) return false;
    useLogger('schedule').warn('scheduled job skipped an occurrence: it was reached past the skew tolerance', fields);
    return true;
  }

  private async execute(job: JobState, occurrence: number, fields: Record<string, string>): Promise<void> {
    const logger = useLogger('schedule');
    let deadline: number;
    try {
      deadline = this.deadline(job, occurrence);
    } catch (error) {
      logger.error('scheduled job skipped an occurrence: it has no next occurrence', error, fields);
      return;
    }
    if (this.late(deadline, fields)) return;
    let lease: ScheduleLease | undefined;
    if (job.replicas === 'once') {
      try {
        lease = await this.lock?.tryAcquire(job.name);
      } catch (error) {
        logger.error('scheduled job skipped an occurrence: its lease could not be acquired', error, fields);
        return;
      }
      if (!lease) {
        logger.debug('scheduled job skipped an occurrence: another replica holds its lease', fields);
        return;
      }
    }
    if (!this.started || this.late(deadline, fields)) {
      if (lease) this.hold(lease, 0);
      return;
    }
    const controller = new AbortController();
    job.controller = controller;
    const scheduled: ScheduledRun = { job: job.name, occurrence: new Date(occurrence), signal: controller.signal };
    try {
      if (this.context) {
        await this.context.scope(() => this.traced(job, scheduled, fields));
      } else {
        await this.traced(job, scheduled, fields);
      }
    } finally {
      if (lease) this.hold(lease, deadline);
    }
  }

  /** Run the job in a root span, inside the scope the caller entered, and log its start, end or failure. */
  private async traced(job: JobState, scheduled: ScheduledRun, fields: Record<string, string>): Promise<void> {
    const logger = useLogger('schedule');
    const span = startTelemetrySpan({
      name: `job ${job.name}`,
      kind: 'internal',
      newRoot: true,
      attributes: { 'job.name': job.name, 'job.occurrence': fields['occurrence'] ?? '' },
    });
    const startedAt = this.clock.now();
    await span.run(async () => {
      logger.info('scheduled job started', fields);
      try {
        await job.job(scheduled);
        span.finish();
        logger.info('scheduled job ended', { ...fields, durationMs: this.clock.now() - startedAt });
      } catch (error) {
        span.finish({ code: 'error' });
        logger.error('scheduled job failed', error, { ...fields, durationMs: this.clock.now() - startedAt });
      }
    });
  }

  /** 30 seconds, or half the gap to the next occurrence when that is shorter. */
  private skewTolerance(job: JobState, occurrence: number): number {
    const next = nextOccurrence(job.schedule, new Date(occurrence), job.timeZone).getTime();
    return Math.min(SKEW_TOLERANCE_MS, Math.floor((next - occurrence) / 2));
  }

  private hold(lease: ScheduleLease, until: number): void {
    const held: HeldLease = { lease };
    this.held.add(held);
    const remaining = until - this.clock.now();
    if (remaining <= 0 || !this.started) {
      this.release(held);
      return;
    }
    held.timer = this.clock.setTimer(() => this.release(held), remaining);
  }

  private release(held: HeldLease): void {
    if (!this.held.delete(held)) return;
    if (held.timer !== undefined) this.clock.clearTimer(held.timer);
    const released = held.lease
      .release()
      .catch((error: unknown) => useLogger('schedule').warn('a scheduled job lease could not be released', error))
      .finally(() => this.releasing.delete(released));
    this.releasing.add(released);
  }
}
