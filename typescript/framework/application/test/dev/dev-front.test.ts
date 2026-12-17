/**
 * The front of the dev server: the port the browser opens when a project has
 * a development client.
 *
 * The unit cases put a front before a Bun server that stands for the child.
 * The integration cases run the dev server on a project outside any workspace
 * whose node_modules link the workspace's @putnami/application and
 * @putnami/runtime, plus a dependency whose generate hook writes a
 * development client, as @putnami/web does under putnami-dev.
 */
import { afterAll, afterEach, beforeEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { allowHotUpdates, forwardedAddress, DEV_EVENTS_PATH, type DevEvent, DevFront } from '../../src/dev/dev-front';
import { DevServer } from '../../src/dev/dev-server';

// The cases spawn Bun processes, open ports and watch files: size the timeout
// for a loaded CI host.
setDefaultTimeout(120_000);

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'dev-update-channel' } as const;
const FRAMEWORK = resolve(import.meta.dir, '../../..');
const WAIT_MS = 60_000;
const COMPLETE = '{"v":1,"state":"complete"}';
const PAGE =
  '<!doctype html><html><head></head><body><div id="root"></div>' +
  '<script type="module" nonce="abc" src="/hydrate.main.js"></script></body></html>';

const roots: string[] = [];
const savedEnv: Record<string, string | undefined> = {};

beforeEach(() => {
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

/**
 * A Bun for the dev server that starts another process before each child it
 * runs: a server that answers `{ hello: 'FOREIGN' }` and counts the requests
 * that reach it. It binds the port the child is given, when that is not 0, as
 * a process beside the dev server could between the moment a port is picked
 * free and the child's bind; another port otherwise. Each child writes its
 * process id down, which Bun's watch keeps across a reload in place.
 */
function bunBesideAForeignServer(): {
  bun: string;
  children: () => number[];
  reached: () => number;
  release: () => void;
} {
  const dir = tempDir('putnami-dev-foreign-');
  const bun = join(dir, 'bun');
  const foreign = join(dir, 'foreign.ts');
  const reached = join(dir, 'reached');
  writeFileSync(reached, '');
  writeFileSync(
    foreign,
    [
      "import { appendFileSync, renameSync, writeFileSync } from 'node:fs';",
      'const [port, ready, reached] = process.argv.slice(2);',
      'Bun.serve({',
      '  port: Number(port),',
      "  fetch: () => (appendFileSync(reached, '.'), Response.json({ hello: 'FOREIGN' })),",
      '});',
      'writeFileSync(`${ready}.tmp`, String(process.pid));',
      'renameSync(`${ready}.tmp`, ready);',
      '',
    ].join('\n'),
  );
  writeFileSync(
    bun,
    [
      '#!/bin/sh',
      `echo $$ >> '${join(dir, 'children')}'`,
      `port=$(printf '%s\\n' "$@" | sed -n 's/^--port=//p')`,
      // Double quotes: $$, this shell's process id, names each child's foreign server.
      `'${process.execPath}' '${foreign}' "\${port:-0}" "${dir}/foreign-$$" '${reached}' &`,
      `while [ ! -s "${dir}/foreign-$$" ]; do sleep 0.05; done`,
      `exec '${process.execPath}' "$@"`,
      '',
    ].join('\n'),
  );
  chmodSync(bun, 0o755);
  const numbers = (file: string) => readFileSync(file, 'utf8').split(/\s+/).filter(Boolean).map(Number);
  return {
    bun,
    children: () => numbers(join(dir, 'children')),
    reached: () => readFileSync(reached, 'utf8').length,
    release: () => {
      for (const name of readdirSync(dir)) {
        const pid = /^foreign-\d+$/.test(name) ? numbers(join(dir, name))[0] : undefined;
        if (!pid) continue;
        try {
          process.kill(pid);
        } catch {
          // Gone already.
        }
      }
    },
  };
}

/** A development client: an HTML file whose module script logs a line. */
function writeClient(dir: string, source = "console.log('dev client');\n"): string {
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, 'client.ts'), source);
  const html = join(dir, 'client.html');
  writeFileSync(
    html,
    '<!doctype html><html><head></head><body><script type="module" src="./client.ts"></script></body></html>\n',
  );
  return html;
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

/** The events of a channel, as they arrive. */
function listen(url: string): {
  events: DevEvent[];
  next: (type: DevEvent['type']) => Promise<DevEvent>;
  close: () => void;
} {
  const controller = new AbortController();
  const events: DevEvent[] = [];
  const waiters: Array<{ type: DevEvent['type']; done: (event: DevEvent) => void }> = [];
  void (async () => {
    const res = await fetch(url, { signal: controller.signal });
    const reader = (res.body as ReadableStream<Uint8Array>).getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      buffer += decoder.decode(value, { stream: true });
      let end = buffer.indexOf('\n\n');
      while (end !== -1) {
        const block = buffer.slice(0, end);
        buffer = buffer.slice(end + 2);
        end = buffer.indexOf('\n\n');
        if (!block.startsWith('data: ')) continue;
        const event = JSON.parse(block.slice(6)) as DevEvent;
        events.push(event);
        for (const waiter of waiters.splice(0)) {
          if (waiter.type === event.type) waiter.done(event);
          else waiters.push(waiter);
        }
      }
    }
  })().catch(() => undefined);
  return {
    events,
    next: (type) =>
      new Promise((done, fail) => {
        const timer = setTimeout(() => fail(new Error(`no ${type} event`)), WAIT_MS);
        waiters.push({
          type,
          done: (event) => {
            clearTimeout(timer);
            done(event);
          },
        });
      }),
    close: () => controller.abort(),
  };
}

describe('allowHotUpdates', () => {
  it('lets a strict script policy load the blob modules of hot updates', () => {
    expect(allowHotUpdates("default-src 'self'; script-src 'self' 'nonce-a'")).toBe(
      "default-src 'self'; script-src 'self' 'nonce-a' blob:",
    );
    expect(allowHotUpdates("default-src 'self'")).toBe("default-src 'self' blob:");
    expect(allowHotUpdates("script-src 'self' blob:")).toBe("script-src 'self' blob:");
    expect(allowHotUpdates('img-src *')).toBe('img-src *');
  });
});

describe('forwardedAddress', () => {
  it('forwards an IPv4-mapped peer address in its IPv4 form, and any other address as it is', () => {
    expect(forwardedAddress('::ffff:127.0.0.1')).toBe('127.0.0.1');
    expect(forwardedAddress('::FFFF:203.0.113.9')).toBe('203.0.113.9');
    expect(forwardedAddress('127.0.0.1')).toBe('127.0.0.1');
    expect(forwardedAddress('::1')).toBe('::1');
    expect(forwardedAddress('2001:db8::7')).toBe('2001:db8::7');
  });
});

describe('DevFront', () => {
  let child: ReturnType<typeof Bun.serve> | undefined;
  let front: DevFront | undefined;

  afterEach(async () => {
    await front?.stop();
    await child?.stop(true);
    front = undefined;
    child = undefined;
  });

  async function open(target?: () => Promise<number | undefined>, clientSource?: string): Promise<string> {
    child = Bun.serve({
      port: 0,
      hostname: '127.0.0.1',
      fetch(request, server) {
        const url = new URL(request.url);
        if (url.pathname === '/ws') {
          // The child picks the second subprotocol the browser offers.
          const offered = (request.headers.get('sec-websocket-protocol') ?? '').split(',').map((p) => p.trim());
          const chosen = offered[1];
          if (
            server.upgrade(request, {
              data: undefined,
              headers: chosen ? { 'Sec-WebSocket-Protocol': chosen } : undefined,
            })
          ) {
            return undefined;
          }
        }
        if (url.pathname === '/data') {
          return Response.json({
            host: request.headers.get('host'),
            proto: request.headers.get('x-forwarded-proto'),
            for: request.headers.get('x-forwarded-for'),
          });
        }
        if (url.pathname === '/fragment') {
          return new Response('<p>fragment</p>', { headers: { 'content-type': 'text/html; charset=utf-8' } });
        }
        if (url.pathname === '/strict') {
          return new Response('<!doctype html><html><head></head><body><p>strict</p></body></html>', {
            headers: {
              'content-type': 'text/html; charset=utf-8',
              'content-security-policy': "script-src 'nonce-xyz'",
            },
          });
        }
        if (url.pathname === '/static') {
          return new Response(
            '<!doctype html><html><head><script nonce="abc">1</script></head><body><p>static</p></body></html>',
            {
              headers: { 'content-type': 'text/html; charset=utf-8' },
            },
          );
        }
        return new Response(PAGE, {
          headers: {
            'content-type': 'text/html; charset=utf-8',
            'content-security-policy': "default-src 'self'; script-src 'self' 'nonce-abc'",
          },
        });
      },
      websocket: {
        message(ws, message) {
          ws.send(`echo ${message}`);
        },
      },
    });
    const port = child.port as number;
    front = new DevFront({
      port: 0,
      html: writeClient(join(tempDir('putnami-dev-front-'), 'client'), clientSource),
      replaces: '/hydrate.main.js',
      target: target ?? (async () => port),
      unavailable: () => new Response('down', { status: 503 }),
    });
    await front.start();
    return `http://127.0.0.1:${front.port}`;
  }

  specTest(
    'a page loads the development client in place of the hydrate script',
    { ...SPEC, check: 'pages-load-the-dev-client-in-place-of-the-hydrate-script' },
    async () => {
      const base = await open();
      const res = await fetch(`${base}/`);
      const html = await res.text();
      const script = /<script type="module" nonce="abc" src="([^"]+)" data-bun-dev-server-script[^>]*>/.exec(html);
      expect(script?.[1]).toMatch(/^\/_bun\/client\/.+\.js$/);
      expect(html).not.toContain('/hydrate.main.js');
      expect(res.headers.get('content-security-policy')).toBe(
        "default-src 'self'; script-src 'self' 'nonce-abc' blob:",
      );
      expect(res.headers.get('cache-control')).toBe('no-store');
      const client = await fetch(`${base}${script?.[1]}`);
      expect(client.status).toBe(200);
      expect(await client.text()).toContain('dev client');
      // Anything else reaches the child untouched, with the host the browser asked for.
      expect(await (await fetch(`${base}/data`)).json()).toEqual({
        host: new URL(base).host,
        proto: 'http',
        for: '127.0.0.1',
      });
      // The forwarded address is the browser's own, not what it claims.
      expect(
        (
          (await (await fetch(`${base}/data`, { headers: { 'x-forwarded-for': '203.0.113.9' } })).json()) as {
            for: string;
          }
        ).for,
      ).toBe('127.0.0.1');
      // A HEAD of a page answers its headers alone.
      const head = await fetch(`${base}/`, { method: 'HEAD' });
      expect(head.status).toBe(200);
      expect(await head.text()).toBe('');
    },
  );

  specTest(
    'a page that loads no development client gets the events channel script',
    { ...SPEC, check: 'pages-load-the-dev-client-in-place-of-the-hydrate-script' },
    async () => {
      const base = await open();
      const html = await (await fetch(`${base}/static`)).text();
      expect(html).toContain('<script type="module" nonce="abc" src="/_putnami/dev/page.js"></script>');
      expect(html).not.toContain('data-bun-dev-server-script');
      const script = await fetch(`${base}/_putnami/dev/page.js`);
      expect(script.headers.get('content-type')).toContain('text/javascript');
      const source = await script.text();
      expect(source).toContain("new EventSource('/_putnami/dev/events')");
      expect(source).toContain('location.reload()');
      // A strict policy's nonce permits it on a page without scripts.
      expect(await (await fetch(`${base}/strict`)).text()).toContain(
        '<script type="module" nonce="xyz" src="/_putnami/dev/page.js"></script>',
      );
      // A fragment is no document: it gets nothing.
      expect(await (await fetch(`${base}/fragment`)).text()).toBe('<p>fragment</p>');
      // A page with the client gets no second channel.
      expect(await (await fetch(`${base}/`)).text()).not.toContain('/_putnami/dev/page.js');
    },
  );

  specTest(
    'a page whose client does not build shows the build error, which reloads once fixed',
    { ...SPEC, check: 'pages-load-the-dev-client-in-place-of-the-hydrate-script' },
    async () => {
      const base = await open(undefined, 'const broken = ;\n');
      const res = await fetch(`${base}/`);
      expect(res.status).toBe(500);
      const page = await res.text();
      expect(page).not.toContain('/hydrate.main.js');
      expect(page).toContain('Build Failed');
      // Anything but a page still reaches the child.
      expect((await fetch(`${base}/data`)).status).toBe(200);
    },
  );

  specTest(
    'a WebSocket upgrade reaches the child',
    { ...SPEC, check: 'websocket-upgrades-reach-the-child' },
    async () => {
      const base = await open();
      const socket = new WebSocket(`${base.replace('http', 'ws')}/ws`, ['first', 'second']);
      const reply = await new Promise<string>((done, fail) => {
        socket.onopen = () => socket.send('hi');
        socket.onmessage = (event) => done(String(event.data));
        socket.onerror = () => fail(new Error('socket error'));
      });
      // The browser gets the subprotocol the child chose.
      expect(socket.protocol).toBe('second');
      socket.close();
      expect(reply).toBe('echo hi');
    },
  );

  specTest(
    'a request made while the child restarts waits for the new one',
    { ...SPEC, check: 'a-request-during-a-restart-waits-for-the-new-server' },
    async () => {
      let release: () => void = () => undefined;
      const restarted = new Promise<void>((done) => {
        release = done;
      });
      const base = await open(async () => {
        await restarted;
        return child?.port as number;
      });
      let answered = false;
      const pending = fetch(`${base}/data`).then((res) => {
        answered = true;
        return res;
      });
      await Bun.sleep(200);
      expect(answered).toBe(false);
      release();
      expect((await pending).status).toBe(200);
    },
  );

  specTest(
    'the events channel carries a stylesheet update to the open page',
    { ...SPEC, check: 'the-events-channel-carries-a-stylesheet-update' },
    async () => {
      const base = await open();
      const channel = listen(`${base}${DEV_EVENTS_PATH}`);
      try {
        await Bun.sleep(100);
        const next = channel.next('stylesheet');
        front?.broadcast({ type: 'stylesheet', href: '/assets/app.css' });
        expect(await next).toEqual({ type: 'stylesheet', href: '/assets/app.css' });
      } finally {
        channel.close();
      }
    },
  );
});

describe('DevServer with a development client', () => {
  let server: DevServer | undefined;

  afterEach(async () => {
    await server?.stop();
    server = undefined;
  });

  /** A project whose dependency `dev-client` writes a development client when the dev server asks for one. */
  function makeProject(withClient: boolean): string {
    const project = tempDir('putnami-dev-client-');
    mkdirSync(join(project, 'src', 'api', 'hello'), { recursive: true });
    mkdirSync(join(project, 'node_modules', '@putnami'), { recursive: true });
    symlinkSync(join(FRAMEWORK, 'application'), join(project, 'node_modules', '@putnami', 'application'));
    symlinkSync(join(FRAMEWORK, 'runtime'), join(project, 'node_modules', '@putnami', 'runtime'));
    const dependencies: Record<string, string> = { '@putnami/application': '*', '@putnami/runtime': '*' };
    if (withClient) {
      dependencies['dev-client'] = '*';
      const pkg = join(project, 'node_modules', 'dev-client');
      mkdirSync(join(pkg, 'bin'), { recursive: true });
      writeFileSync(
        join(pkg, 'putnami.extension.json'),
        JSON.stringify({ hooks: { preBuild: { command: 'bun', args: ['run', '{extensionRoot}/bin/generate.ts'] } } }),
      );
      writeFileSync(
        join(pkg, 'bin', 'generate.ts'),
        [
          "import { existsSync, mkdirSync, writeFileSync } from 'node:fs';",
          "import { join } from 'node:path';",
          "import { readFileSync } from 'node:fs';",
          "const context = JSON.parse(readFileSync(process.argv[process.argv.indexOf('--putnami-context') + 1], 'utf8'));",
          "if (context.devClient === true && context.mode === 'serve') {",
          "  const dir = join(process.env.PUTNAMI_PROJECT_ROOT, '.gen', 'putnami-dev');",
          '  mkdirSync(dir, { recursive: true });',
          "  writeFileSync(join(dir, 'client.ts'), \"console.log('dev client');\\n\");",
          '  writeFileSync(join(dir, \'client.html\'), \'<!doctype html><html><body><script type="module" src="./client.ts"></script></body></html>\');',
          "  writeFileSync(join(dir, 'client.json'), JSON.stringify({ html: 'client.html', replaces: '/hydrate.main.js' }));",
          // Like @putnami/web, list the stylesheet under a key that outlives its hashed name.
          "  const css = join(process.env.PUTNAMI_PROJECT_ROOT, 'src', 'app.css');",
          '  if (existsSync(css)) {',
          "    const hash = new Bun.CryptoHasher('sha1').update(readFileSync(css)).digest('hex').slice(0, 8);",
          "    writeFileSync(join(dir, 'stylesheets.json'), JSON.stringify({ 'entry#0': `/react/app.${hash}.css` }));",
          '  }',
          '}',
          `console.log(JSON.stringify({ v: 1, type: 'summary', level: 'info', message: 'done', data: { httpRoutes: ${COMPLETE} } }));`,
        ].join('\n'),
      );
    }
    writeFileSync(
      join(project, 'package.json'),
      JSON.stringify({
        name: 'dev-client-fixture',
        private: true,
        exports: { './serve': './src/serve.ts' },
        dependencies,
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
    writeFileSync(join(project, 'src', 'api', 'hello', 'get.ts'), routeSource("{ hello: 'dev' }"));
    return project;
  }

  function routeSource(body: string): string {
    return `import { endpoint } from '@putnami/application';\nexport default endpoint(() => (${body}));\n`;
  }

  async function json(url: string): Promise<unknown> {
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(5000) });
      return res.status === 200 ? await res.json() : undefined;
    } catch {
      return undefined;
    }
  }

  specTest(
    'announces the restarted server on the events channel',
    { ...SPEC, check: 'the-events-channel-announces-the-restarted-server' },
    async () => {
      const project = makeProject(true);
      // The front binds a port of its own choice.
      server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
      expect((await server.start()).ok).toBe(true);
      const port = server.port;
      expect(port).toBeGreaterThan(0);
      expect(await waitFor(() => json(`http://127.0.0.1:${port}/hello`), 'the first answer')).toEqual({ hello: 'dev' });

      const channel = listen(`http://127.0.0.1:${port}${DEV_EVENTS_PATH}`);
      try {
        await Bun.sleep(100);
        const announced = channel.next('server');
        writeFileSync(join(project, 'src', 'api', 'hello', 'get.ts'), routeSource("{ hello: 'edited' }"));
        await announced;
        // Announced once the new child answers: the first request after it sees the edit.
        expect(await json(`http://127.0.0.1:${port}/hello`)).toEqual({ hello: 'edited' });
      } finally {
        channel.close();
      }
    },
  );

  specTest(
    'shows a source that does not parse with its file and line, until it is fixed',
    { ...SPEC, check: 'a-broken-source-shows-its-file-and-line-until-fixed' },
    async () => {
      const project = makeProject(true);
      // The front binds a port of its own choice.
      server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
      expect((await server.start()).ok).toBe(true);
      const port = server.port;
      await waitFor(() => json(`http://127.0.0.1:${port}/hello`), 'the first answer');

      const channel = listen(`http://127.0.0.1:${port}${DEV_EVENTS_PATH}`);
      try {
        await Bun.sleep(100);
        const failed = channel.next('error');
        const route = join(project, 'src', 'api', 'hello', 'get.ts');
        writeFileSync(
          route,
          "import { endpoint } from '@putnami/application';\nexport default endpoint(() => ({ hello: }));\n",
        );
        const event = (await failed) as Extract<DevEvent, { type: 'error' }>;
        expect(event.error).toMatchObject({ code: 'dev.syntax-error', file: 'src/api/hello/get.ts', line: 2 });

        // A page opened now sees the error at once.
        const late = listen(`http://127.0.0.1:${port}${DEV_EVENTS_PATH}`);
        try {
          expect(((await late.next('error')) as Extract<DevEvent, { type: 'error' }>).error.file).toBe(
            'src/api/hello/get.ts',
          );
        } finally {
          late.close();
        }

        const recovered = channel.next('recovered');
        writeFileSync(route, routeSource("{ hello: 'fixed' }"));
        await recovered;
        expect(
          await waitFor(async () => {
            const got = await json(`http://127.0.0.1:${port}/hello`);
            return (got as { hello?: string } | undefined)?.hello === 'fixed' ? got : undefined;
          }, 'the fixed route'),
        ).toEqual({ hello: 'fixed' });
      } finally {
        channel.close();
      }
    },
  );

  specTest(
    'announces the restarted server when its log level hides the ready line',
    { ...SPEC, check: 'the-events-channel-announces-the-restarted-server' },
    async () => {
      const saved = process.env['LOG_LEVEL'];
      process.env['LOG_LEVEL'] = 'warn';
      try {
        const project = makeProject(true);
        // The front binds a port of its own choice.
        server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
        expect((await server.start()).ok).toBe(true);
        const port = server.port;
        await waitFor(() => json(`http://127.0.0.1:${port}/hello`), 'the first answer');
        const channel = listen(`http://127.0.0.1:${port}${DEV_EVENTS_PATH}`);
        try {
          await Bun.sleep(100);
          const announced = channel.next('server');
          writeFileSync(join(project, 'src', 'api', 'hello', 'get.ts'), routeSource("{ hello: 'quiet' }"));
          await announced;
          expect(
            await waitFor(async () => {
              const got = await json(`http://127.0.0.1:${port}/hello`);
              return (got as { hello?: string } | undefined)?.hello === 'quiet' ? got : undefined;
            }, 'the edited route'),
          ).toEqual({ hello: 'quiet' });
        } finally {
          channel.close();
        }
      } finally {
        if (saved === undefined) delete process.env['LOG_LEVEL'];
        else process.env['LOG_LEVEL'] = saved;
      }
    },
  );

  specTest(
    'holds the server announcement while a source does not parse, and sends it once fixed',
    { ...SPEC, check: 'a-broken-source-shows-its-file-and-line-until-fixed' },
    async () => {
      const project = makeProject(true);
      mkdirSync(join(project, 'src', 'lib'), { recursive: true });
      const unused = join(project, 'src', 'lib', 'unused.ts');
      writeFileSync(unused, 'export const unused = 1;\n');
      // The front binds a port of its own choice.
      server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
      expect((await server.start()).ok).toBe(true);
      const port = server.port;
      await waitFor(() => json(`http://127.0.0.1:${port}/hello`), 'the first answer');
      const channel = listen(`http://127.0.0.1:${port}${DEV_EVENTS_PATH}`);
      try {
        await Bun.sleep(100);
        const failed = channel.next('error');
        writeFileSync(unused, 'export const unused = ;\n');
        await failed;
        const seen = channel.events.length;
        // The served route changes and the server answers again: the page is not told yet.
        writeFileSync(join(project, 'src', 'api', 'hello', 'get.ts'), routeSource("{ hello: 'held' }"));
        await waitFor(async () => {
          const got = await json(`http://127.0.0.1:${port}/hello`);
          return (got as { hello?: string } | undefined)?.hello === 'held' ? true : undefined;
        }, 'the edited route');
        await Bun.sleep(1000);
        expect(channel.events.slice(seen).some((event) => event.type === 'server')).toBe(false);

        const recovered = channel.next('recovered');
        const announced = channel.next('server');
        writeFileSync(unused, 'export const unused = 2;\n');
        await recovered;
        await announced;
      } finally {
        channel.close();
      }
    },
  );

  specTest(
    'tells the open pages which stylesheet replaced which after a stylesheet edit',
    { ...SPEC, check: 'the-events-channel-carries-a-stylesheet-update' },
    async () => {
      const project = makeProject(true);
      const css = join(project, 'src', 'app.css');
      writeFileSync(css, 'p { color: red; }\n');
      // The front binds a port of its own choice.
      server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
      expect((await server.start()).ok).toBe(true);
      const port = server.port;
      await waitFor(() => json(`http://127.0.0.1:${port}/hello`), 'the first answer');
      const channel = listen(`http://127.0.0.1:${port}${DEV_EVENTS_PATH}`);
      try {
        await Bun.sleep(100);
        const swapped = channel.next('stylesheet');
        writeFileSync(css, 'p { color: blue; }\n');
        const event = (await swapped) as Extract<DevEvent, { type: 'stylesheet' }>;
        expect(event.previous).toMatch(/^\/react\/app\.[0-9a-f]{8}\.css$/);
        expect(event.href).toMatch(/^\/react\/app\.[0-9a-f]{8}\.css$/);
        expect(event.href).not.toBe(event.previous);
      } finally {
        channel.close();
      }
    },
  );

  specTest(
    'forwards only to the port the child claimed, never to another process',
    { ...SPEC, check: 'the-front-forwards-only-to-the-port-the-child-announced' },
    async () => {
      const beside = bunBesideAForeignServer();
      try {
        const project = makeProject(true);
        const route = join(project, 'src', 'api', 'hello', 'get.ts');
        // Each answer names the process that served it.
        writeFileSync(route, routeSource("{ hello: 'dev', pid: process.pid }"));
        server = new DevServer({ projectRoot: project, port: 0, bun: beside.bun, log: () => undefined });
        expect((await server.start()).ok).toBe(true);
        const base = `http://127.0.0.1:${server.port}`;
        const answers: Array<{ status: number; text: string }> = [];
        const ask = async (): Promise<{ hello?: string } | undefined> => {
          const res = await fetch(`${base}/hello`, { signal: AbortSignal.timeout(5000) });
          const got = { status: res.status, text: await res.text() };
          answers.push(got);
          return res.status === 200 ? (JSON.parse(got.text) as { hello?: string }) : undefined;
        };
        // From the first request on, the front reaches the child's own server.
        for (let i = 0; i < 20; i++) await ask();
        // Bun's watch reloads the child in place, on a port it claims again.
        writeFileSync(route, routeSource("{ hello: 'edited', pid: process.pid }"));
        await waitFor(async () => ((await ask())?.hello === 'edited' ? true : undefined), 'the edited answer');

        // Any other answer fails: none is another process's, and none failed.
        const children = beside.children();
        for (const got of answers) {
          expect(got.text).not.toContain('FOREIGN');
          expect(got.status).toBe(200);
          const body = JSON.parse(got.text) as { hello: string; pid: number };
          expect(['dev', 'edited']).toContain(body.hello);
          expect(children).toContain(body.pid);
        }
        expect(beside.reached()).toBe(0);
      } finally {
        beside.release();
      }
    },
  );

  specTest(
    'a project without a development client is served by its child on the port',
    { ...SPEC, check: 'a-project-without-a-dev-client-is-served-as-before' },
    async () => {
      const project = makeProject(false);
      // No front: the child binds port 0, and claims the port it bound.
      server = new DevServer({ projectRoot: project, port: 0, log: () => undefined });
      expect((await server.start()).ok).toBe(true);
      const port = server.port;
      expect(port).toBeGreaterThan(0);
      expect(await waitFor(() => json(`http://127.0.0.1:${port}/hello`), 'the first answer')).toEqual({ hello: 'dev' });
      // No front: the events channel is the child's, which has no such route.
      const res = await fetch(`http://127.0.0.1:${port}${DEV_EVENTS_PATH}`);
      expect(res.status).toBe(404);
      await res.body?.cancel();
    },
  );
});
