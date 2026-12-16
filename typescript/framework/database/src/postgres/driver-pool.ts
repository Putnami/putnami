import { SQL } from 'bun';
import { type CancelGate, isDriverCancel } from './statement-cancel';

/**
 * The physical pool the package runs on:
 * single-connection `Bun.SQL` instances, created as concurrent demand needs
 * them, up to `max`.
 *
 * `Bun.SQL`'s own pool dials every connection up to `max` whenever it has none
 * ready — on its first query and again after its idle timeout closed them
 * all — so a workload would hold `poolSize` backends from its first query and
 * reopen them all, each with its TLS and authentication handshake, after
 * every quiet period. This pool opens a connection only when every one it
 * holds is in use, hands out the most recently released one first so the
 * others reach their idle timeout, and makes an operation that finds `max`
 * in use, and none it may share, wait for one.
 *
 * A datasource operation names the `search_path` it needs. Once every member
 * is in use, it shares the least busy member whose session holds that path,
 * and its statement follows the others on that connection, as on `Bun.SQL`'s
 * own pool. A set,
 * a reservation, a transaction and a template call hold their member alone.
 *
 * It answers the members the clients use on a driver pool: the builders
 * (`pool(value)`, `json`, `array`), which come from an instance that never
 * runs a query; a template call, which runs one statement on a leased
 * connection; `reserve()`, `begin()`, `listen()` on an instance of its own,
 * and `end()`/`close()`. The datasource client also leases a member directly
 * through {@link leaseMember}, with the session state the pool keeps for it.
 *
 * Each member holds one connection, so the pool knows which connection a
 * statement runs on. It records the `search_path` that connection's session
 * holds ({@link MemberSession}) and forgets it whenever the connection closes:
 * `Bun.SQL` reports every close (idle timeout, lifetime, a server or network
 * error) through `onclose`, and fails the statements already sent on a closed
 * connection instead of replaying them on the next one. The client sends no
 * statement on a member whose path it has not verified, except the set
 * itself, and it checks the set against the close count.
 *
 * A member lives `maxLifetime` seconds. When the configuration leaves it at 0,
 * each member draws a lifetime between 45 and 90 minutes, as postgres.js did:
 * `Bun.SQL`'s own default never recycles a connection, and every connection
 * keeps one prepared statement per distinct statement text it ran. A negative
 * `maxLifetime` turns the lifetime off, as `Bun.SQL`'s default: a member never
 * retires, and giving one back reads no clock for its lifetime. The pool
 * retires the member itself, once no operation runs on it, when it next
 * leases a member or hands this one to a waiter: an operation on a member of
 * its own reads the pool clock once, at its lease. `Bun.SQL` would
 * retire a busy connection and run the statements queued on it on a new
 * session at the server-default `search_path`.
 *
 * Each member reads the process id and start time of its connection's
 * backend once per connection, in a statement it sends before the first
 * statement of an operation: one statement per connection, none per
 * operation. When the driver gives a statement up unanswered, its cancel can
 * then go on from another connection of the pool (see statement-cancel.ts):
 * the member serves no other operation, and the start time tells its backend
 * from a later one with the same process id. Like the `search_path` the pool
 * records, it needs each connection to keep one backend: a pooler that hands
 * a client's statements to several backends breaks both.
 */

/** The `Bun.SQL` options of the whole pool; `max` is its size. */
export type DriverPoolOptions = NonNullable<ConstructorParameters<typeof SQL>[0]> & {
  max?: number;
  maxLifetime?: number;
};

/** Builds one single-connection instance; a test seam. */
export type MemberFactory = (options: DriverPoolOptions) => SQL;

const realMember: MemberFactory = (options) => new SQL(options);

/** The backend of one connection: its process id, and its start, in seconds since the epoch, as text. */
export interface BackendId {
  readonly pid: number;
  readonly started: string;
}

/** How the pool tells the backend of a member's connection, and cancels what it runs from another; a test seam. */
export interface BackendCancel {
  /**
   * Reads the backend of `member`'s connection, in a statement sent before
   * this call returns; undefined when it cannot. It never rejects.
   */
  read(member: SQL): Promise<BackendId | undefined>;
  /**
   * Cancels, on `conn`, what `backend` runs, while it runs a statement:
   * true while that backend lives, false once it is gone.
   */
  cancel(conn: SQL, backend: BackendId): Promise<boolean>;
}

type Rows = Record<string, unknown>[];
type SentQuery = Promise<Rows> & { execute?(): unknown };

const realBackends: BackendCancel = {
  read(member) {
    const query = member`
      SELECT pid, extract(epoch FROM backend_start)::text AS started
      FROM pg_stat_get_activity(pg_backend_pid())` as unknown as SentQuery;
    // Sent now, so it goes before the statement the operation sends next.
    query.execute?.();
    return query.then(
      (rows) => {
        const row = rows[0];
        return row === undefined ? undefined : { pid: Number(row['pid']), started: String(row['started']) };
      },
      () => undefined,
    );
  },
  async cancel(conn, backend) {
    const rows = (await conn`
      SELECT CASE WHEN state = 'active' THEN pg_cancel_backend(pid) ELSE false END AS sent
      FROM pg_stat_get_activity(${backend.pid}::int)
      WHERE extract(epoch FROM backend_start)::text = ${backend.started}`) as unknown as Rows;
    return rows.length > 0;
  },
};

type Reserved = SQL & { release(): void };

/** The value of {@link MemberSession.searchPath} when the pool does not know it. */
export const UNKNOWN_SEARCH_PATH: unique symbol = Symbol('unknown search_path');

/** What the pool knows of the session of a member's connection. */
export interface MemberSession {
  /**
   * The `search_path` the session holds, as the datasource client set it: a
   * path, `''` for the server default, or {@link UNKNOWN_SEARCH_PATH} after a
   * close, a reservation or a transaction, which may have changed it.
   */
  searchPath: string | typeof UNKNOWN_SEARCH_PATH;
  /** Counts the closes of the member's connection; a set compares it before and after. */
  closes: number;
  /**
   * What the cancel of a statement on the member reads of it: see
   * {@link CancelGate}. Absent on a session the pool did not make.
   */
  readonly cancelGate?: CancelGate;
}

/** A member leased for one operation: its single-connection instance and its session state. */
export interface LeasedMember {
  readonly sql: SQL;
  readonly session: MemberSession;
  /**
   * Gives the member back to the pool; later calls do nothing. With
   * `discard`, the connection may still run a statement the driver gave up
   * on: the member serves no other operation and retires once none uses it.
   */
  release(discard?: boolean): void;
}

const LEASE: unique symbol = Symbol('putnami.database.lease');
const LEASE_NOW: unique symbol = Symbol('putnami.database.leaseNow');
const SHARE_NOW: unique symbol = Symbol('putnami.database.shareNow');

/**
 * A member shared at once by one operation, with no lease object: the
 * operation gives it back through its {@link MemberSharer}, exactly once.
 */
export interface SharedMember {
  readonly sql: SQL;
  readonly session: MemberSession;
}

/**
 * What {@link memberSharerNow} answers: `share` hands a member whose session
 * holds `searchPath`, shared, where {@link leaseMemberNow} would grant one
 * shared; `undefined` where it would wait, or grant one alone (a member
 * whose session holds another path, which it then gives back as that lease's
 * release would). `release` gives a shared member back, once per `share`.
 */
export interface MemberSharer {
  share(searchPath: string): SharedMember | undefined;
  /** Gives a shared member back; `discard` retires it, as {@link LeasedMember.release} does. */
  release(member: SharedMember, discard?: boolean): void;
}

/**
 * leaseMember leases a member of `pool` for one operation, or returns
 * undefined when `pool` is not a pool {@link createDriverPool} built. With the
 * `searchPath` the operation needs, a member whose session holds it may be
 * shared with other operations; without it, the member is leased alone.
 */
export function leaseMember(pool: SQL, searchPath?: string): LeasedMember | Promise<LeasedMember> | undefined {
  const lease = (pool as unknown as { [LEASE]?: (searchPath?: string) => LeasedMember | Promise<LeasedMember> })[LEASE];
  return lease?.(searchPath);
}

/**
 * leaseMemberNow leases a member of `pool` as {@link leaseMember} does when it
 * grants one at once; where `leaseMember` would wait, or `pool` is closed or
 * not a pool {@link createDriverPool} built, it returns undefined and nothing
 * waits.
 */
export function leaseMemberNow(pool: SQL, searchPath?: string): LeasedMember | undefined {
  return (pool as unknown as { [LEASE_NOW]?: (searchPath?: string) => LeasedMember | undefined })[LEASE_NOW]?.(
    searchPath,
  );
}

/**
 * memberSharerNow returns the {@link MemberSharer} of `pool`, read once;
 * undefined when `pool` is not a pool {@link createDriverPool} built. An
 * operation that only ever shares its member leases it with no lease object.
 */
export function memberSharerNow(pool: SQL): MemberSharer | undefined {
  return (pool as unknown as { [SHARE_NOW]?: MemberSharer })[SHARE_NOW];
}

/** The lower bound of the lifetime a member draws when the configuration sets none, in seconds. */
export const DEFAULT_LIFETIME_MIN_SECONDS = 45 * 60;
/** The upper bound of that lifetime, in seconds. */
export const DEFAULT_LIFETIME_MAX_SECONDS = 90 * 60;

/**
 * memberLifetime returns the configured lifetime, draws one between 45 and 90
 * minutes when none is set (0), or returns Infinity when it is off (negative).
 */
export function memberLifetime(configured: number | undefined, random: () => number = Math.random): number {
  if (configured !== undefined && configured > 0) {
    return configured;
  }
  if (configured !== undefined && configured < 0) {
    return Number.POSITIVE_INFINITY;
  }
  return Math.round(
    DEFAULT_LIFETIME_MIN_SECONDS + random() * (DEFAULT_LIFETIME_MAX_SECONDS - DEFAULT_LIFETIME_MIN_SECONDS),
  );
}

interface Member {
  readonly sql: SQL;
  readonly session: MemberSession;
  /** When the member retires, in the pool clock's milliseconds: the pool owns the lifetime, not `Bun.SQL`. */
  readonly retiresAt: number;
  /** Operations running on the member under a shared lease. */
  shared: number;
  /** Whether one caller holds the member alone (a set, a reservation, a transaction, a template call). */
  exclusive: boolean;
  /** When a shared operation last joined an unused member or finished, in the pool clock's milliseconds. */
  progressAt: number;
  /**
   * Whether its connection may still run a statement the driver gave up on:
   * no operation joins it, and it retires once none uses it.
   */
  discarded: boolean;
  /** Cancels of its statements in progress: no operation joins it while one runs. */
  cancelling: number;
  /** The backend of its connection, read once per connection; undefined before the first read. */
  backend: Promise<BackendId | undefined> | undefined;
  /** The close count of its session when {@link backend} was read: a new connection reads it again. */
  backendCloses: number;
}

interface Waiter {
  /** The path a shared operation needs; undefined for an exclusive lease. */
  readonly searchPath: string | undefined;
  resolve(lease: Grant): void;
  reject(reason: unknown): void;
}

/**
 * A member handed to one operation, and whether that operation shares it: the
 * lease the operation holds, released once. One object per lease: no closure.
 */
class Grant implements LeasedMember {
  readonly sql: SQL;
  readonly session: MemberSession;
  private released = false;

  constructor(
    private readonly set: MemberSet,
    readonly member: Member,
    readonly shared: boolean,
  ) {
    this.sql = member.sql;
    this.session = member.session;
  }

  release(discard = false): void {
    if (!this.released) {
      this.released = true;
      this.set.release(this, discard);
    }
  }
}

/**
 * How long a shared member may go without a statement finishing before new
 * operations stop joining it, in milliseconds: a statement waiting on a lock
 * then holds back only the statements that joined it already.
 */
export const SHARED_STALL_MS = 100;

/** The pool's clock, in milliseconds; a test seam. */
export type PoolClock = () => number;

function poolClosedError(): Error {
  return Object.assign(new Error('database: the connection pool is closed'), {
    code: 'ERR_POSTGRES_CONNECTION_CLOSED',
  });
}

function isTemplateStringsArray(value: unknown): value is TemplateStringsArray {
  return Array.isArray(value) && Array.isArray((value as { raw?: unknown }).raw);
}

/**
 * The members of one pool and who uses them: the lease state machine that
 * lets datasource operations share a connection.
 */
class MemberSet {
  readonly members: Member[] = [];
  /**
   * Released members, the most recently released last: reused first, so the
   * members at the bottom go idle and their connection times out.
   */
  private readonly free: Member[] = [];
  private readonly waiters: Waiter[] = [];
  /** Whether members retire: false when the lifetime is off, so no clock is read for it. */
  private readonly retires: boolean;

  constructor(
    private readonly max: number,
    private readonly maxLifetime: number | undefined,
    private readonly open: (session: MemberSession) => SQL,
    private readonly now: PoolClock,
    private readonly backends?: BackendCancel,
    private readonly cancelOn?: (backend: BackendId) => Promise<boolean>,
  ) {
    this.retires = !(maxLifetime !== undefined && maxLifetime < 0);
  }

  private create(): Member {
    const gate: CancelGate = {
      hold: () => {
        member.cancelling++;
      },
      release: () => {
        if (member.cancelling > 0) member.cancelling--;
      },
      sole: () => member.exclusive || member.shared <= 1,
    };
    if (this.backends !== undefined) gate.cancelBackend = () => this.cancelBackend(member);
    const session: MemberSession = { searchPath: UNKNOWN_SEARCH_PATH, closes: 0, cancelGate: gate };
    const created = this.now();
    const member: Member = {
      sql: this.open(session),
      session,
      retiresAt: created + memberLifetime(this.maxLifetime) * 1000,
      shared: 0,
      exclusive: false,
      progressAt: created,
      discarded: false,
      cancelling: 0,
      backend: undefined,
      backendCloses: 0,
    };
    this.members.push(member);
    return member;
  }

  /**
   * Cancels, from another connection, what the backend of `member`'s
   * connection runs: see {@link CancelGate.cancelBackend}. Only once no
   * operation uses the member: another operation's statement may follow the
   * given-up one on that backend, and it ends only after it.
   */
  private cancelBackend(member: Member): Promise<boolean> {
    const backend = member.backend;
    const cancelOn = this.cancelOn;
    if (member.shared > 0 || member.exclusive || backend === undefined || cancelOn === undefined) {
      return Promise.resolve(false);
    }
    return backend.then((id) => (id === undefined ? false : cancelOn(id))).catch(() => false);
  }

  /** Reads the backend of `member`'s connection, unless it was read on this connection already. */
  private readBackend(member: Member): void {
    const backends = this.backends;
    if (backends === undefined) return;
    if (member.backend !== undefined && member.backendCloses === member.session.closes) return;
    member.backendCloses = member.session.closes;
    member.backend = backends.read(member.sql);
  }

  /** Closes a member no operation uses and drops it from the pool; a replacement opens on demand. */
  private retire(member: Member): void {
    const at = this.members.indexOf(member);
    if (at >= 0) this.members.splice(at, 1);
    const idle = this.free.indexOf(member);
    if (idle >= 0) this.free.splice(idle, 1);
    try {
      Promise.resolve(member.sql.close()).catch(() => {});
    } catch {
      // A member that cannot close has nothing left to release.
    }
  }

  /**
   * A member no operation uses: an idle one whose session holds `searchPath`
   * (the most recently released first), else the most recently released, else
   * a new one while the pool holds fewer than `max`. An idle member past its
   * lifetime retires instead; `at` is undefined when members never retire.
   */
  private takeIdle(searchPath: string | undefined, at: number | undefined): Member | undefined {
    for (let i = this.free.length - 1; i >= 0; i--) {
      const member = this.free[i] as Member;
      if (at !== undefined && at >= member.retiresAt) {
        this.retire(member);
      } else if (searchPath !== undefined && member.session.searchPath === searchPath) {
        // The most recently released is the last: taken with no array of the removed.
        if (i === this.free.length - 1) this.free.pop();
        else this.free.splice(i, 1);
        return member;
      }
    }
    const member = this.free.pop();
    if (member) return member;
    return this.members.length < this.max ? this.create() : undefined;
  }

  /**
   * The least busy member already shared under `searchPath` that a new
   * operation may join: within its lifetime, and with a statement finished,
   * or sharing begun, less than {@link SHARED_STALL_MS} ago.
   */
  private takeShared(searchPath: string, at: number): Member | undefined {
    let best: Member | undefined;
    for (const member of this.members) {
      if (
        member.exclusive ||
        member.discarded ||
        member.cancelling > 0 ||
        member.shared === 0 ||
        member.session.searchPath !== searchPath
      )
        continue;
      if (at >= member.retiresAt || at - member.progressAt >= SHARED_STALL_MS) continue;
      if (best === undefined || member.shared < best.shared) best = member;
    }
    return best;
  }

  /**
   * Hands `member`, which no operation uses, to one operation: shared when its
   * session holds the path, else alone. `at` is the pool clock read in this
   * turn, or undefined when none was. Sharing begins at `at`, or at a clock
   * read here when none was: the stall guard counts from it. With the
   * lifetime on, every sharing grant comes with a reading; with it off, a
   * release and an idle lease read the clock only here.
   */
  private grant(member: Member, searchPath: string | undefined, at: number | undefined): Member {
    this.readBackend(member);
    if (searchPath !== undefined && member.session.searchPath === searchPath) {
      if (member.shared === 0) member.progressAt = at ?? this.now();
      member.shared++;
      return member;
    }
    member.exclusive = true;
    return member;
  }

  /**
   * Gives back a member no operation uses any more. A member past its lifetime
   * at `at`, or discarded, retires, and the first waiter gets a new member when
   * the pool has room.
   * Otherwise the member goes to the first waiter; when that waiter shares it,
   * the waiters right behind it that need the same path share it too, up to
   * an even share of the waiting operations per member. Without a waiter, it
   * goes back to the idle list. `at` is undefined when members never retire,
   * and when no operation waits: the idle list is checked at the next lease.
   */
  private settle(member: Member, at: number | undefined): void {
    let next = member;
    if (member.discarded || (at !== undefined && at >= member.retiresAt)) {
      this.retire(member);
      if (this.waiters.length === 0 || this.members.length >= this.max) return;
      next = this.create();
    }
    const waiter = this.waiters.length === 0 ? undefined : this.waiters.shift();
    if (!waiter) {
      this.free.push(next);
      return;
    }
    this.grant(next, waiter.searchPath, at);
    waiter.resolve(new Grant(this, next, !next.exclusive));
    if (next.exclusive) return;
    const share = Math.ceil((this.waiters.length + 1) / Math.max(1, this.members.length));
    while (next.shared < share && this.waiters[0]?.searchPath === next.session.searchPath) {
      this.grant(next, next.session.searchPath as string, at);
      (this.waiters.shift() as Waiter).resolve(new Grant(this, next, true));
    }
  }

  private enqueue(searchPath: string | undefined): Promise<Grant> {
    return new Promise<Grant>((resolve, reject) => this.waiters.push({ searchPath, resolve, reject }));
  }

  /**
   * Leases a member, alone without `searchPath`. With it, a member whose
   * session holds it is shared: the statements of several operations then go
   * one after another on its one connection, as `Bun.SQL`'s own pool does. A
   * member whose session holds another path, or none known, is leased alone,
   * so the client sets the path before any statement goes on it. While an
   * operation waits, a new one waits behind it rather than join a shared
   * member: a stream of shared operations never starves a reservation, a
   * transaction or another datasource's set.
   */
  lease(searchPath: string | undefined): Grant | Promise<Grant> {
    return this.leaseNow(searchPath) ?? this.enqueue(searchPath);
  }

  /** What {@link lease} grants at once, or undefined, with nothing queued, where it would wait. */
  leaseNow(searchPath: string | undefined): Grant | undefined {
    const member = this.takeNow(searchPath);
    return member === undefined ? undefined : new Grant(this, member, !member.exclusive);
  }

  /**
   * What {@link leaseNow} grants shared at once under `searchPath`, as the
   * member itself; undefined where it would wait or grant a member alone. A
   * member it would grant alone is given back at once, as releasing that
   * grant would: no operation holds it.
   */
  shareNow(searchPath: string): Member | undefined {
    const member = this.takeNow(searchPath);
    if (member === undefined || !member.exclusive) return member;
    this.releaseMember(member, false);
    return undefined;
  }

  /**
   * The member {@link leaseNow} grants at once, granted: shared, or alone
   * (`exclusive` set), whose lease the caller holds; undefined, with nothing
   * queued, where it would wait.
   */
  private takeNow(searchPath: string | undefined): Member | undefined {
    if (this.waiters.length > 0) return undefined;
    // One clock read per lease, and only when an idle member's lifetime is
    // to be checked or a shared member's progress: a new member needs none,
    // and with the lifetime off an idle member needs one only to be shared.
    const at = this.retires && this.free.length > 0 ? this.now() : undefined;
    const idle = this.takeIdle(searchPath, at);
    if (idle) return this.grant(idle, searchPath, at);
    if (searchPath !== undefined) {
      const busy = this.takeShared(searchPath, at ?? this.now());
      if (busy) {
        busy.shared++;
        return busy;
      }
    }
    return undefined;
  }

  /**
   * Gives back what one operation held. The pool clock is read once while
   * other operations still use the member, for the stall guard, and once when
   * none does and an operation waits, for its lifetime: that reading is the
   * waiter's lease. A member none uses and nothing waits for reads no clock:
   * it goes back to the idle list, where the next lease, which reads the
   * clock, retires it past its lifetime. With the lifetime off, a release
   * reads the clock only for the stall guard.
   */
  release(grant: Grant, discard = false): void {
    this.releaseMember(grant.member, grant.shared, discard);
  }

  /**
   * {@link release} of `member`, held shared or alone, once. With `discard`,
   * its connection may still run a statement: no operation joins it any
   * more, and it retires once none uses it.
   */
  releaseMember(member: Member, shared: boolean, discard = false): void {
    if (discard) member.discarded = true;
    if (shared) {
      // A member no operation shares has nothing to give back: a release
      // past its last share does not hand it out twice. Each share is still
      // the caller's to release once.
      if (member.shared <= 0) return;
      member.shared--;
      if (member.shared > 0 || member.exclusive) {
        member.progressAt = this.now();
        return;
      }
    } else {
      member.exclusive = false;
    }
    this.settle(member, this.retires && this.waiters.length > 0 ? this.now() : undefined);
  }

  /** Rejects every waiting operation. */
  rejectWaiters(reason: Error): void {
    for (const waiter of this.waiters.splice(0)) {
      waiter.reject(reason);
    }
  }
}

/** A driver pool that grows with demand; see the module comment. */
export function createDriverPool(
  options: DriverPoolOptions,
  makeMember: MemberFactory = realMember,
  now: PoolClock = () => performance.now(),
  backends: BackendCancel | undefined = makeMember === realMember ? realBackends : undefined,
): SQL {
  // The pool retires its members itself: `Bun.SQL` would retire a busy
  // connection and run the statements queued on it on a new session, whose
  // search_path is the server default, before `onclose` reports the close.
  const memberOptions: DriverPoolOptions = { ...options, max: 1, maxLifetime: 0 };
  const onclose = (memberOptions as { onclose?: (error: unknown) => void }).onclose;
  const set = new MemberSet(
    Math.max(1, options.max ?? 10),
    options.maxLifetime,
    (session) =>
      makeMember({
        ...memberOptions,
        onclose: (error: unknown) => {
          session.searchPath = UNKNOWN_SEARCH_PATH;
          session.closes++;
          onclose?.(error);
        },
      } as DriverPoolOptions),
    now,
    backends,
    // The cancel goes on a member of the pool: a member that retired frees its place.
    backends && ((backend) => withMember((conn) => backends.cancel(conn, backend)).catch(() => false)),
  );
  let builder: SQL | undefined;
  let listener: SQL | undefined;
  let ending: Promise<void> | undefined;

  /** Leases a member alone; its path is unknown once given back, and `discard` retires it. */
  const leaseAlone = async (): Promise<{ sql: SQL; giveBack: (discard?: boolean) => void }> => {
    if (ending) throw poolClosedError();
    const granted = await set.lease(undefined);
    return {
      sql: granted.member.sql,
      giveBack: (discard = false) => {
        granted.member.session.searchPath = UNKNOWN_SEARCH_PATH;
        set.release(granted, discard);
      },
    };
  };

  const reserve = async (): Promise<Reserved> => {
    const { sql, giveBack } = await leaseAlone();
    let reserved: Reserved;
    try {
      reserved = (await sql.reserve()) as Reserved;
    } catch (error) {
      giveBack();
      throw error;
    }
    let released = false;
    // With `discard`, a statement may still run on the connection: its member retires.
    const release = (discard = false): void => {
      if (!released) {
        released = true;
        reserved.release();
        giveBack(discard);
      }
    };
    return new Proxy(reserved, {
      get(target, property) {
        if (property === 'release') {
          return release;
        }
        const value = Reflect.get(target, property, target);
        return typeof value === 'function' ? value.bind(target) : value;
      },
    });
  };

  const withMember = async <T>(fn: (member: SQL) => Promise<T>): Promise<T> => {
    const { sql, giveBack } = await leaseAlone();
    let discard = false;
    try {
      return await fn(sql);
    } catch (error) {
      // A statement the driver gave up on may still run on the connection.
      discard = isDriverCancel(error);
      throw error;
    } finally {
      giveBack(discard);
    }
  };

  /** A member for one operation: at once when one is free or shareable, else once one is given back. */
  const leaseForOperation = (searchPath?: string): LeasedMember | Promise<LeasedMember> => {
    if (ending) {
      return Promise.reject(poolClosedError());
    }
    return set.lease(searchPath);
  };

  /** A member for one operation when one is free or shareable now; undefined, with nothing queued, otherwise. */
  const leaseNow = (searchPath?: string): LeasedMember | undefined => {
    if (ending) return undefined;
    return set.leaseNow(searchPath);
  };

  /** The shared leases of {@link MemberSharer}: none once the pool ends. */
  const sharer: MemberSharer = {
    share: (searchPath) => (ending ? undefined : set.shareNow(searchPath)),
    release: (member, discard) => set.releaseMember(member as Member, true, discard),
  };

  const helpers = (): SQL => {
    builder ??= makeMember(memberOptions);
    return builder;
  };

  const pool = (first: unknown, ...rest: unknown[]): unknown => {
    if (isTemplateStringsArray(first)) {
      return withMember((member) => Promise.resolve(member(first, ...(rest as never[]))));
    }
    return (helpers() as unknown as (...args: unknown[]) => unknown)(first, ...rest);
  };

  const end = (endOptions?: { timeout?: number }): Promise<void> => {
    if (!ending) {
      set.rejectWaiters(poolClosedError());
      const instances = [...set.members.map((member) => member.sql), builder, listener].filter(
        (instance): instance is SQL => instance !== undefined,
      );
      ending = Promise.all(instances.map((instance) => instance.end(endOptions))).then(() => {});
    }
    return ending;
  };

  return Object.assign(pool, {
    json: (value: unknown) => (helpers() as unknown as { json(value: unknown): unknown }).json(value),
    array: (values: unknown[], type?: unknown) =>
      (helpers() as unknown as { array(values: unknown[], type?: unknown): unknown }).array(values, type),
    reserve,
    begin: (...args: unknown[]) =>
      withMember((member) => (member.begin as unknown as (...a: unknown[]) => Promise<unknown>)(...args)),
    listen: (channel: string, onnotify: (payload: string) => void, onlisten?: () => void) => {
      if (ending) {
        return Promise.reject(poolClosedError());
      }
      // The listener keeps the configured lifetime: it runs no pooled
      // statement, so nothing of it can land on a new session. Off is
      // `Bun.SQL`'s 0.
      listener ??= makeMember({ ...memberOptions, maxLifetime: Math.max(0, options.maxLifetime ?? 0) });
      return listener.listen(channel, onnotify, onlisten);
    },
    end,
    close: end,
    [LEASE]: leaseForOperation,
    [LEASE_NOW]: leaseNow,
    [SHARE_NOW]: sharer,
  }) as unknown as SQL;
}
