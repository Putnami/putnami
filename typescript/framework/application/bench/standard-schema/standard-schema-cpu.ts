#!/usr/bin/env bun
/**
 * CPU per request of one endpoint validated three ways: the native compiled
 * schemas, a Zod validator and a Valibot validator.
 *
 *   bun typescript/framework/application/bench/standard-schema/standard-schema-cpu.ts [flags]
 *
 * The server runs in its own process with NODE_ENV=production and serves the
 * same operation three times: `POST /<kind>/:id?verbose=yes` with a JSON body
 * of three fields, validated params, query and body, and a small JSON answer.
 * A separate load process drives one route at a time over keep-alive
 * connections, and the server's user plus system CPU time is read from
 * `/proc/<pid>/stat` around each measured window: CPU per request is that time
 * divided by the requests answered 200. Rounds rotate the route order; each
 * route reports the median of its rounds. With two CPUs or more and `taskset`,
 * the server runs on CPU 0 and the load on the others.
 *
 * Timing depends on the machine, so this is not part of the gate: it compares
 * routes, or one route on two commits, measured on one host in one session.
 *
 * Flags:
 *   --routes a,b      routes to drive, among native, zod and valibot (all three)
 *   --rounds N        rounds over the routes (3)
 *   --seconds S       measured seconds per route and round (10)
 *   --warmup S        unmeasured seconds before each window (3)
 *   --connections C   keep-alive connections (64)
 *   --json            print the result as one JSON object
 *   --no-pin          leave the server and the load unpinned
 */

import { type Subprocess, spawn, spawnSync } from 'bun';
import { readFileSync } from 'node:fs';
import { cpus, loadavg } from 'node:os';

const KINDS = ['native', 'zod', 'valibot'] as const;
type Kind = (typeof KINDS)[number];
const CLOCK_TICK_US = 10_000; // USER_HZ = 100 on Linux
const BODY = JSON.stringify({ name: 'Ada Lovelace', email: 'ada@example.com', count: 3 });

// ---------------------------------------------------------------------------
// Server process
// ---------------------------------------------------------------------------

async function serve(port: number, kinds: Kind[]): Promise<void> {
  const { api } = await import('../../src/api/api.plugin');
  const { endpoint } = await import('../../src/api/route/endpoint');
  const { application } = await import('../../src/application');
  const { http } = await import('../../src/http/http.plugin');
  const plugin = api({ autoScan: false });
  const answer = (id: number, verbose: string | undefined, body: { name: string; count: number }) => ({
    id,
    name: body.name,
    count: body.count,
    verbose: verbose === 'yes',
  });
  for (const kind of kinds) {
    if (kind === 'native') {
      const { Email, Int, Optional, OneOf } = await import('@putnami/runtime');
      plugin.register(
        '/native/[id]',
        {
          POST: endpoint()
            .params({ id: Int })
            .query({ verbose: Optional(OneOf('yes', 'no')) })
            .body({ name: String, email: Email, count: Int })
            .handle(async (ctx) => answer(ctx.params.id, ctx.queryParams().verbose, await ctx.body())),
        },
        'POST',
      );
    } else if (kind === 'zod') {
      const { z } = await import('zod');
      plugin.register(
        '/zod/[id]',
        {
          POST: endpoint()
            .params(z.object({ id: z.coerce.number().int() }))
            .query(z.object({ verbose: z.enum(['yes', 'no']).optional() }))
            .body(z.object({ name: z.string(), email: z.email(), count: z.int() }))
            .handle(async (ctx) => answer(ctx.params.id, ctx.queryParams().verbose, await ctx.body())),
        },
        'POST',
      );
    } else {
      const v = await import('valibot');
      plugin.register(
        '/valibot/[id]',
        {
          POST: endpoint()
            .params(v.object({ id: v.pipe(v.string(), v.transform(Number), v.integer()) }))
            .query(v.object({ verbose: v.optional(v.picklist(['yes', 'no'])) }))
            .body(
              v.object({
                name: v.string(),
                email: v.pipe(v.string(), v.email()),
                count: v.pipe(v.number(), v.integer()),
              }),
            )
            .handle(async (ctx) => answer(ctx.params.id, ctx.queryParams().verbose, await ctx.body())),
        },
        'POST',
      );
    }
  }
  const app = application().use(http({ port })).use(plugin);
  await app.start();
  process.stdout.write('ready\n');
}

// ---------------------------------------------------------------------------
// Load process
// ---------------------------------------------------------------------------

async function load(url: string, seconds: number, connections: number): Promise<void> {
  const deadline = performance.now() + seconds * 1000;
  let requests = 0;
  let errors = 0;
  const init = { method: 'POST', headers: { 'content-type': 'application/json' }, body: BODY };
  const worker = async () => {
    while (performance.now() < deadline) {
      try {
        // biome-ignore lint/performance/noAwaitInLoops: each connection sends its requests one after the other
        const response = await fetch(url, init);
        await response.arrayBuffer();
        if (response.status === 200) requests++;
        else errors++;
      } catch {
        errors++;
      }
    }
  };
  await Promise.all(Array.from({ length: connections }, worker));
  process.stdout.write(`${JSON.stringify({ requests, errors })}\n`);
}

// ---------------------------------------------------------------------------
// Driver
// ---------------------------------------------------------------------------

interface Options {
  routes: Kind[];
  rounds: number;
  seconds: number;
  warmup: number;
  connections: number;
  json: boolean;
  pin: boolean;
}

function parseOptions(argv: string[]): Options {
  const options: Options = {
    routes: [...KINDS],
    rounds: 3,
    seconds: 10,
    warmup: 3,
    connections: 64,
    json: false,
    pin: true,
  };
  const positive = (flag: string, raw: string | undefined) => {
    const value = Number(raw);
    if (raw === undefined || !Number.isFinite(value) || value <= 0) throw new Error(`${flag} needs a positive number`);
    return value;
  };
  for (let i = 0; i < argv.length; i++) {
    const flag = argv[i];
    if (flag === '--routes') {
      const routes = (argv[++i] ?? '').split(',').filter(Boolean);
      for (const route of routes) {
        if (!KINDS.includes(route as Kind)) throw new Error(`unknown route ${route}; choose among ${KINDS.join(', ')}`);
      }
      options.routes = routes as Kind[];
    } else if (flag === '--rounds') options.rounds = positive(flag, argv[++i]);
    else if (flag === '--seconds') options.seconds = positive(flag, argv[++i]);
    else if (flag === '--warmup') options.warmup = positive(flag, argv[++i]);
    else if (flag === '--connections') options.connections = positive(flag, argv[++i]);
    else if (flag === '--json') options.json = true;
    else if (flag === '--no-pin') options.pin = false;
    else throw new Error(`unknown flag ${flag}`);
  }
  return options;
}

function cpuUs(pid: number): number {
  const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
  const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
  return (Number(fields[11]) + Number(fields[12])) * CLOCK_TICK_US;
}

function median(values: number[]): number {
  const sorted = values.toSorted((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

async function freePort(): Promise<number> {
  const server = Bun.listen({ hostname: '127.0.0.1', port: 0, socket: { data() {} } });
  const { port } = server;
  server.stop(true);
  return port;
}

async function firstLine(process: Subprocess<'ignore', 'pipe', 'inherit'>): Promise<string> {
  const reader = process.stdout.getReader();
  let text = '';
  while (!text.includes('\n')) {
    // biome-ignore lint/performance/noAwaitInLoops: the line arrives in chunks
    const { done, value } = await reader.read();
    if (done) break;
    text += new TextDecoder().decode(value);
  }
  reader.releaseLock();
  return text.trim();
}

async function drive(options: Options): Promise<void> {
  const pinned = options.pin && cpus().length >= 2 && spawnSync(['sh', '-c', 'command -v taskset']).exitCode === 0;
  const loadCpus = `1-${cpus().length - 1}`;
  const port = await freePort();
  const self = import.meta.path;
  const serverCommand = [process.execPath, self, '--serve', String(port), options.routes.join(',')];
  const server = spawn(pinned ? ['taskset', '-c', '0', ...serverCommand] : serverCommand, {
    env: { ...process.env, NODE_ENV: 'production', LOG_LEVEL: 'error' },
    stdout: 'pipe',
    stderr: 'inherit',
  });
  let highestLoad = loadavg()[0];
  try {
    if ((await firstLine(server)) !== 'ready') throw new Error('the server did not start');
    const runLoad = async (kind: Kind, seconds: number) => {
      const command = [
        process.execPath,
        self,
        '--load',
        `http://127.0.0.1:${port}/${kind}/42?verbose=yes`,
        String(seconds),
        String(options.connections),
      ];
      const loader = spawn(pinned ? ['taskset', '-c', loadCpus, ...command] : command, {
        stdout: 'pipe',
        stderr: 'inherit',
      });
      const result = JSON.parse(await new Response(loader.stdout).text()) as { requests: number; errors: number };
      await loader.exited;
      if (result.errors > 0) throw new Error(`${kind}: ${result.errors} request(s) did not answer 200`);
      return result.requests;
    };
    const rounds: Record<string, number[]> = Object.fromEntries(options.routes.map((kind) => [kind, []]));
    for (let round = 0; round < options.rounds; round++) {
      const shift = round % options.routes.length;
      const order = [...options.routes.slice(shift), ...options.routes.slice(0, shift)];
      for (const kind of order) {
        // biome-ignore lint/performance/noAwaitInLoops: rounds run one after the other, by design
        await runLoad(kind, options.warmup);
        const before = cpuUs(server.pid);
        const requests = await runLoad(kind, options.seconds);
        const spent = cpuUs(server.pid) - before;
        rounds[kind].push(Math.round((spent / requests) * 10) / 10);
        highestLoad = Math.max(highestLoad, loadavg()[0]);
      }
    }
    const cpuUsPerRequest = Object.fromEntries(options.routes.map((kind) => [kind, median(rounds[kind])]));
    const commit = spawnSync(['git', 'rev-parse', '--short=10', 'HEAD']).stdout.toString().trim();
    const host = { cpus: cpus().length, cpuModel: cpus()[0]?.model ?? 'unknown', pinned, load1: highestLoad };
    if (options.json) {
      process.stdout.write(`${JSON.stringify({ commit, bun: Bun.version, host, cpuUsPerRequest, rounds })}\n`);
      return;
    }
    for (const kind of options.routes) {
      const value = cpuUsPerRequest[kind];
      const native = cpuUsPerRequest['native'];
      const versus =
        native && kind !== 'native' ? ` (${(((value - native) / native) * 100).toFixed(1)} % vs native)` : '';
      process.stdout.write(
        `${kind.padEnd(8)} ${value.toFixed(1)} µs/request${versus}  rounds ${rounds[kind].join(', ')}\n`,
      );
    }
    process.stdout.write(
      `commit ${commit}, Bun ${Bun.version}, ${host.cpus} × ${host.cpuModel}, ${pinned ? 'pinned' : 'unpinned'}, highest load1 ${highestLoad.toFixed(2)}\n`,
    );
  } finally {
    server.kill();
    await server.exited;
  }
}

const [mode, ...rest] = process.argv.slice(2);
if (mode === '--serve') {
  await serve(Number(rest[0]), (rest[1] ?? '').split(',') as Kind[]);
} else if (mode === '--load') {
  await load(rest[0], Number(rest[1]), Number(rest[2]));
} else {
  await drive(parseOptions(process.argv.slice(2)));
}
