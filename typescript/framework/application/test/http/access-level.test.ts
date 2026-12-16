import { afterEach, beforeEach, describe, expect } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import {
  applyLoggerSettings,
  type LogLevel,
  observeLogRecords,
  resetDefaultLogger,
  resetLoggerConfig,
  runInContext,
  setAccessSettings,
  setDirectiveMayAddRecords,
  setLogLevel,
  setRootLogger,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import { application } from '../../src/application';
import { setAccessDirective } from '../../src/http/access-level';
import { HttpResponse } from '../../src/http/http-response';
import { http } from '../../src/http/http.plugin';
import { LoggerMiddleware } from '../../src/http/logger.middleware';
import { DirectiveReceiver } from '../../src/telemetry/export-directive';

interface AccessCase {
  name: string;
  status: number;
  route?: Record<string, string>;
  service?: Record<string, string>;
  directive?: string;
  mayAddRecords?: boolean;
  level: string;
}

const { accessCases } = JSON.parse(
  readFileSync(
    join(import.meta.dir, '../../../../../protocols/telemetry/fixtures/conventions/request-logs.json'),
    'utf8',
  ),
) as { accessCases: AccessCase[] };

const feature = 'typescript/http-services';
const requirement = 'access-record-levels';

/** The level of the one access record a request answered with `status` at `route` leaves, or `off` when it leaves none. */
async function accessLevelOf(status: number, route: string): Promise<string> {
  const logger = new MemoryLogger();
  const context = { method: 'GET', route, path: () => route, logger };
  const middleware = LoggerMiddleware();
  await runInContext(context, () =>
    middleware(context as never, async () => new HttpResponse('answer', { status }) as HttpResponse),
  );
  expect(logger.entries.length).toBeLessThanOrEqual(1);
  return logger.entries[0]?.level ?? 'off';
}

describe('access record levels', () => {
  beforeEach(() => {
    resetLoggerConfig();
    setLogLevel('debug');
  });
  afterEach(() => {
    resetLoggerConfig();
    setAccessDirective(undefined);
  });

  specTest(
    'the access record logs at the fixture level',
    { feature, requirement, check: 'the-access-record-follows-the-fixture-table' },
    async () => {
      const receiver = new DirectiveReceiver(() => 0);
      for (const c of accessCases) {
        resetLoggerConfig();
        setLogLevel('debug');
        setAccessDirective(undefined);
        setAccessSettings({ levels: c.service, routes: c.route ? { '/case': c.route } : undefined });
        setDirectiveMayAddRecords(c.mayAddRecords ?? false);
        if (c.directive !== undefined) receiver.receive(`log-access=${c.directive}, ttl=60`);
        expect<AccessCase>({ ...c, level: await accessLevelOf(c.status, '/case') }).toEqual(c);
      }

      // A 5xx that recorded an error writes its error record at error, whatever the table says.
      setAccessDirective(undefined);
      setAccessSettings({ levels: { '5xx': 'off' } });
      const logger = new MemoryLogger();
      const context = { method: 'GET', route: '/boom', path: () => '/boom', logger };
      await runInContext(context, () =>
        LoggerMiddleware()(context as never, () => Promise.reject(new Error('boom'))).catch(() => undefined),
      );
      expect(logger.entries.map((entry) => entry.level)).toEqual(['error']);
    },
  );

  specTest(
    'a changed logger.access applies to the next request',
    { feature, requirement, check: 'a-changed-access-table-applies-to-the-next-request' },
    async () => {
      const memory = new MemoryLogger();
      setRootLogger(memory);
      const plugin = http({ port: 0 });
      plugin.use(LoggerMiddleware());
      plugin.get('/items', () => HttpResponse.json({ ok: true }));
      plugin.get('/missing', () => new HttpResponse('no', { status: 404 }));
      plugin.get('/failed', () => new HttpResponse('down', { status: 503 }));
      const app = application().use(plugin);
      await app.start();
      try {
        const base = `http://localhost:${plugin.getServer()?.port}`;
        const levels = async (): Promise<Record<string, LogLevel | undefined>> => {
          memory.entries.length = 0;
          for (const path of ['/items', '/missing', '/failed']) await (await fetch(`${base}${path}`)).text();
          const of = (path: string) => memory.entries.find((entry) => entry.message === `[GET] ${path}`)?.level;
          return { '/items': of('/items'), '/missing': of('/missing'), '/failed': of('/failed') };
        };

        // The defaults: a success at debug, a client error at info, a 5xx without an error at error.
        setLogLevel('debug');
        expect(await levels()).toEqual({ '/items': 'debug', '/missing': 'info', '/failed': 'error' });

        // A new logger block applies to the next request, service table and route table alike.
        applyLoggerSettings({
          level: 'debug',
          levels: {},
          directiveMayAddRecords: false,
          access: { levels: { '4xx': 'warn', '5xx': 'off' }, routes: { '/items': { '2xx': 'info' } } },
        });
        expect(await levels()).toEqual({ '/items': 'info', '/missing': 'warn', '/failed': undefined });

        applyLoggerSettings({
          level: 'debug',
          levels: {},
          directiveMayAddRecords: false,
          access: { levels: {}, routes: {} },
        });
        expect(await levels()).toEqual({ '/items': 'debug', '/missing': 'info', '/failed': 'error' });
      } finally {
        await app.stop();
        resetDefaultLogger();
      }
    },
  );

  specTest(
    'an off entry writes no record and counts none',
    { feature, requirement, check: 'an-off-entry-writes-and-counts-no-record' },
    async () => {
      const records: string[] = [];
      const stop = observeLogRecords((level, outcome) => records.push(`${level}:${outcome}`));
      try {
        // A record at its level is counted as written.
        expect(await accessLevelOf(200, '/ok')).toBe('debug');
        expect(records).toEqual(['debug:emitted']);

        // An off entry writes nothing and counts nothing.
        records.length = 0;
        setAccessSettings({ levels: { '2xx': 'off' } });
        expect(await accessLevelOf(200, '/ok')).toBe('off');
        expect(records).toEqual([]);

        // A route's off entry hides only that route.
        setAccessSettings({ routes: { '/health': { '2xx': 'off' } } });
        expect(await accessLevelOf(200, '/health')).toBe('off');
        expect(await accessLevelOf(200, '/ok')).toBe('debug');
        expect(records).toEqual(['debug:emitted']);
      } finally {
        stop();
      }
    },
  );
});
