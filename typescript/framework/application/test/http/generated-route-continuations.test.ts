import { afterEach, expect, it } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { tryContext } from '@putnami/runtime';
import { application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import { middlewareFromForm } from '../../src/http/middleware-form';
import { emitRoutes, type GeneratedRoutes } from '../../src/http/route-generation';
import { CONFIGS } from './generated-routes/reference-app';

/*
 * The continuations a generated route builds once per route read the
 * request's context from the async context: these tests hold them to the
 * compiled route's answers, and hold the deadline's sweep out of any
 * request's context.
 */

const stops: (() => Promise<void>)[] = [];
const dirs: string[] = [];
afterEach(async () => {
  while (stops.length > 0) await stops.pop()?.();
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

type Server = ReturnType<typeof http>;

/** The routes the build writes for the server `make` builds, imported as a build serves them. */
async function generatedFor(make: () => { app: ReturnType<typeof application>; server: Server }) {
  const emitting = make();
  await emitting.app.start();
  const shape = emitting.server.routeShape();
  await emitting.app.stop();
  if (!shape) throw new Error('the server compiled no route shape');
  const code = emitRoutes(shape);
  const dir = mkdtempSync(join(tmpdir(), 'generated-route-continuations-'));
  dirs.push(dir);
  const path = join(dir, 'routes.gen.ts');
  writeFileSync(path, code);
  return { code, routes: (await import(path)) as GeneratedRoutes };
}

async function started(server: Server, app: ReturnType<typeof application>): Promise<string> {
  await app.start();
  stops.push(() => app.stop());
  return `http://localhost:${server.getServer()?.port}`;
}

/** A server whose one form keeps a passed flag, around an asynchronous handler. */
function passedFlagApp(requestTimeoutMs: number, routes: GeneratedRoutes | false) {
  const server = http({ ...CONFIGS.bare, requestTimeoutMs, port: 0, routes });
  server.use(
    middlewareFromForm<undefined>({
      option: 'test({ passed })',
      passes: (ctx) => ctx.headers.get('x-pass') === '1',
      leave: (ctx, response) => {
        if (ctx.headers.get('x-leave-throw') === '1') throw new Error('leave');
        response?.setHeader('x-left', 'yes');
        return response;
      },
    }),
  );
  server.get('/async', async (ctx) => {
    if (ctx.headers.get('x-reject') === '1') throw new Error('rejected');
    return { ok: true };
  });
  return { app: application().use(server), server };
}

async function passedFlagAnswers(base: string): Promise<unknown[]> {
  const answers: unknown[] = [];
  const cases: Record<string, string>[] = [
    {},
    { 'x-pass': '1' },
    { 'x-reject': '1' },
    { 'x-pass': '1', 'x-reject': '1' },
    { 'x-leave-throw': '1' },
    { 'x-leave-throw': '1', 'x-reject': '1' },
  ];
  for (const headers of cases) {
    const response = await fetch(`${base}/async`, { headers });
    const body = (await response.text()).replace(/,"stack":"[^"]*"/, '');
    answers.push({ headers, status: response.status, left: response.headers.get('x-left'), body });
  }
  return answers;
}

for (const requestTimeoutMs of [0, 1000]) {
  it(`a form's passed flag picks the continuations that carry it, as the compiled route answers (requestTimeoutMs ${requestTimeoutMs})`, async () => {
    const compiled = passedFlagApp(requestTimeoutMs, false);
    const expected = await passedFlagAnswers(await started(compiled.server, compiled.app));
    const { code, routes } = await generatedFor(() => passedFlagApp(requestTimeoutMs, false));
    expect(code).toContain('answered0_passed');
    expect(code).toContain(requestTimeoutMs > 0 ? 'rt.hold(ctx)' : 'rt.finish(ctx, answer)');
    const generated = passedFlagApp(requestTimeoutMs, routes);
    expect(await passedFlagAnswers(await started(generated.server, generated.app))).toEqual(expected);
  });
}

/** A server whose two routes never answer: each request answers 408, and records the context its abort sees. */
function slowApp(seen: string[], routes: GeneratedRoutes | false) {
  const server = http({ ...CONFIGS.bare, requestTimeoutMs: 150, port: 0, routes });
  for (const id of ['a', 'b']) {
    server.get(`/slow-${id}`, (ctx) => {
      ctx.signal?.addEventListener('abort', () => {
        const current = tryContext<{ route?: string }>();
        seen.push(`${ctx.route} in ${current?.route ?? 'no context'}`);
      });
      return new Promise(() => {});
    });
  }
  return { app: application().use(server), server };
}

it("a generated route's 408 runs in no other request's context", async () => {
  const { routes } = await generatedFor(() => slowApp([], false));
  const seen: string[] = [];
  const { app, server } = slowApp(seen, routes);
  const base = await started(server, app);
  const first = fetch(`${base}/slow-a`);
  await sleep(40);
  const second = fetch(`${base}/slow-b`);
  expect([(await first).status, (await second).status]).toEqual([408, 408]);
  await sleep(20);
  expect(seen.sort()).toEqual(['/slow-a in no context', '/slow-b in no context']);
});
