import { type Context, runInContext, useLogger } from '@putnami/runtime';

/** One unit of work a request hands to `ctx.defer`. */
export type DeferredTask = () => unknown;

/**
 * The work one request deferred, in registration order. It holds the tasks
 * until the server hands the response over, then runs them through the
 * runner it was handed to; a task deferred later, while they run or after
 * they ran, runs through the same runner.
 */
export class DeferredTasks {
  private tasks: DeferredTask[];
  private next = 0;
  /** Whether a run is scheduled or running: one run owns the queue at a time. */
  private active = false;
  private runner: ((tasks: DeferredTasks) => void) | undefined = undefined;

  constructor(first: DeferredTask) {
    this.tasks = [first];
  }

  add(task: DeferredTask): void {
    this.tasks.push(task);
    if (this.runner !== undefined && !this.active) {
      this.active = true;
      this.runner(this);
    }
  }

  /** Hands the tasks to `runner`, which runs them now and again each time a task is added once they ran. */
  handOver(runner: (tasks: DeferredTasks) => void): void {
    this.runner = runner;
    this.active = true;
    runner(this);
  }

  /**
   * Runs the tasks not run yet, one after the other, including those added
   * while it runs; a failure is logged and the next task runs.
   */
  async run(): Promise<void> {
    try {
      while (this.next < this.tasks.length) {
        const task = this.tasks[this.next++];
        try {
          await task();
        } catch (error) {
          useLogger().error('Deferred work failed', error);
        }
      }
    } finally {
      // Nothing left: the queue is released, and a later task schedules a new run.
      this.tasks = [];
      this.next = 0;
      this.active = false;
    }
  }
}

/** Resolves once the current turn of the event loop, the one that hands the response over, is done. */
const afterHandover = (): Promise<void> => new Promise((resolve) => setImmediate(resolve));

/** The context one run of deferred tasks runs in, and what ends it. */
export interface DeferredRun {
  context: Context;
  after?: () => unknown;
}

/**
 * The deferred work of the requests one HTTP server serves: it starts each
 * request's tasks once the response is handed over, inside the request's
 * context, and lets a graceful stop wait for what is still pending.
 */
export class DeferredWork {
  /** The pending runs, each with the context it runs in. */
  private readonly pending = new Map<Promise<void>, Context>();

  /** How many runs are still pending. */
  get size(): number {
    return this.pending.size;
  }

  /**
   * Runs `tasks` once the response is handed over. Each run takes the
   * context it runs in, and what ends it (a scope's close), from `prepare`:
   * the first run once the response is out, a later one for tasks deferred
   * once the previous run ended.
   */
  start(tasks: DeferredTasks, prepare: (first: boolean) => DeferredRun): void {
    let first = true;
    tasks.handOver((handed) => {
      const { context, after: finish } = prepare(first);
      first = false;
      const run: Promise<void> = afterHandover()
        .then(() => runInContext(context, () => handed.run()))
        .then(
          (): unknown => finish?.(),
          (error: unknown) => {
            runInContext(context, () => useLogger().error('Deferred work failed', error));
            return finish?.();
          },
        )
        .then(
          () => undefined,
          (error: unknown) => {
            runInContext(context, () => useLogger().error('Request scope close failed', error));
          },
        );
      this.pending.set(run, context);
      void run.finally(() => this.pending.delete(run));
    });
  }

  /**
   * Waits for the pending runs, and for any they start, until `deadline`
   * resolves; returns the context of each run it abandons.
   */
  async settle(deadline: Promise<void>): Promise<Context[]> {
    let late = false;
    const lateness = deadline.then(() => {
      late = true;
    });
    while (this.pending.size > 0 && !late) {
      await Promise.race([Promise.all(this.pending.keys()), lateness]);
    }
    return [...this.pending.values()];
  }
}
