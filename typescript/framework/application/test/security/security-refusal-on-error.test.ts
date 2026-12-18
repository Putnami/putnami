import { afterEach, beforeEach, describe, expect } from 'bun:test';
import {
  ForbiddenException,
  HttpException,
  resetDefaultLogger,
  setRootLogger,
  UnauthorizedException,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import { type Application, application } from '../../src/application';
import type { ErrorHandler } from '../../src/http/http-dispatcher';
import { HttpResponse } from '../../src/http/http-response';
import { http } from '../../src/http/http.plugin';
import { TelemetryCollector } from '../../src/telemetry/telemetry.collector';
import { clearCollector, setCollector } from '../../src/telemetry/telemetry.utils';

const feature = 'typescript/authentication-authorization';
const requirement = 'shaped-refusal';

let app: Application | undefined;
let logger: MemoryLogger;
let collector: TelemetryCollector;

beforeEach(() => {
  logger = new MemoryLogger();
  setRootLogger(logger);
  collector = new TelemetryCollector();
  setCollector(collector);
});

afterEach(async () => {
  await app?.stop();
  app = undefined;
  clearCollector(collector);
  resetDefaultLogger();
});

/** Serves `/private`, which needs the `admin` role; `x-user` names a caller with no role. */
async function serve(onError?: ErrorHandler): Promise<string> {
  const server = http({ port: 0, ...(onError ? { onError } : {}) });
  server.use(async (ctx, next) => {
    const user = ctx.req.headers.get('x-user');
    if (user) ctx.user = { sub: user, roles: [] };
    return next();
  });
  const plugin = api({ autoScan: false });
  plugin.register(
    '/private',
    {
      GET: endpoint()
        .secure({ roles: ['admin'] })
        .handle(() => ({ ok: true })),
    },
    'GET',
  );
  plugin.register(
    '/guarded',
    {
      GET: endpoint()
        .secure((user) => user['sub'] === 'owner')
        .handle(() => ({ ok: true })),
    },
    'GET',
  );
  app = application().use(server).use(plugin);
  await app.start();
  return `http://localhost:${server.getServer()?.port}`;
}

function counters(): Record<string, number> {
  const merged: Record<string, number> = {};
  for (const bucket of collector.drainAll()) {
    for (const [key, value] of Object.entries(bucket.counters)) merged[key] = (merged[key] ?? 0) + value;
  }
  return merged;
}

describe('a .secure() refusal through onError', () => {
  specTest(
    'onError answers the 401 and 403 body, and receives no detail of the failing check',
    { feature, requirement, check: 'on-error-shapes-a-secure-refusal' },
    async () => {
      const seen: unknown[] = [];
      const baseUrl = await serve((error) => {
        seen.push(error);
        if (error instanceof UnauthorizedException) {
          return HttpResponse.json({ errors: { token: ['is missing'] } }, { status: 401 });
        }
        if (error instanceof ForbiddenException) {
          return HttpResponse.json({ errors: { access: ['is denied'] } }, { status: 403 });
        }
        return undefined;
      });

      const anonymous = await fetch(`${baseUrl}/private`);
      expect(anonymous.status).toBe(401);
      expect(await anonymous.json()).toEqual({ errors: { token: ['is missing'] } });

      const forbidden = await fetch(`${baseUrl}/private`, { headers: { 'x-user': 'user-1' } });
      expect(forbidden.status).toBe(403);
      expect(await forbidden.json()).toEqual({ errors: { access: ['is denied'] } });

      // A custom guard's refusal goes through the same handler.
      const guarded = await fetch(`${baseUrl}/guarded`, { headers: { 'x-user': 'user-1' } });
      expect(guarded.status).toBe(403);
      expect(await guarded.json()).toEqual({ errors: { access: ['is denied'] } });
      seen.pop();

      // The exceptions name no role, scope or client: only the bare status text.
      expect(seen).toHaveLength(2);
      for (const error of seen) {
        expect(error).toBeInstanceOf(HttpException);
        const text = JSON.stringify((error as HttpException).getResponse()) + (error as HttpException).message;
        expect(text).not.toContain('admin');
        expect(text).not.toContain('role');
      }
      expect((seen[0] as HttpException).message).toBe('Unauthorized');
      expect((seen[1] as HttpException).message).toBe('Forbidden');

      // The decisions are still logged and counted.
      const decisions = counters();
      expect(decisions['security.auth_decisions.deny_unauthenticated.no_identity']).toBe(1);
      expect(decisions['security.auth_decisions.deny_role.missing_required_role']).toBe(1);
      expect(decisions['security.auth_decisions.deny_guard.guard_rejected']).toBe(1);
      expect(
        logger.entries.filter((e) => e.logger === 'security' && e.message === 'authorization denied'),
      ).toHaveLength(3);
    },
  );

  specTest(
    'without onError, or when it answers nothing, the refusal keeps its default body',
    { feature, requirement, check: 'an-unanswered-refusal-keeps-the-default-body' },
    async () => {
      // No handler, a handler that answers nothing, a catch-all that returns a
      // plain body for every error, and one that throws.
      const handlers: (ErrorHandler | undefined)[] = [
        undefined,
        () => undefined,
        () => ({ message: 'Something went wrong' }),
        () => {
          throw new Error('handler failed');
        },
      ];
      for (const onError of handlers) {
        const baseUrl = await serve(onError);
        const anonymous = await fetch(`${baseUrl}/private`);
        expect(anonymous.status).toBe(401);
        expect(await anonymous.json()).toEqual({ error: 'Unauthorized' });
        const forbidden = await fetch(`${baseUrl}/private`, { headers: { 'x-user': 'user-1' } });
        expect(forbidden.status).toBe(403);
        expect(await forbidden.json()).toEqual({ error: 'Forbidden' });
        const guarded = await fetch(`${baseUrl}/guarded`, { headers: { 'x-user': 'user-1' } });
        expect(guarded.status).toBe(403);
        expect(await guarded.json()).toEqual({ error: 'Forbidden' });
        await app?.stop();
        app = undefined;
      }
    },
  );
});
