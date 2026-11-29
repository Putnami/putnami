import { randomUUID } from 'node:crypto';
import { mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { hostname } from 'node:os';
import { dirname } from 'node:path';
import { robustRenameSync } from '@putnami/runtime/robustio';

/** Who holds a lock directory: written in it before it takes the lock's name. */
export interface LockOwner {
  pid: number;
  host: string;
  token: string;
  acquiredAt: number;
}

export interface LockOptions {
  /** How long to wait for a live holder before failing. */
  waitMs: number;
  /** How long a holder may keep the lock before a waiter treats it as abandoned. */
  staleMs?: number;
  /** Interval between two attempts. */
  pollMs?: number;
  /** Called once when a live holder has kept the lock for `noticeMs`. */
  onWait?: (holder: LockOwner | undefined) => void;
  /** How long to wait before calling `onWait`. Default: 2 seconds. */
  noticeMs?: number;
}

const OWNER_FILE = 'owner.json';
const DEFAULT_STALE_MS = 10 * 60_000;
const DEFAULT_POLL_MS = 100;
const DEFAULT_NOTICE_MS = 2000;

/**
 * Take the lock directory `lockDir` for this process, and return its release.
 *
 * The lock is a directory holding `owner.json` (pid, host, token). It is built
 * under a private name and renamed into place, so a waiter never sees a lock
 * without its owner. A lock whose holder is a dead process on this host, or
 * that is older than `staleMs`, is taken over at once: renamed aside first, so
 * two waiters cannot both take it. A live holder is waited for at most
 * `waitMs`; then the call fails with an error that names the lock and its
 * holder. The release removes the lock only while this process owns it.
 */
export async function acquireLock(lockDir: string, options: LockOptions): Promise<() => void> {
  const staleMs = options.staleMs ?? DEFAULT_STALE_MS;
  const pollMs = options.pollMs ?? DEFAULT_POLL_MS;
  const started = Date.now();
  const deadline = started + options.waitMs;
  let noticed = false;
  const owner: LockOwner = { pid: process.pid, host: hostname(), token: randomUUID(), acquiredAt: Date.now() };
  mkdirSync(dirname(lockDir), { recursive: true });
  for (;;) {
    if (tryCreate(lockDir, owner)) {
      return () => release(lockDir, owner.token);
    }
    const holder = readOwner(lockDir);
    if (holder === undefined) {
      // Released, or taken aside, between the two calls: try again at once.
      if (!exists(lockDir)) continue;
    } else if (isAbandoned(holder, staleMs)) {
      takeAside(lockDir, holder, owner.token);
      continue;
    }
    if (!noticed && Date.now() - started >= (options.noticeMs ?? DEFAULT_NOTICE_MS)) {
      noticed = true;
      options.onWait?.(holder);
    }
    if (Date.now() >= deadline) {
      const by = holder ? `process ${holder.pid} on ${holder.host}` : 'an unknown process';
      throw new Error(
        `the lock ${lockDir} is held by ${by}: waited ${Math.round(options.waitMs / 1000)}s. Remove that directory if no generate step is running.`,
      );
    }
    await Bun.sleep(pollMs);
  }
}

/** Read the owner of a lock, or undefined when there is none or it cannot be read. */
export function readOwner(lockDir: string): LockOwner | undefined {
  try {
    const owner = JSON.parse(readFileSync(`${lockDir}/${OWNER_FILE}`, 'utf8')) as Partial<LockOwner>;
    if (typeof owner.pid === 'number' && typeof owner.host === 'string' && typeof owner.token === 'string') {
      return { pid: owner.pid, host: owner.host, token: owner.token, acquiredAt: Number(owner.acquiredAt) || 0 };
    }
  } catch {
    // Missing or unreadable: no owner.
  }
  return undefined;
}

/** Whether a process with this pid runs on this host. */
export function isAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    // EPERM: it runs, under another user.
    return (error as NodeJS.ErrnoException).code === 'EPERM';
  }
}

function isAbandoned(holder: LockOwner, staleMs: number): boolean {
  if (holder.host === hostname() && !isAlive(holder.pid)) return true;
  return Date.now() - holder.acquiredAt > staleMs;
}

function tryCreate(lockDir: string, owner: LockOwner): boolean {
  const staging = `${lockDir}.${owner.token}.new`;
  mkdirSync(staging, { recursive: true });
  writeFileSync(`${staging}/${OWNER_FILE}`, JSON.stringify(owner));
  try {
    robustRenameSync(staging, lockDir);
    return true;
  } catch (error) {
    rmSync(staging, { recursive: true, force: true });
    const code = (error as NodeJS.ErrnoException).code;
    if (code === 'EEXIST' || code === 'ENOTEMPTY' || code === 'EPERM' || code === 'EACCES') return false;
    throw error;
  }
}

/**
 * Move an abandoned lock aside, then drop it. When another waiter took the
 * abandoned lock first and a live one now holds the name, the moved lock is
 * not the abandoned one: put it back.
 */
function takeAside(lockDir: string, abandoned: LockOwner, token: string): void {
  const aside = `${lockDir}.${token}.abandoned`;
  try {
    robustRenameSync(lockDir, aside);
  } catch {
    return;
  }
  if (readOwner(aside)?.token === abandoned.token) {
    rmSync(aside, { recursive: true, force: true });
    return;
  }
  try {
    robustRenameSync(aside, lockDir);
  } catch {
    // Another process holds the name now: leave the moved lock where it is,
    // since its holder may still be running.
  }
}

/**
 * Release the lock this process owns. It is first renamed to a private name,
 * then removed: removing it under its own name would leave an empty directory
 * that a waiter's rename can take while the removal still runs.
 */
function release(lockDir: string, token: string): void {
  const released = `${lockDir}.${token}.released`;
  try {
    robustRenameSync(lockDir, released);
  } catch {
    return;
  }
  if (readOwner(released)?.token === token) {
    rmSync(released, { recursive: true, force: true });
    return;
  }
  // Not this process's lock any more: put it back.
  try {
    robustRenameSync(released, lockDir);
  } catch {
    // Another process holds the name now: leave the moved lock where it is.
  }
}

function exists(path: string): boolean {
  try {
    statSync(path);
    return true;
  } catch {
    return false;
  }
}
