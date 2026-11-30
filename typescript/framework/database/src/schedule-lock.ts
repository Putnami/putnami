import type { ScheduleLease, ScheduleLock } from '@putnami/application';
import { database } from './factory';
import type { ReservedSqlClient, SqlClient } from './sql-client';

/** The advisory-lock key of a scheduled job on a datasource, hashed server side with hashtext(). */
export function scheduleLockKey(datasource: string, job: string): string {
  return `putnami.schedule:${datasource}:${job}`;
}

export interface PostgresScheduleLockOptions {
  /** The datasource the locks live on and their keys name. Defaults to `default`. */
  datasource?: string;
  /** The client of that datasource; defaults to `database(datasource)`. */
  client?: () => Promise<SqlClient>;
}

/** One reserved connection and the keys its leases hold on it. */
interface Session {
  readonly connection: Promise<ReservedSqlClient>;
  readonly keys: Set<string>;
  /** A statement failed on it: no new lease uses it, and its last lease returns it. */
  failed: boolean;
}

/**
 * A {@link ScheduleLock} backed by Postgres session advisory locks. The
 * leases of one lock are held on one connection it reserves while it holds
 * any lease and returns to the pool with the last one, so concurrent jobs take
 * one pooled connection. A key held elsewhere, or already by this lock, yields
 * no lease. A statement that fails retires the connection: later leases
 * reserve another, and a connection that drops releases its locks, so a
 * crashed replica never keeps a job from running.
 */
export class PostgresScheduleLock implements ScheduleLock {
  private readonly datasource: string;
  private readonly client: () => Promise<SqlClient>;
  private readonly held = new Set<string>();
  private current?: Session;

  constructor(options: PostgresScheduleLockOptions = {}) {
    this.datasource = options.datasource ?? 'default';
    this.client = options.client ?? (() => database(options.datasource));
  }

  async tryAcquire(job: string): Promise<ScheduleLease | undefined> {
    const key = scheduleLockKey(this.datasource, job);
    if (this.held.has(key)) return undefined;
    this.held.add(key);
    const session = this.session();
    session.keys.add(key);
    let locked = false;
    try {
      const connection = await session.connection;
      const rows = await connection`SELECT pg_try_advisory_lock(hashtext(${key})::bigint) AS locked`;
      locked = rows[0]?.['locked'] === true;
    } catch (error) {
      this.fail(session);
      throw error;
    } finally {
      if (!locked) this.forget(session, key);
    }
    if (!locked) return undefined;
    let released = false;
    return {
      release: async () => {
        if (released) return;
        released = true;
        try {
          const connection = await session.connection;
          await connection`SELECT pg_advisory_unlock(hashtext(${key})::bigint)`;
        } catch (error) {
          // A failed unlock means a lost connection, which released the lock.
          this.fail(session);
          throw error;
        } finally {
          this.forget(session, key);
        }
      },
    };
  }

  /** The session new leases use, reserving a connection when none is usable. */
  private session(): Session {
    if (this.current && !this.current.failed) return this.current;
    const connection = Promise.resolve()
      .then(() => this.client())
      .then((client) => client.reserve());
    const session: Session = { connection, keys: new Set(), failed: false };
    connection.catch(() => this.fail(session));
    this.current = session;
    return session;
  }

  private fail(session: Session): void {
    session.failed = true;
    if (this.current === session) this.current = undefined;
  }

  /** Drop a key; a session left without keys returns its connection to the pool. */
  private forget(session: Session, key: string): void {
    this.held.delete(key);
    session.keys.delete(key);
    if (session.keys.size > 0) return;
    if (this.current === session) this.current = undefined;
    session.connection.then((connection) => connection.release()).catch(() => undefined);
  }
}
