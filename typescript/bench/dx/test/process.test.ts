import { describe, expect, it, setDefaultTimeout } from 'bun:test';
import { readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { run, startService } from '../src/process';

// These tests start processes and wait for them to end: give
// them room on a loaded CI host, where a gate runs many projects at once.
setDefaultTimeout(120_000);

const env = { PATH: process.env['PATH'] ?? '/usr/bin:/bin' };
const cwd = tmpdir();

/** Whether `pid` still runs: a killed process the container's init has not reaped yet is a zombie, not alive. */
function alive(pid: number): boolean {
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
    return stat.slice(stat.lastIndexOf(')') + 2, stat.lastIndexOf(')') + 3) !== 'Z';
  } catch {
    return false;
  }
}

describe('run', () => {
  it('reports the exit code and keeps stdout and stderr apart', async () => {
    const result = await run(['sh', '-c', 'echo out; echo err >&2; exit 3'], { cwd, env, timeoutMs: 10_000 });
    expect(result.exitCode).toBe(3);
    expect(result.stdout).toBe('out\n');
    expect(result.stderr).toBe('err\n');
    expect(result.timedOut).toBe(false);
  });

  it('feeds the stdin it is given', async () => {
    const result = await run(['cat'], { cwd, env, timeoutMs: 10_000, stdin: 'the prompt' });
    expect(result.stdout).toBe('the prompt');
  });

  it('ends the whole process group at the time limit', async () => {
    const result = await run(['sh', '-c', 'sleep 30 & echo $!; wait'], { cwd, env, timeoutMs: 300 });
    expect(result.timedOut).toBe(true);
    expect(result.ms).toBeLessThan(5000);
    const child = Number(result.stdout.trim());
    await Bun.sleep(100);
    expect(alive(child)).toBe(false);
  });

  it('ends what the command left running once it exits', async () => {
    const started = performance.now();
    const result = await run(['sh', '-c', 'sleep 30 > /dev/null 2>&1 & echo $!'], { cwd, env, timeoutMs: 10_000 });
    expect(result.exitCode).toBe(0);
    expect(performance.now() - started).toBeLessThan(5000);
    await Bun.sleep(100);
    expect(alive(Number(result.stdout.trim()))).toBe(false);
  });

  it('ends a job the command started in a process group of its own, as the CLI starts its jobs', async () => {
    // `set -m` gives the background job its own process group, inside the step's session.
    const result = await run(['sh', '-c', 'set -m; sleep 30 > /dev/null 2>&1 & echo $!'], {
      cwd,
      env,
      timeoutMs: 10_000,
    });
    const job = Number(result.stdout.trim());
    await Bun.sleep(100);
    expect(alive(job)).toBe(false);
  });
});

describe('startService', () => {
  it('stops the service and every process of its group', async () => {
    const service = startService(['sh', '-c', 'sleep 30 & echo $!; wait'], { cwd, env });
    await Bun.sleep(200);
    const child = Number(service.output().trim());
    expect(service.exited()).toBe(false);
    await service.stop(500);
    await Bun.sleep(100);
    expect(service.exited()).toBe(true);
    expect(alive(child)).toBe(false);
  });
});
