import { type ChildProcess, spawn } from 'node:child_process';

/** What a child process did, and how long it took. */
export interface RunResult {
  exitCode: number;
  output: string;
  ms: number;
}

export interface RunOptions {
  cwd: string;
  env: Record<string, string>;
  timeoutMs: number;
  /** Text written to the child's stdin; none closes it at once. */
  stdin?: string;
}

/** Runs `cmd` to completion and times it from spawn to exit. */
export async function run(cmd: string[], options: RunOptions): Promise<RunResult> {
  const started = performance.now();
  const proc = Bun.spawn(cmd, {
    cwd: options.cwd,
    env: options.env,
    stdin: options.stdin === undefined ? 'ignore' : new Blob([options.stdin]),
    stdout: 'pipe',
    stderr: 'pipe',
    timeout: options.timeoutMs,
    killSignal: 'SIGKILL',
  });
  const [stdout, stderr, exitCode] = await Promise.all([
    new Response(proc.stdout).text(),
    new Response(proc.stderr).text(),
    proc.exited,
  ]);
  return { exitCode, output: `${stdout}${stderr}`, ms: performance.now() - started };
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
  const [command, ...args] = cmd;
  if (command === undefined) {
    throw new Error('startService needs a command');
  }
  const child: ChildProcess = spawn(command, args, {
    cwd: options.cwd,
    env: options.env,
    stdio: ['ignore', 'pipe', 'pipe'],
    detached: true,
  });
  let text = '';
  let done = false;
  const exit = new Promise<void>((resolve) => {
    child.once('exit', () => {
      done = true;
      resolve();
    });
  });
  child.stdout?.on('data', (chunk: Buffer) => {
    text += chunk.toString();
  });
  child.stderr?.on('data', (chunk: Buffer) => {
    text += chunk.toString();
  });
  const signalGroup = (signal: NodeJS.Signals) => {
    if (child.pid !== undefined) {
      try {
        process.kill(-child.pid, signal);
      } catch {
        // The group is already gone.
      }
    }
  };
  return {
    output: () => text,
    exited: () => done,
    stop: async (graceMs = 5000) => {
      if (done) {
        signalGroup('SIGKILL');
        return;
      }
      signalGroup('SIGTERM');
      const timer = setTimeout(() => signalGroup('SIGKILL'), graceMs);
      await exit;
      clearTimeout(timer);
      // The server may have left children in the group behind the supervisor.
      signalGroup('SIGKILL');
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
 * `PUTNAMI_*` variables that describe this repository's session, with `extra`
 * set over it.
 */
export function stepEnv(
  base: Record<string, string | undefined>,
  extra: Record<string, string>,
): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(base)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) {
      env[key] = value;
    }
  }
  return { ...env, ...extra };
}
