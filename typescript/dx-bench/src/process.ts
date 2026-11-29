/**
 * The child processes of a measurement. Each one starts as the leader of its
 * own process group, so the benchmark ends it with everything it spawned: a
 * timed-out harness, the server an agent left running, the workers of a dev
 * server. Nothing a step starts outlives the step.
 */
import { type ChildProcess, spawn } from 'node:child_process';
import { readdirSync, readFileSync } from 'node:fs';

/** What a child process did, and how long it took. */
export interface RunResult {
  exitCode: number;
  stdout: string;
  stderr: string;
  /** Standard output, then standard error. */
  output: string;
  ms: number;
  /** Whether the step reached its time limit and was ended. */
  timedOut: boolean;
}

export interface RunOptions {
  cwd: string;
  env: Record<string, string>;
  timeoutMs: number;
  /** Text written to the child's stdin; none closes it at once. */
  stdin?: string;
}

/** How long a process group gets between SIGTERM and SIGKILL. */
const GRACE_MS = 5000;

/** How long the pipes may stay open once the group has been ended. */
const DRAIN_MS = 2000;

/** The process groups alive now, which an interrupted run ends. */
const liveGroups = new Set<number>();

/** Sends `signal` to the process group `pid` leads; a group that is gone is no error. */
export function signalGroup(pid: number, signal: NodeJS.Signals): void {
  try {
    process.kill(-pid, signal);
  } catch {
    // The group is already gone.
  }
}

/**
 * The processes of the session `sid` leads. A step starts as the leader of a
 * new session as well as of a new group, and the CLI starts each job in a
 * process group of its own within that session, so the session is what holds
 * everything a step started. Linux lists sessions in /proc; elsewhere the
 * step's own group is all there is to end.
 */
export function sessionMembers(sid: number): number[] {
  let entries: string[];
  try {
    entries = readdirSync('/proc');
  } catch {
    return [];
  }
  const members: number[] = [];
  for (const entry of entries) {
    if (!/^\d+$/.test(entry)) {
      continue;
    }
    try {
      const stat = readFileSync(`/proc/${entry}/stat`, 'utf8');
      // pid (comm) state ppid pgrp session ...: comm may hold spaces, so read after its closing parenthesis.
      const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
      if (fields[0] !== 'Z' && Number(fields[3]) === sid && Number(entry) !== process.pid) {
        members.push(Number(entry));
      }
    } catch {
      // The process ended while it was read.
    }
  }
  return members;
}

/**
 * Ends what a step started: SIGTERM to its group and to every process of its
 * session, so a supervisor such as `putnami serve` stops its own job groups,
 * then SIGKILL to whatever is left once `graceMs` has passed.
 */
export async function endStep(pid: number, graceMs = GRACE_MS): Promise<void> {
  signalGroup(pid, 'SIGTERM');
  for (const member of sessionMembers(pid)) {
    signalProcess(member, 'SIGTERM');
  }
  const deadline = performance.now() + graceMs;
  while (sessionMembers(pid).length > 0 && performance.now() < deadline) {
    await Bun.sleep(50);
  }
  signalGroup(pid, 'SIGKILL');
  for (const member of sessionMembers(pid)) {
    signalProcess(member, 'SIGKILL');
  }
  liveGroups.delete(pid);
}

function signalProcess(pid: number, signal: NodeJS.Signals): void {
  try {
    process.kill(pid, signal);
  } catch {
    // The process is already gone.
  }
}

/** Ends every process group a step started and has not ended yet. */
export function killLiveGroups(): void {
  for (const pid of liveGroups) {
    signalGroup(pid, 'SIGKILL');
    for (const member of sessionMembers(pid)) {
      signalProcess(member, 'SIGKILL');
    }
  }
  liveGroups.clear();
}

/**
 * Ends every live process group and runs `cleanup` when the benchmark is
 * interrupted, then exits 130.
 */
export function cleanUpOnInterrupt(cleanup: () => void): void {
  const handler = () => {
    killLiveGroups();
    try {
      cleanup();
    } finally {
      process.exit(130);
    }
  };
  process.once('SIGINT', handler);
  process.once('SIGTERM', handler);
}

interface Started {
  child: ChildProcess;
  pid: number;
  stdout: () => string;
  stderr: () => string;
  exit: Promise<number>;
  closed: Promise<void>;
}

function start(cmd: string[], options: { cwd: string; env: Record<string, string>; stdin?: string }): Started {
  const [command, ...args] = cmd;
  if (command === undefined) {
    throw new Error('a step needs a command');
  }
  const child = spawn(command, args, {
    cwd: options.cwd,
    env: options.env,
    stdio: [options.stdin === undefined ? 'ignore' : 'pipe', 'pipe', 'pipe'],
    detached: true,
  });
  if (child.pid === undefined) {
    throw new Error(`${command} did not start`);
  }
  const pid = child.pid;
  liveGroups.add(pid);
  let out = '';
  let err = '';
  child.stdout?.on('data', (chunk: Buffer) => {
    out += chunk.toString();
  });
  child.stderr?.on('data', (chunk: Buffer) => {
    err += chunk.toString();
  });
  if (options.stdin !== undefined) {
    child.stdin?.on('error', () => {
      // The child closed its stdin before reading it all.
    });
    child.stdin?.end(options.stdin);
  }
  const exit = new Promise<number>((resolve) => {
    child.once('exit', (code, signal) => resolve(code ?? (signal ? 128 : 1)));
    child.once('error', () => resolve(127));
  });
  const closed = new Promise<void>((resolve) => {
    child.once('close', () => resolve());
    child.once('error', () => resolve());
  });
  return { child, pid, stdout: () => out, stderr: () => err, exit, closed };
}

/**
 * Runs `cmd` to completion and times it from spawn to the exit of its leader.
 * At the time limit the whole group gets SIGTERM, then SIGKILL; once the
 * leader exits, whatever it left running in its session is ended (endStep).
 */
export async function run(cmd: string[], options: RunOptions): Promise<RunResult> {
  const started = performance.now();
  const proc = start(cmd, options);
  let timedOut = false;
  let killTimer: ReturnType<typeof setTimeout> | undefined;
  const timer = setTimeout(() => {
    timedOut = true;
    signalGroup(proc.pid, 'SIGTERM');
    killTimer = setTimeout(() => signalGroup(proc.pid, 'SIGKILL'), GRACE_MS);
  }, options.timeoutMs);
  const exitCode = await proc.exit;
  const ms = performance.now() - started;
  clearTimeout(timer);
  if (killTimer) {
    clearTimeout(killTimer);
  }
  await endStep(proc.pid);
  await Promise.race([proc.closed, Bun.sleep(DRAIN_MS)]);
  const stdout = proc.stdout();
  const stderr = proc.stderr();
  return { exitCode, stdout, stderr, output: `${stdout}${stderr}`, ms, timedOut };
}

/** A long-running process, such as a dev server, started in its own process group. */
export interface Service {
  /** Everything the process wrote so far. */
  output(): string;
  /** Whether the process has exited. */
  exited(): boolean;
  /** Ends the process group: SIGTERM, then SIGKILL after `graceMs`. */
  stop(graceMs?: number): Promise<void>;
}

export function startService(cmd: string[], options: Omit<RunOptions, 'timeoutMs' | 'stdin'>): Service {
  const proc = start(cmd, options);
  let done = false;
  void proc.exit.then(() => {
    done = true;
  });
  return {
    output: () => `${proc.stdout()}${proc.stderr()}`,
    exited: () => done,
    stop: async (graceMs = GRACE_MS) => {
      if (!done) {
        signalGroup(proc.pid, 'SIGTERM');
        const timer = setTimeout(() => signalGroup(proc.pid, 'SIGKILL'), graceMs);
        await proc.exit;
        clearTimeout(timer);
      }
      // The server may have left children behind the supervisor.
      await endStep(proc.pid, graceMs);
    },
  };
}

/**
 * Polls `probe` every `intervalMs` until it returns true, and returns the
 * milliseconds since `since`. It throws once `timeoutMs` has passed, or when
 * `abort` reports that waiting longer is pointless.
 */
export async function waitUntil(
  probe: () => Promise<boolean>,
  options: { since: number; timeoutMs: number; intervalMs?: number; abort?: () => string | undefined },
): Promise<number> {
  const interval = options.intervalMs ?? 25;
  for (;;) {
    if (await probe()) {
      return performance.now() - options.since;
    }
    const reason = options.abort?.();
    if (reason !== undefined) {
      throw new Error(reason);
    }
    if (performance.now() - options.since > options.timeoutMs) {
      throw new Error(`timed out after ${options.timeoutMs} ms`);
    }
    await Bun.sleep(interval);
  }
}

/**
 * The environment of a measured step: the benchmark's own, without the
 * `PUTNAMI_*` variables that describe this repository's session (the Putnami
 * home stays: it holds the caches and toolchains every step shares), without
 * the `GIT_*` variables that point at this repository, and with `extra` set
 * over it. Git reads no user or system configuration.
 */
export function stepEnv(
  base: Record<string, string | undefined>,
  extra: Record<string, string>,
): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(base)) {
    if (value === undefined || key.startsWith('GIT_')) {
      continue;
    }
    if (key.startsWith('PUTNAMI_') && key !== 'PUTNAMI_HOME') {
      continue;
    }
    env[key] = value;
  }
  return { ...env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1', ...extra };
}
