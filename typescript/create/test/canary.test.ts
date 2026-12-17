/**
 * The acceptance of bun create against a published channel: from an empty
 * directory with only Bun, create a project, install it from the registry,
 * then `bun dev` answers a page (web) or an API route (server), and
 * `bun test` and `bun run build` pass.
 *
 * It reaches the network, so it runs only when PUTNAMI_CREATE_CANARY names the
 * dist-tag or version of @putnami/create to create from, for example
 * `PUTNAMI_CREATE_CANARY=canary bun test test/canary.test.ts`.
 * PUTNAMI_CREATE_REGISTRY names the registry of the @putnami scope,
 * https://npm.putnami.dev by default; the bunfig.toml of a temporary home maps
 * the scope to it, as the README tells a user to.
 *
 * `bun dev` runs with `PORT=0` and the test reads the port from the
 * `serving on port N` line, so the channel must carry a `putnami-dev` that
 * accepts port 0: an older one exits 2 and the test fails with "named no port".
 */
import { afterAll, beforeAll, describe, expect, test } from 'bun:test';
import { type ChildProcess, spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { scopedBunfig } from '../src/create';

const channel = process.env['PUTNAMI_CREATE_CANARY'] ?? '';
const registry = process.env['PUTNAMI_CREATE_REGISTRY'] ?? 'https://npm.putnami.dev';
const TEST_TIMEOUT_MS = 900_000;
const STEP_TIMEOUT_MS = 300_000;

let scratch = '';
let home = '';

/** The environment of a machine with only Bun: no workspace, no Putnami CLI. */
function bunOnly(extra: Record<string, string> = {}): Record<string, string> {
  return { PATH: process.env['PATH'] ?? '', HOME: home, XDG_CONFIG_HOME: home, ...extra };
}

function step(cwd: string, args: string[]): { code: number | null; output: string } {
  const result = Bun.spawnSync([process.execPath, ...args], {
    cwd,
    env: bunOnly(),
    stdout: 'pipe',
    stderr: 'pipe',
    timeout: STEP_TIMEOUT_MS,
  });
  return { code: result.exitCode, output: `${result.stdout.toString()}${result.stderr.toString()}` };
}

/** Stops `child` and every process it started: it leads its own process group. */
async function stopGroup(child: ChildProcess): Promise<void> {
  if (child.pid === undefined || child.exitCode !== null) {
    return;
  }
  const exited = new Promise((resolve) => child.once('exit', resolve));
  try {
    process.kill(-child.pid, 'SIGTERM');
  } catch {
    return;
  }
  const settled = await Promise.race([exited.then(() => true), Bun.sleep(10_000).then(() => false)]);
  if (!settled) {
    try {
      process.kill(-child.pid, 'SIGKILL');
    } catch {
      // The group already exited.
    }
  }
}

async function answers(url: string, deadline: number): Promise<Response> {
  for (;;) {
    try {
      return await fetch(url);
    } catch (err) {
      if (Date.now() > deadline) {
        throw err;
      }
      await Bun.sleep(500);
    }
  }
}

/**
 * The port putnami-dev names once it serves: its `serving on port N` line on
 * stderr, which is read to its end so the pipe never fills.
 */
async function servingPort(child: ChildProcess, deadline: number): Promise<number> {
  let text = '';
  child.stderr?.setEncoding('utf8');
  child.stderr?.on('data', (chunk: string) => {
    text += chunk;
  });
  for (;;) {
    const named = /putnami-dev: generated in \d+ms, serving on port (\d+)/.exec(text);
    if (named) {
      return Number(named[1]);
    }
    if (child.exitCode !== null || Date.now() > deadline) {
      throw new Error(`bun dev named no port it serves on:\n${text}`);
    }
    await Bun.sleep(100);
  }
}

const CASES = [
  { template: 'web', path: '/', expectBody: 'Welcome to Putnami' },
  { template: 'server', path: '/?name=Putnami', expectBody: 'Hello, Putnami!' },
];

describe.skipIf(channel === '')(`bun create @putnami from ${channel || 'no channel'}`, () => {
  beforeAll(() => {
    scratch = mkdtempSync(join(tmpdir(), 'putnami-create-canary-'));
    home = join(scratch, 'home');
    mkdirSync(home);
    writeFileSync(join(home, '.bunfig.toml'), scopedBunfig(registry));
  });

  afterAll(() => {
    if (scratch !== '') {
      rmSync(scratch, { recursive: true, force: true });
    }
  });

  for (const { template, path, expectBody } of CASES) {
    test(
      `a ${template} project installs, serves, tests and builds with Bun alone`,
      async () => {
        const cwd = join(scratch, template);
        mkdirSync(cwd);
        const created = step(cwd, [
          'x',
          `@putnami/create@${channel}`,
          'app',
          '--template',
          template,
          '--registry',
          registry,
        ]);
        expect(created).toMatchObject({ code: 0 });
        const project = join(cwd, 'app');
        expect(step(project, ['install'])).toMatchObject({ code: 0 });

        // `bun dev` runs putnami-dev: on PORT=0 it serves on a port the
        // system picks, which it names, so no other process can take it first.
        const dev = spawn(process.execPath, ['dev'], {
          cwd: project,
          env: bunOnly({ PORT: '0' }),
          stdio: ['ignore', 'ignore', 'pipe'],
          detached: true,
        });
        try {
          const port = await servingPort(dev, Date.now() + 120_000);
          const res = await answers(`http://127.0.0.1:${port}${path}`, Date.now() + 120_000);
          expect(res.status).toBe(200);
          expect(await res.text()).toContain(expectBody);
        } finally {
          await stopGroup(dev);
        }

        expect(step(project, ['test'])).toMatchObject({ code: 0 });
        expect(step(project, ['run', 'build'])).toMatchObject({ code: 0 });
      },
      TEST_TIMEOUT_MS,
    );
  }
});
