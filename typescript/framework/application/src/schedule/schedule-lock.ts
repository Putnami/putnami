import { type NamedToken, named } from '@putnami/runtime';

/**
 * A lease on one scheduled job, held by one replica at a time. The scheduler
 * releases it once the run ended and the skew tolerance elapsed.
 */
export interface ScheduleLease {
  release(): Promise<void>;
}

/**
 * Grants a scheduled job declared with `replicas: 'once'` the right to run an
 * occurrence. Provide one under the {@link ScheduleLock} token: `sql()` from
 * `@putnami/database` provides a Postgres advisory lock.
 *
 * @example
 * ```typescript
 * application().provide(ScheduleLock, () => new MyLock());
 * ```
 */
export interface ScheduleLock {
  /**
   * The lease on the job when no other holder has it, otherwise undefined.
   * Never waits for another holder.
   */
  tryAcquire(job: string): Promise<ScheduleLease | undefined>;
}

/** The DI token of the application's {@link ScheduleLock}. */
export const ScheduleLock: NamedToken<ScheduleLock> = named<ScheduleLock>('ScheduleLock');
