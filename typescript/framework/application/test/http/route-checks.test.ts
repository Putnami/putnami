import { describe, expect } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Constrained, Email, Int, MinLength, Optional, type SchemaPrimitive } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api';
import { endpoint } from '../../src/api/route/endpoint';
import { application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import { emitRoutes, type GeneratedRoutes, routeShapeFingerprint } from '../../src/http/route-generation';
import { checksBuiltFromSource } from '../api/aot/function-count';

const requirement = { feature: 'typescript/generated-routes', requirement: 'inlined-validators' } as const;
const JSON_TYPE = { 'content-type': 'application/json' };

/** An application with one endpoint of each validated input, served with `routes` when given. */
function checkingApp(name: SchemaPrimitive = Constrained(MinLength(1)), routes?: GeneratedRoutes) {
  const create = endpoint()
    .params({ id: Int })
    .query({ verbose: Optional(Boolean) })
    .headers({ 'x-tenant': String })
    .body({ email: Email, name })
    .handle(async (ctx) => ({ id: ctx.params.id, body: await ctx.body() }));
  const server = http({ port: 0, secure: false, ...(routes ? { routes } : {}) });
  const app = application()
    .use(server)
    .use(api({ autoScan: false }).register('items/[id]', { POST: create }, 'POST'));
  return { app, server };
}

/** The routes module emitted for the shape of `checkingApp(name)`, imported as a build would serve it. */
async function emittedRoutes(
  name?: ReturnType<typeof Constrained>,
): Promise<{ code: string; routes: GeneratedRoutes }> {
  const { app, server } = checkingApp(name);
  await app.start();
  const shape = server.routeShape();
  await app.stop();
  if (!shape) throw new Error('the server compiled no route shape');
  const code = emitRoutes(shape);
  const dir = mkdtempSync(join(tmpdir(), 'route-checks-'));
  try {
    const file = join(dir, 'routes.gen.ts');
    writeFileSync(file, code);
    return { code, routes: (await import(file)) as GeneratedRoutes };
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

describe('generated routes: inlined input checks', () => {
  specTest(
    'a generated route validates its inputs with the checks the module holds, without building a function from source',
    { ...requirement, check: 'a-generated-route-validates-with-the-checks-compiled-at-build' },
    async () => {
      const { code, routes } = await emittedRoutes();
      for (const input of ['params', 'query', 'headers', 'body']) expect(code).toContain(`    ${input}: {`);
      const answers: [number, unknown][] = [];
      const built = await checksBuiltFromSource(async () => {
        const { app, server } = checkingApp(undefined, routes);
        await app.start();
        try {
          const base = `http://localhost:${server.getServer()?.port}`;
          const valid = { method: 'POST', headers: { ...JSON_TYPE, 'x-tenant': 'acme' } };
          for (const [path, body] of [
            ['/items/7', { email: 'a@b.co', name: 'n' }],
            ['/items/7', { email: 'a@b.co', name: '' }],
            ['/items/seven', { email: 'a@b.co', name: 'n' }],
            ['/items/7?verbose=maybe', { email: 'a@b.co', name: 'n' }],
          ] as const) {
            const response = await fetch(`${base}${path}`, { ...valid, body: JSON.stringify(body) });
            answers.push([response.status, await response.json()]);
          }
        } finally {
          await app.stop();
        }
      });
      expect(answers[0]).toEqual([200, { id: 7, body: { email: 'a@b.co', name: 'n' } }]);
      expect(answers.slice(1).map(([status]) => status)).toEqual([400, 400, 400]);
      expect(built).toBe(0);
    },
  );

  specTest(
    'a module whose checks were written for other schemas is another shape',
    { ...requirement, check: 'checks-written-for-other-schemas-are-another-shape' },
    async () => {
      // A bound of the same kind reads its value from today's schema: only another kind of check differs.
      const today = checkingApp(String);
      await today.app.start();
      const shape = today.server.routeShape();
      await today.app.stop();
      const { routes } = await emittedRoutes(Constrained(MinLength(1)));
      expect(shape).toBeDefined();
      // The same routes, options and forms: only the checks' code differs.
      expect(routes.fingerprint).not.toBe(routeShapeFingerprint(shape as NonNullable<typeof shape>));
    },
  );
});
