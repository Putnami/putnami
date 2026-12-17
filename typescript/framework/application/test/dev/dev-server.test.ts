/**
 * The dev server: a project served in development with Bun alone.
 *
 * The fixture is a project outside any workspace whose node_modules link the
 * workspace's @putnami/application and @putnami/runtime, so the real generate
 * hook runs and the real application serves. The server's child is a real
 * Bun process that binds port 0, and claims the port it bound: a test reads it
 * from `DevServer.port`, at each request, as a Bun watch reload binds another.
 */
import { afterAll, afterEach, beforeEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  type DevCycle,
  DevServer,
  isScratchFile,
  readyClaim,
  reloadsItself,
  resolveServeEntry,
  takenPort,
  unsupportedBun,
} from '../../src/dev/dev-server';

// Each test spawns Bun processes and runs the generate hook: size the timeout
// for a loaded CI host.
setDefaultTimeout(120_000);

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'dev-command' } as const;
const FRAMEWORK = resolve(import.meta.dir, '../../..');
const COMMAND = resolve(import.meta.dir, '../../bin/putnami-dev.ts');
const WAIT_MS = 60_000;

const roots: string[] = [];
const savedEnv: Record<string, string | undefined> = {};

beforeEach(() => {
  // The project is outside any workspace: nothing the gate's own run set leaks in.
  for (const key of Object.keys(process.env)) {
    if (key.startsWith('PUTNAMI_')) {
      savedEnv[key] = process.env[key];
      delete process.env[key];
    }
  }
});

afterEach(() => {
  for (const [key, value] of Object.entries(savedEnv)) {
    if (value !== undefined) process.env[key] = value;
    delete savedEnv[key];
  }
});

afterAll(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

function tempDir(prefix: string): string {
  const dir = realpathSync(mkdtempSync(join(tmpdir(), prefix)));
  roots.push(dir);
  return dir;
}

function routeModule(body: string): string {
  return `import { endpoint } from '@putnami/application';\nexport default endpoint(() => (${body}));\n`;
}

function makeProject(): string {
  const project = tempDir('putnami-dev-');
  mkdirSync(join(project, 'src', 'api', 'hello'), { recursive: true });
  mkdirSync(join(project, 'node_modules', '@putnami'), { recursive: true });
  symlinkSync(join(FRAMEWORK, 'application'), join(project, 'node_modules', '@putnami', 'application'));
  symlinkSync(join(FRAMEWORK, 'runtime'), join(project, 'node_modules', '@putnami', 'runtime'));
  writeFileSync(
    join(project, 'package.json'),
    JSON.stringify({
      name: 'dev-fixture',
      private: true,
      exports: { './serve': './src/serve.ts' },
      dependencies: { '@putnami/application': '*', '@putnami/runtime': '*' },
    }),
  );
  writeFileSync(
    join(project, 'src', 'main.ts'),
    "import { api, application, http } from '@putnami/application';\nexport const app = () => application().use(http()).use(api());\n",
  );
  writeFileSync(
    join(project, 'src', 'serve.ts'),
    "import { bootstrapServe } from '@putnami/application';\nimport { app } from './main';\nawait bootstrapServe(app);\n",
  );
  writeFileSync(join(project, 'src', 'api', 'hello', 'get.ts'), routeModule("{ hello: 'dev' }"));
  return project;
}

/**
 * Adds src/api/<name>/get.ts in one filesystem event: the folder is written
 * outside the project and moved in whole, so a loaded host never sees the
 * folder and its file as two changes in two settle windows.
 */
function addRouteFolder(project: string, name: string, source: string): void {
  const staged = join(tempDir('putnami-dev-staged-'), name);
  mkdirSync(staged);
  writeFileSync(join(staged, 'get.ts'), source);
  renameSync(staged, join(project, 'src', 'api', name));
}

async function answer(url: string): Promise<{ status: number; text: string } | undefined> {
  try {
    const res = await fetch(url, { signal: AbortSignal.timeout(2000) });
    return { status: res.status, text: await res.text() };
  } catch {
    return undefined;
  }
}

async function waitFor<T>(probe: () => Promise<T | undefined>, what: string): Promise<T> {
  const deadline = Date.now() + WAIT_MS;
  while (Date.now() < deadline) {
    const value = await probe();
    if (value !== undefined) return value;
    await Bun.sleep(50);
  }
  throw new Error(`timed out waiting for ${what}`);
}

/** Resolves with the next cycle the server reports. */
function nextCycle(server: DevServer): Promise<DevCycle> {
  return new Promise((done) => {
    let settled = false;
    server.onCycle((cycle) => {
      if (!settled) {
        settled = true;
        done(cycle);
      }
    });
  });
}

describe('DevServer', () => {
  let server: DevServer | undefined;

  afterEach(async () => {
    await server?.stop();
    server = undefined;
  });

  /** The URL of `path` on the port the child claims now: a Bun watch reload binds another. */
  function at(path: string): string {
    return `http://127.0.0.1:${(server as DevServer).port}${path}`;
  }

  /** Resolves once `path` answers 200, on the port the child claims at each try. */
  function answers(path: string): Promise<{ status: number; text: string }> {
    return waitFor(async () => {
      const got = await answer(at(path));
      return got?.status === 200 ? got : undefined;
    }, `an answer on ${path}`);
  }

  specTest(
    'serves the API routes of a project without the CLI',
    { ...SPEC, check: 'a-project-without-the-cli-serves-its-routes' },
    async () => {
      const lines: string[] = [];
      server = new DevServer({ projectRoot: makeProject(), port: 0, log: (line) => lines.push(line) });
      const first = await server.start();
      expect(first.ok).toBe(true);
      // The child bound port 0: the dev server names the port it claimed.
      expect(server.port).toBeGreaterThan(0);
      expect(lines.some((line) => line.includes(`serving on port ${server?.port}`))).toBe(true);
      const res = await answers('/hello');
      expect(JSON.parse(res.text)).toEqual({ hello: 'dev' });
    },
  );

  specTest(
    'a route file added while it serves answers without a restart',
    { ...SPEC, check: 'a-new-route-file-answers-without-a-restart' },
    async () => {
      const project = makeProject();
      server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
      await server.start();
      await answers('/hello');

      addRouteFolder(project, 'added', routeModule("{ added: 'yes' }"));
      const res = await answers('/added');
      expect(JSON.parse(res.text)).toEqual({ added: 'yes' });
    },
  );

  specTest(
    'a failed generation keeps the previous server serving',
    { ...SPEC, check: 'a-failed-generation-keeps-the-previous-server' },
    async () => {
      const project = makeProject();
      const lines: string[] = [];
      server = new DevServer({ projectRoot: project, port: 0, log: (line) => lines.push(line) });
      await server.start();
      await answers('/hello');

      const failed = nextCycle(server);
      addRouteFolder(project, 'broken', 'export default endpoint(\n');
      const cycle = await failed;
      expect(cycle.ok).toBe(false);
      expect(lines.some((line) => line.startsWith('putnami-dev: generate failed:'))).toBe(true);
      expect(cycle).toMatchObject({ ok: false, kind: 'structural', restart: 'none' });
      expect((await answer(at('/hello')))?.status).toBe(200);
    },
  );

  specTest(
    'a content edit is reloaded by Bun, and the dev server does not restart it',
    { ...SPEC, check: 'a-content-edit-restarts-before-generating' },
    async () => {
      const project = makeProject();
      server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
      await server.start();
      await answers('/hello');

      const edited = nextCycle(server);
      writeFileSync(join(project, 'src', 'api', 'hello', 'get.ts'), routeModule("{ hello: 'edited' }"));
      const cycle = await edited;
      expect(cycle).toMatchObject({ ok: true, kind: 'edit', restart: 'none' });
      const res = await waitFor(async () => {
        const got = await answer(at('/hello'));
        return got?.text.includes('edited') ? got : undefined;
      }, 'the edited answer');
      expect(JSON.parse(res.text)).toEqual({ hello: 'edited' });
    },
  );

  it('restarts nothing when generation changes only the route inventory', async () => {
    const project = makeProject();
    // Without generated routes: the route inventory is the only generated file the edit changes.
    writeFileSync(
      join(project, 'src', 'main.ts'),
      "import { api, application, http } from '@putnami/application';\nexport const app = () => application().use(http({ routes: false })).use(api());\n",
    );
    mkdirSync(join(project, 'src', 'api', 'items'));
    const items = join(project, 'src', 'api', 'items', 'route.ts');
    const get = 'export const GET = endpoint(() => ({ items: [] }));\n';
    writeFileSync(items, `import { endpoint } from '@putnami/application';\n${get}`);
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    await server.start();
    await answers('/items');

    // A second method changes the route inventory the generate step writes.
    const edited = nextCycle(server);
    writeFileSync(
      items,
      `import { endpoint } from '@putnami/application';\n${get}export const POST = endpoint(() => ({ created: true }));\n`,
    );
    // Only the route inventory changed, which no running server reads: Bun's
    // reload of route.ts serves the new method and the dev server restarts nothing.
    expect(await edited).toMatchObject({ ok: true, kind: 'edit', restart: 'none' });
    await waitFor(async () => {
      try {
        const res = await fetch(at('/items'), { method: 'POST', signal: AbortSignal.timeout(2000) });
        return res.status === 200 ? true : undefined;
      } catch {
        return undefined;
      }
    }, 'the added method');
  });

  it('lets Bun reload the generated routes module a method added to a route rewrote', async () => {
    const project = makeProject();
    mkdirSync(join(project, 'src', 'api', 'items'));
    const items = join(project, 'src', 'api', 'items', 'route.ts');
    const get = 'export const GET = endpoint(() => ({ items: [] }));\n';
    writeFileSync(items, `import { endpoint } from '@putnami/application';\n${get}`);
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    await server.start();
    await answers('/items');

    // A second method changes the route inventory the generate step writes.
    const edited = nextCycle(server);
    writeFileSync(
      items,
      `import { endpoint } from '@putnami/application';\n${get}export const POST = endpoint(() => ({ created: true }));\n`,
    );
    // The generated routes module changed with the route, and the running server imported it:
    // Bun's watch reloads the server, and the dev server waits for it without restarting it.
    expect(await edited).toMatchObject({ ok: true, kind: 'edit', restart: 'watch' });
    await waitFor(async () => {
      try {
        const res = await fetch(at('/items'), { method: 'POST', signal: AbortSignal.timeout(2000) });
        return res.status === 200 ? true : undefined;
      } catch {
        return undefined;
      }
    }, 'the added method');
  });

  it('restarts the server itself after a content edit whose generation failed', async () => {
    const project = makeProject();
    const lines: string[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: (line) => lines.push(line) });
    await server.start();
    await answers('/hello');

    const hello = join(project, 'src', 'api', 'hello', 'get.ts');
    const broken = nextCycle(server);
    writeFileSync(hello, 'export default endpoint(\n');
    expect(await broken).toMatchObject({ ok: false, kind: 'edit', restart: 'none' });
    expect(lines.some((line) => line.startsWith('putnami-dev: generate failed:'))).toBe(true);

    const fixed = nextCycle(server);
    writeFileSync(hello, routeModule("{ hello: 'fixed' }"));
    expect(await fixed).toMatchObject({ ok: true, kind: 'edit', restart: 'process' });
    await waitFor(async () => {
      const got = await answer(at('/hello'));
      return got?.text.includes('fixed') ? true : undefined;
    }, 'the fixed answer');
  });

  it('reports an entry that fails, and restarts once it is fixed', async () => {
    const project = makeProject();
    const lines: string[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: (line) => lines.push(line) });
    await server.start();
    await answers('/hello');

    // The application now throws when it loads: the generate step, which
    // loads it, fails, and Bun's watch keeps the server waiting for a fix.
    const main = join(project, 'src', 'main.ts');
    const broken = nextCycle(server);
    writeFileSync(main, "throw new Error('broken main');\n");
    expect(await broken).toMatchObject({ ok: false, kind: 'edit' });
    expect(lines.some((line) => line.startsWith('putnami-dev: generate failed:'))).toBe(true);

    const fixed = nextCycle(server);
    writeFileSync(
      main,
      "import { api, application, http } from '@putnami/application';\nexport const app = () => application().use(http()).use(api());\n",
    );
    expect(await fixed).toMatchObject({ ok: true, restart: 'process' });
    expect((await answer(at('/hello')))?.status).toBe(200);
  });

  it('reports a server that exits before it listens', async () => {
    const project = makeProject();
    writeFileSync(join(project, 'src', 'serve.ts'), 'process.exit(3);\n');
    const lines: string[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: (line) => lines.push(line) });
    const first = await server.start();
    expect(first).toMatchObject({ ok: false, kind: 'structural', restart: 'process' });
    expect(lines).toContain('putnami-dev: the server exited (3); it starts again after the next change');
    expect(lines.some((line) => line.includes('serving on port'))).toBe(false);
  });

  specTest(
    'says another process holds the port the person chose, and never that it serves',
    { ...SPEC, check: 'a-port-another-process-takes-first-is-reported-in-use' },
    async () => {
      // The other process holds the port from before the child binds it to
      // the end, and answers what no fixture does: nothing can take the port
      // from it in between.
      let reached = 0;
      const holder = Bun.serve({
        port: 0,
        hostname: '0.0.0.0',
        fetch: () => {
          reached += 1;
          return Response.json({ hello: 'FOREIGN' });
        },
      });
      try {
        const port = holder.port as number;
        const lines: string[] = [];
        server = new DevServer({ projectRoot: makeProject(), port, log: (line) => lines.push(line) });
        const first = await server.start();
        // The child said so: the dev server tells the person, and serves nothing.
        expect(first).toMatchObject({ ok: false, kind: 'structural', restart: 'process' });
        expect(lines).toContain(`putnami-dev: port ${port} is in use by another process; pass --port or free it`);
        expect(lines.some((line) => line.includes('serving on port') || line.includes('restarted on port'))).toBe(
          false,
        );
        // Nothing the dev server did reached the other process.
        expect(reached).toBe(0);
      } finally {
        await holder.stop(true);
      }
    },
  );

  specTest(
    'fails a start whose port answers on the loopback only, before it spawns a server',
    { ...SPEC, check: 'a-port-another-process-takes-first-is-reported-in-use' },
    async () => {
      // Where sockets may share a port (BSD), a child binding the wildcard
      // beside this listener would claim the port while localhost answers from
      // the other process: the dev server refuses before the child runs.
      let reached = 0;
      const holder = Bun.serve({
        port: 0,
        hostname: '127.0.0.1',
        fetch: () => {
          reached += 1;
          return Response.json({ hello: 'FOREIGN' });
        },
      });
      try {
        const port = holder.port as number;
        const dir = tempDir('putnami-dev-fakebun-');
        const spawned = join(dir, 'spawned');
        const bun = join(dir, 'bun');
        writeFileSync(bun, `#!/bin/sh\necho spawned > '${spawned}'\nexec sleep 30\n`, { mode: 0o755 });
        const lines: string[] = [];
        server = new DevServer({ projectRoot: makeProject(), port, bun, log: (line) => lines.push(line) });
        const first = await server.start();
        expect(first).toMatchObject({ ok: false, kind: 'structural', restart: 'process' });
        expect(lines).toContain(`putnami-dev: port ${port} is in use by another process; pass --port or free it`);
        expect(lines.some((line) => line.includes('serving on port'))).toBe(false);
        expect(existsSync(spawned)).toBe(false);
        expect(reached).toBe(0);
      } finally {
        await holder.stop(true);
      }
    },
  );

  it('waits for the claim of an expected reload rather than forward to the port it freed', async () => {
    server = new DevServer({ projectRoot: makeProject(), port: 0, log: () => undefined });
    await server.start();
    // The private state a reload leaves: the claimed port is freed, no new claim yet.
    const internals = server as unknown as {
      announced: { child: unknown; port: number; seq: number };
      child: unknown;
      reloading?: { child: unknown; since: number };
      target(): Promise<number | undefined>;
    };
    const claimed = internals.announced;
    internals.reloading = { child: internals.child, since: claimed.seq };
    let settled = false;
    const target = internals.target().then((port) => {
      settled = true;
      return port;
    });
    await Bun.sleep(100);
    expect(settled).toBe(false);
    internals.announced = { ...claimed, seq: claimed.seq + 1 };
    expect(await target).toBe(claimed.port);
  });

  it('holds requests for the reload a cycle expects, and no longer once its wait ends', async () => {
    const project = makeProject();
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    await server.start();
    const internals = server as unknown as {
      child: unknown;
      reloading?: { child: unknown; since: number };
      awaitReload(since: number): Promise<string>;
    };
    const awaitReload = internals.awaitReload.bind(server);
    const armed: Array<{ child: unknown; since: number } | undefined> = [];
    internals.awaitReload = (since: number) => {
      armed.push(internals.reloading);
      return awaitReload(since);
    };
    const reloaded = nextCycle(server);
    // A new route rewrites the route loader the running server imports: Bun's watch reloads it.
    addRouteFolder(project, 'added', routeModule("{ added: 'yes' }"));
    expect(await reloaded).toMatchObject({ ok: true, restart: 'watch' });
    expect(armed).toHaveLength(1);
    expect(armed[0]?.child).toBe(internals.child);
    expect(internals.reloading).toBeUndefined();
  });

  it('reports a cycle that throws and keeps watching', async () => {
    const lines: string[] = [];
    server = new DevServer({
      projectRoot: makeProject(),
      port: 0,
      bun: join(tempDir('putnami-dev-nobun-'), 'missing-bun'),
      log: (line) => lines.push(line),
    });
    const first = await server.start();
    expect(first.ok).toBe(false);
    expect(lines.some((line) => line.startsWith('putnami-dev: the cycle failed:'))).toBe(true);
  });

  it('runs one more cycle for changes saved while a cycle runs, and ignores scratch files', async () => {
    const project = makeProject();
    const cycles: DevCycle[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    server.onCycle((cycle) => cycles.push(cycle));
    await server.start();
    await answers('/hello');
    expect(cycles).toHaveLength(1);

    // A scratch file alone runs no cycle.
    writeFileSync(join(project, 'src', 'api', 'hello', '.get.ts.swp'), 'scratch');
    await Bun.sleep(300);
    expect(cycles).toHaveLength(1);

    // Two routes saved apart, each in one event (a folder moved in whole, so
    // a loaded host cannot split it into two settle windows): the second
    // lands while the first cycle runs, or right after it.
    addRouteFolder(project, 'first', routeModule("{ route: 'first' }"));
    await Bun.sleep(40);
    addRouteFolder(project, 'second', routeModule("{ route: 'second' }"));
    // Wait on events, not delays: both routes answer, and the last cycle
    // reported serving them.
    await waitFor(async () => {
      const first = await answer(at('/first'));
      const second = await answer(at('/second'));
      return first?.status === 200 && second?.status === 200 && cycles.length >= 2 && cycles.at(-1)?.ok
        ? true
        : undefined;
    }, 'both added routes and the cycle that serves them');
    // The first change and the coalesced second one, never one cycle per event.
    expect(cycles.length).toBeLessThanOrEqual(3);
  });

  it('lets Bun reload a route loader it rewrote, without restarting the child', async () => {
    const project = makeProject();
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    await server.start();
    await answers('/hello');
    const routesModule = join(project, '.gen', 'src', 'http', 'routes.gen.ts');
    const routesBefore = readFileSync(routesModule, 'utf8');
    const added = nextCycle(server);
    addRouteFolder(project, 'more', routeModule('{ more: true }'));
    expect(await added).toMatchObject({ ok: true, kind: 'structural', restart: 'watch' });
    // The cycle rewrote the generated routes module too, and the reloaded server serves the new route.
    expect(readFileSync(routesModule, 'utf8')).not.toBe(routesBefore);
    expect((await answer(at('/more')))?.status).toBe(200);
  });

  it('reports a wait that a newer change ends as not ok', async () => {
    const project = makeProject();
    // The server's module throws: under Bun's watch it waits for a change
    // instead of exiting, and never listens.
    writeFileSync(join(project, 'src', 'serve.ts'), "throw new Error('never listens');\n");
    const lines: string[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: (line) => lines.push(line) });
    const first = server.start();
    await Bun.sleep(500);
    writeFileSync(join(project, 'src', 'note.ts'), 'export const note = 1;\n');
    expect(await first).toMatchObject({ ok: false, restart: 'process' });
    expect(lines.some((line) => line.includes('serving on port'))).toBe(false);
  });

  it('runs no cycle for a file that comes and goes before the cycle', async () => {
    const project = makeProject();
    const cycles: DevCycle[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    server.onCycle((cycle) => cycles.push(cycle));
    await server.start();
    const temporary = join(project, 'src', 'api', 'sedXk3Lq9');
    writeFileSync(temporary, 'scratch');
    rmSync(temporary);
    await Bun.sleep(300);
    expect(cycles).toHaveLength(1);
  });

  it('lets no event for a source the running cycle listed as it is supersede that cycle', async () => {
    // A source rewritten with the same bytes while the first cycle runs is
    // named by an event that changes nothing, the shape FSEvents (macOS) can
    // give the writes made shortly before the watch opened.
    const project = makeProject();
    const cycles: DevCycle[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    server.onCycle((cycle) => cycles.push(cycle));
    const sources = ['main.ts', 'serve.ts', join('api', 'hello', 'get.ts')].map((file) => join(project, 'src', file));
    const first = server.start();
    for (const file of sources) writeFileSync(file, readFileSync(file));
    expect(await first).toMatchObject({ ok: true, kind: 'structural', restart: 'process' });
    await Bun.sleep(300);
    expect(cycles).toHaveLength(1);
  });

  it('runs a cycle for a source saved unchanged while no cycle runs', async () => {
    // A save restarts a server that exited, even when it changes no byte.
    const project = makeProject();
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    await server.start();
    const saved = nextCycle(server);
    const main = join(project, 'src', 'main.ts');
    writeFileSync(main, readFileSync(main));
    expect(await saved).toMatchObject({ ok: true, kind: 'edit' });
  });

  it('keeps the other routes up when an imported route file is deleted', async () => {
    const project = makeProject();
    mkdirSync(join(project, 'src', 'api', 'gone'));
    writeFileSync(join(project, 'src', 'api', 'gone', 'get.ts'), routeModule('{ gone: false }'));
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    await server.start();
    await answers('/gone');

    const removed = nextCycle(server);
    // Removed in one event, as a trash or a move does.
    renameSync(join(project, 'src', 'api', 'gone'), join(tempDir('putnami-dev-trash-'), 'gone'));
    // Bun's reload may fail on the stale import and exit: the dev server then
    // starts the process again, so the cycle reports a server that listens.
    expect(await removed).toMatchObject({ ok: true, kind: 'structural' });
    expect((await answer(at('/hello')))?.status).toBe(200);
    expect((await answer(at('/gone')))?.status).toBe(404);
  });

  it('runs a structural cycle for a folder moved out of src/', async () => {
    const project = makeProject();
    mkdirSync(join(project, 'src', 'api', 'moved'));
    writeFileSync(join(project, 'src', 'api', 'moved', 'get.ts'), routeModule('{ moved: false }'));
    server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
    await server.start();
    const moved = nextCycle(server);
    renameSync(join(project, 'src', 'api', 'moved'), join(project, 'moved-out'));
    expect(await moved).toMatchObject({ ok: true, kind: 'structural' });
  });

  it('starts the process again on the next change after a superseded first start', async () => {
    const project = makeProject();
    const serve = join(project, 'src', 'serve.ts');
    const working =
      "import { bootstrapServe } from '@putnami/application';\nimport { app } from './main';\nawait bootstrapServe(app);\n";
    writeFileSync(serve, "throw new Error('not yet');\n");
    const lines: string[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: (line) => lines.push(line) });
    const first = server.start();
    await Bun.sleep(500);
    const next = nextCycle(server);
    writeFileSync(serve, working);
    // The superseded start reports ok:false and the fix runs as its own cycle.
    // On a loaded host the fix can be saved while the first cycle still runs:
    // that cycle then runs once more and reports the fix itself.
    const started = await first;
    const superseded = await next;
    expect(superseded).toMatchObject({ ok: false });
    const fixed = started.ok ? started : await nextCycle(server as DevServer);
    expect(fixed).toMatchObject({ ok: true, restart: 'process' });
    expect(lines.some((line) => line.includes(`serving on port ${server?.port}`))).toBe(true);
    expect((await answer(at('/hello')))?.status).toBe(200);
  });

  it('reports a failed first generation and serves nothing', async () => {
    const project = makeProject();
    writeFileSync(join(project, 'src', 'api', 'hello', 'get.ts'), 'export default endpoint(\n');
    const lines: string[] = [];
    server = new DevServer({ projectRoot: project, port: 0, log: (line) => lines.push(line) });
    const first = await server.start();
    expect(first.ok).toBe(false);
    expect(lines.some((line) => line.startsWith('putnami-dev: generate failed'))).toBe(true);
    expect(lines.some((line) => line.includes('keeps serving'))).toBe(false);
  });
});

describe('readyClaim', () => {
  const claim = { target: 'server', endpoints: [{ scheme: 'http', host: 'localhost', port: 41_234 }], durationMs: 3 };

  it('reads the claim of a JSON record and of a text line that appends it', () => {
    const json = JSON.stringify({
      severity: 'INFO',
      message: '⚡️ listening http://localhost:41234',
      'putnami.ready': claim,
    });
    expect(readyClaim(json)).toEqual(claim);
    const text = `[INFO] [putnami] ⚡️ listening http://localhost:41234 ${JSON.stringify({ durationMs: 3, 'putnami.ready': claim })} {"trace":"}{"}`;
    expect(readyClaim(text)).toEqual(claim);
  });

  it('reads no claim from a line without one, or with an invalid one', () => {
    expect(readyClaim('⚡️ listening http://localhost:41234')).toBeUndefined();
    expect(readyClaim('{"message":"putnami.ready"}')).toBeUndefined();
    expect(readyClaim(JSON.stringify({ 'putnami.ready': { target: 'server', endpoints: [] } }))).toBeUndefined();
    expect(readyClaim(`{"putnami.ready": ${JSON.stringify(claim)}`)).toBeUndefined();
  });
});

describe('takenPort', () => {
  it('reads the port a startup failure says another process holds', () => {
    expect(takenPort('‼️ startup failed: Failed to start server. Is port 3017 in use?')).toBe(3017);
    expect(
      takenPort(
        '{"severity":"ERROR","message":"‼️ startup failed: listen EADDRINUSE: address already in use :::4001","timestamp":"2026-12-16T23:01:04.409Z"}',
      ),
    ).toBe(4001);
  });

  it('reads no port from another line, or from a bind failure that names none', () => {
    expect(takenPort('Failed to start server. Is port 3017 in use?')).toBeUndefined();
    expect(takenPort('‼️ startup failed: EADDRINUSE')).toBeUndefined();
    expect(takenPort('‼️ startup failed: the API routes are not generated')).toBeUndefined();
  });
});

describe('resolveServeEntry', () => {
  function project(pkg: Record<string, unknown> | undefined): string {
    const dir = tempDir('putnami-dev-entry-');
    if (pkg) writeFileSync(join(dir, 'package.json'), JSON.stringify(pkg));
    return dir;
  }

  it('reads a path export', () => {
    const dir = project({ exports: { './serve': './src/entry.ts' } });
    expect(resolveServeEntry(dir)).toBe(join(dir, 'src', 'entry.ts'));
  });

  it('reads a condition map as putnami serve does: default, then bun, then node', () => {
    const dir = project({ exports: { './serve': { bun: 'src/bun.ts', default: 'src/default.ts' } } });
    expect(resolveServeEntry(dir)).toBe(join(dir, 'src', 'default.ts'));
    const bun = project({ exports: { './serve': { node: 'src/node.ts', bun: 'src/bun.ts' } } });
    expect(resolveServeEntry(bun)).toBe(join(bun, 'src', 'bun.ts'));
    const node = project({ exports: { './serve': { node: 'src/node.ts' } } });
    expect(resolveServeEntry(node)).toBe(join(node, 'src', 'node.ts'));
  });

  it('names what to add when there is no serve export', () => {
    expect(() => resolveServeEntry(project({ name: 'x' }))).toThrow(
      'export the serve entry as "./serve", or pass --entry',
    );
    expect(() => resolveServeEntry(project(undefined))).toThrow('no package.json');
  });
});

describe('unsupportedBun', () => {
  it('accepts Bun 1.4 and later and names the version it refuses', () => {
    expect(unsupportedBun('1.4.0')).toBeUndefined();
    expect(unsupportedBun('1.5.2')).toBeUndefined();
    expect(unsupportedBun('1.3.9')).toBe(
      'putnami-dev needs Bun 1.4.0 or later, which serves with --no-orphans; this is Bun 1.3.9',
    );
  });
});

describe('reloadsItself', () => {
  it('is true only for a route loader that existed before the step', () => {
    const loader = '/p/.gen/src/app/.react-application.gen.tsx';
    const api = '/p/.gen/src/api/.api-application.gen.ts';
    const bundle = '/p/.gen/public/react/hydrate.main.x.js.gz';
    const before = new Map([
      [loader, 'a'],
      [bundle, 'b'],
    ]);
    expect(reloadsItself([loader, bundle], before)).toBe(true);
    expect(reloadsItself([bundle], before)).toBe(false);
    expect(reloadsItself([api], before)).toBe(false);
    expect(
      reloadsItself(['/p/.gen/src/static/.static-1.gen.ts'], new Map([['/p/.gen/src/static/.static-1.gen.ts', 'c']])),
    ).toBe(true);
    // The generated routes module a server imports at start: Bun's watch reloads it.
    const routes = '/p/.gen/src/http/routes.gen.ts';
    expect(reloadsItself([routes], new Map([[routes, 'd']]))).toBe(true);
    expect(reloadsItself([routes], before)).toBe(false);
  });
});

describe('isScratchFile', () => {
  it('knows editor scratch files from sources', () => {
    for (const name of [
      '4913',
      'get.ts~',
      '.#get.ts',
      '.get.ts.swp',
      '.get.ts.swx',
      'get.ts.tmp',
      'get.ts___jb_tmp___',
    ]) {
      expect(isScratchFile(`src/api/${name}`)).toBe(true);
    }
    for (const name of ['get.ts', 'page.tsx', 'swap.ts', 'tmp.ts']) {
      expect(isScratchFile(`src/api/${name}`)).toBe(false);
    }
  });
});

describe('putnami-dev', () => {
  function run(args: string[], cwd: string, env: Record<string, string> = {}) {
    const proc = Bun.spawnSync([process.execPath, COMMAND, ...args], {
      cwd,
      env: { ...process.env, ...env } as Record<string, string>,
    });
    return { exitCode: proc.exitCode, stderr: proc.stderr.toString() };
  }

  it('prints its usage', () => {
    const got = run(['--help'], tempDir('putnami-dev-cli-'));
    expect(got.exitCode).toBe(0);
    expect(got.stderr).toContain('putnami-dev - serve a project in development with Bun alone');
  });

  it('refuses an unknown argument and a bad port with exit 2', () => {
    const cwd = tempDir('putnami-dev-cli-');
    expect(run(['--nope'], cwd).exitCode).toBe(2);
    expect(run(['--port', 'x'], cwd).stderr).toContain('--port must be a port number');
    expect(run(['--port', '-1'], cwd).exitCode).toBe(2);
    expect(run([], cwd, { PORT: '70000' }).exitCode).toBe(2);
  });

  it('fails with exit 1 when the project has no serve entry', () => {
    // PORT=0 is a port: the system picks one.
    const got = run([], tempDir('putnami-dev-cli-'), { PORT: '0' });
    expect(got.exitCode).toBe(1);
    expect(got.stderr).toContain('no package.json');
  });

  specTest(
    'serves on the port the system picks with --port 0, names it, and stops on a signal',
    { ...SPEC, check: 'putnami-dev-on-port-0-serves-on-the-port-it-names' },
    async () => {
      const project = makeProject();
      const env: Record<string, string> = {};
      for (const [key, value] of Object.entries(process.env)) if (value !== undefined) env[key] = value;
      const proc = Bun.spawn([process.execPath, COMMAND, '--project', project, '--port', '0'], {
        env,
        stdout: 'ignore',
        stderr: 'pipe',
      });
      // Its own lines reach stderr; read them all, so the pipe never fills.
      let stderr = '';
      const reading = (async () => {
        const decoder = new TextDecoder();
        for await (const chunk of proc.stderr as ReadableStream<Uint8Array>) stderr += decoder.decode(chunk);
      })();
      let port = 0;
      try {
        port = await waitFor(async () => {
          if (proc.exitCode !== null) throw new Error(`putnami-dev exited ${proc.exitCode}:\n${stderr}`);
          const named = /putnami-dev: generated in \d+ms, serving on port (\d+)/.exec(stderr);
          return named ? Number(named[1]) : undefined;
        }, 'the port putnami-dev names');
        expect(port).toBeGreaterThan(0);
        expect(JSON.parse((await answer(`http://127.0.0.1:${port}/hello`))?.text ?? 'null')).toEqual({ hello: 'dev' });
      } finally {
        proc.kill('SIGTERM');
      }
      expect(await proc.exited).toBe(0);
      await reading;
      expect(await answer(`http://127.0.0.1:${port}/hello`)).toBeUndefined();
    },
  );
});
