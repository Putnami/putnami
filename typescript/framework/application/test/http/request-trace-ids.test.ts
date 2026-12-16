import { afterEach, describe, expect } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import {
  buildJsonRecord,
  type LogEntry,
  resetDefaultLogger,
  resetLoggerConfig,
  setLogLevel,
  setRootLogger,
  useLogger,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import { type Application, application } from '../../src/application';
import { HttpResponse } from '../../src/http/http-response';
import { http } from '../../src/http/http.plugin';
import { LoggerMiddleware } from '../../src/http/logger.middleware';
import { RequestTraceIds, TRACE_RESPONSE_HEADER } from '../../src/http/trace-ids';
import { TraceMiddleware } from '../../src/http/trace.middleware';
import type { ServerOptions } from '../../src/http/server.config';
import { TelemetryCollector } from '../../src/telemetry/telemetry.collector';
import { TelemetryMiddleware } from '../../src/telemetry/telemetry.middleware';
import { clearCollector, setCollector } from '../../src/telemetry/telemetry.utils';

interface TraceFixture {
  header: string;
  fields: { traceId: string; spanId: string; requestId: string };
  maxRequestIdBytes: number;
  identityCases: Array<{
    name: string;
    headers: Record<string, string>;
    source: 'traceparent' | 'x-cloud-trace-context' | 'new';
    traceId?: string;
  }>;
  responseCases: Array<{ traceId: string; spanId: string; sampled: boolean; header: string }>;
}

const fixture = (
  JSON.parse(
    readFileSync(
      join(import.meta.dir, '../../../../../protocols/telemetry/fixtures/conventions/request-logs.json'),
      'utf8',
    ),
  ) as { trace: TraceFixture }
).trace;

const PROTOCOL = 'telemetry/request-logs';
const FEATURE = 'typescript/http-services';
const TRACEPARENT = '00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01';
const TRACE_ID = '4bf92f3577b34da6a3ce929d0e0e4736';
const TRACE_RESPONSE = /^00-([0-9a-f]{32})-([0-9a-f]{16})-(0[01])$/;

/** The trace and span ids a response's traceresponse header carries. */
function responseIds(response: Response): { traceId: string; spanId: string; flags: string } {
  const value = response.headers.get(fixture.header) ?? '';
  const match = TRACE_RESPONSE.exec(value);
  if (!match) throw new Error(`traceresponse "${value}" is not 00-<trace>-<span>-<flags>`);
  return { traceId: match[1]!, spanId: match[2]!, flags: match[3]! };
}

describe('request trace ids', () => {
  let app: Application | undefined;
  let collector: TelemetryCollector | undefined;
  let served: ReturnType<typeof http> | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
    if (collector) clearCollector(collector);
    collector = undefined;
    resetDefaultLogger();
    resetLoggerConfig();
  });

  /** Serve the test routes, through the logger middleware and `middlewares`, and return the base URL. */
  async function serve(
    options: Partial<ServerOptions> = {},
    middlewares: Array<Parameters<ReturnType<typeof http>['use']>[0]> = [],
  ): Promise<string> {
    const plugin = http({ port: 0, ...options });
    served = plugin;
    plugin.use(LoggerMiddleware());
    for (const middleware of middlewares) plugin.use(middleware);
    plugin.get('/ok', () => ({ ok: true }));
    plugin.post('/ok', () => ({ ok: true }));
    plugin.get('/answer', () => new HttpResponse('answer'));
    plugin.get('/fail', () => {
      throw new Error('boom');
    });
    plugin.get('/log', () => {
      useLogger('app').info('handled');
      return new HttpResponse('logged');
    });
    plugin.native('/native', () => new Response('native'));
    plugin.native('/static', new Response('static'));
    app = application().use(plugin);
    await app.start();
    return `http://localhost:${plugin.getServer()?.port}`;
  }

  specTest(
    'the server takes each fixture request id',
    {
      feature: PROTOCOL,
      requirement: 'request-trace-identity',
      check: 'the-typescript-server-takes-the-fixture-request-ids',
    },
    async () => {
      const base = await serve();
      for (const testCase of fixture.identityCases) {
        const first = responseIds(await fetch(`${base}/ok`, { headers: testCase.headers }));
        if (testCase.source === 'new') {
          for (const value of Object.values(testCase.headers)) {
            expect(value.toLowerCase()).not.toContain(first.traceId);
          }
        } else {
          expect(first.traceId).toBe(testCase.traceId!);
        }
        for (const value of Object.values(testCase.headers)) expect(value).not.toContain(first.spanId);
        const again = responseIds(await fetch(`${base}/ok`, { headers: testCase.headers }));
        expect(again.spanId).not.toBe(first.spanId);
        if (testCase.source === 'new') expect(again.traceId).not.toBe(first.traceId);
      }
    },
  );

  specTest(
    'the server span has the request ids',
    { feature: PROTOCOL, requirement: 'request-trace-identity', check: 'a-typescript-server-span-has-the-request-ids' },
    async () => {
      collector = new TelemetryCollector();
      setCollector(collector);
      const base = await serve({}, [TelemetryMiddleware(collector)]);
      const cases: Array<Record<string, string>> = [
        {},
        { traceparent: TRACEPARENT },
        { 'x-cloud-trace-context': `${TRACE_ID}/1;o=1` },
      ];
      for (const headers of cases) {
        const ids = responseIds(await fetch(`${base}/ok`, { headers }));
        const spans = collector.drainSpans().filter((span) => span.kind === 2);
        expect(spans.length).toBe(1);
        expect(spans[0]!.traceId).toBe(ids.traceId);
        expect(spans[0]!.spanId).toBe(ids.spanId);
      }
    },
  );

  specTest(
    'the server writes the fixture traceresponse',
    {
      feature: PROTOCOL,
      requirement: 'trace-response-header',
      check: 'the-typescript-server-writes-the-fixture-traceresponse',
    },
    async () => {
      for (const testCase of fixture.responseCases) {
        const ids = new RequestTraceIds(testCase.traceId, testCase.spanId);
        ids.sampled = testCase.sampled;
        expect(ids.header).toBe(testCase.header);
      }
      expect(fixture.header).toBe(TRACE_RESPONSE_HEADER);
      collector = new TelemetryCollector();
      setCollector(collector);
      const base = await serve({}, [TelemetryMiddleware(collector)]);
      for (const testCase of fixture.responseCases) {
        const flags = testCase.sampled ? '01' : '00';
        const traceparent = `00-${testCase.traceId}-${testCase.spanId}-${flags}`;
        const response = await fetch(`${base}/ok`, { headers: { traceparent } });
        const ids = responseIds(response);
        expect(ids.traceId).toBe(testCase.traceId);
        expect(ids.flags).toBe(flags);
        expect(response.headers.get(TRACE_RESPONSE_HEADER)).toBe(`00-${testCase.traceId}-${ids.spanId}-${flags}`);
      }
    },
  );

  specTest(
    'every response carries the request ids',
    { feature: FEATURE, requirement: 'request-trace-identity', check: 'every-response-carries-the-request-ids' },
    async () => {
      const base = await serve();
      const cases: Array<[string, string, number]> = [
        ['GET', '/ok', 200],
        ['GET', '/answer', 200],
        ['GET', '/native', 200],
        ['POST', '/native', 200],
        ['GET', '/missing', 404],
        ['DELETE', '/ok', 405],
        ['GET', '/fail', 500],
      ];
      for (const [method, path, status] of cases) {
        const response = await fetch(`${base}${path}`, { method, headers: { traceparent: TRACEPARENT } });
        expect(response.status).toBe(status);
        const ids = responseIds(response);
        expect(ids.traceId).toBe(TRACE_ID);
        const body = await response.text();
        expect(body).not.toContain(ids.traceId);
        expect(body).not.toContain(ids.spanId);
      }
    },
  );

  specTest(
    'a static native route answers as Bun serves it, with its ETag',
    { feature: FEATURE, requirement: 'request-trace-identity', check: 'every-response-carries-the-request-ids' },
    async () => {
      const base = await serve();
      const first = await fetch(`${base}/static`);
      expect(await first.text()).toBe('static');
      expect(first.headers.get(TRACE_RESPONSE_HEADER)).toBeNull();
      const etag = first.headers.get('etag');
      expect(etag).not.toBeNull();
      const again = await fetch(`${base}/static`, { headers: { 'If-None-Match': etag! } });
      expect(again.status).toBe(304);
    },
  );

  specTest(
    'routes registered after start, a WebSocket route among them, carry the request ids',
    { feature: FEATURE, requirement: 'request-trace-identity', check: 'every-response-carries-the-request-ids' },
    async () => {
      const base = await serve({ secure: false, httpMethods: {} });
      const before = await fetch(`${base}/answer`, { method: 'DELETE' });
      await before.text();
      expect(before.status).toBe(405);
      expect(responseIds(before).traceId).toMatch(/^[0-9a-f]{32}$/);
      served!.route('OPEN', '/ws', () => undefined);
      served!.delete('/answer', () => ({ deleted: true }));
      const after = await fetch(`${base}/answer`, { method: 'DELETE', headers: { traceparent: TRACEPARENT } });
      expect(after.status).toBe(200);
      expect(await after.json()).toEqual({ deleted: true });
      expect(responseIds(after).traceId).toBe(TRACE_ID);
    },
  );

  specTest(
    'a server with traceResponse false reads no traceparent and writes no traceresponse',
    { feature: FEATURE, requirement: 'request-trace-identity', check: 'a-server-with-its-request-ids-off-writes-none' },
    async () => {
      const base = await serve({ traceResponse: false });
      for (const [method, path, status] of [
        ['GET', '/ok', 200],
        ['GET', '/fail', 500],
        ['GET', '/missing', 404],
        ['DELETE', '/ok', 405],
      ] as const) {
        const response = await fetch(`${base}${path}`, { method, headers: { traceparent: TRACEPARENT } });
        await response.text();
        expect(response.status).toBe(status);
        expect(response.headers.get(TRACE_RESPONSE_HEADER)).toBeNull();
      }
    },
  );

  /** The records `path` leaves, each as the JSON sink prints it, and the response's ids. */
  async function recordsOf(
    base: string,
    memory: MemoryLogger,
    path: string,
    headers: Record<string, string> = {},
  ): Promise<{ records: Array<Record<string, unknown>>; traceId: string; spanId: string }> {
    memory.entries.length = 0;
    const response = await fetch(`${base}${path}`, { headers: { traceparent: TRACEPARENT, ...headers } });
    await response.text();
    const { traceId, spanId } = responseIds(response);
    return { records: memory.entries.map((entry: LogEntry) => buildJsonRecord(entry)), traceId, spanId };
  }

  specTest(
    'records carry the request ids, with or without async context',
    { feature: FEATURE, requirement: 'request-trace-identity', check: 'records-carry-the-request-ids' },
    async () => {
      const memory = new MemoryLogger();
      setLogLevel('debug');
      setRootLogger(memory);
      const base = await serve();
      const { records, traceId, spanId } = await recordsOf(base, memory, '/log');
      expect(records.length).toBe(2);
      for (const record of records) {
        expect(record).toMatchObject({ trace_id: traceId, span_id: spanId, traceId });
        expect(record).not.toHaveProperty('request_id');
      }
      await app?.stop();

      // With async context off, the access and error records still carry them.
      const off = await serve({ asyncContext: false });
      for (const path of ['/ok', '/fail']) {
        const answered = await recordsOf(off, memory, path);
        const access = answered.records.filter((record) => record['logger'] === 'http');
        expect(access.length).toBe(1);
        expect(access[0]).toMatchObject({ trace_id: answered.traceId, span_id: answered.spanId });
      }
    },
  );

  specTest(
    'the logger writes the fixture request fields',
    {
      feature: PROTOCOL,
      requirement: 'request-log-fields',
      check: 'the-typescript-logger-writes-the-fixture-request-fields',
    },
    async () => {
      const memory = new MemoryLogger();
      setRootLogger(memory);
      const base = await serve({}, [TraceMiddleware()]);
      const incoming = 'r'.repeat(fixture.maxRequestIdBytes);
      const { records, traceId, spanId } = await recordsOf(base, memory, '/log', { 'X-Correlation-ID': incoming });
      const record = records.find((each) => each['message'] === 'handled');
      expect(record).toMatchObject({
        [fixture.fields.traceId]: traceId,
        [fixture.fields.spanId]: spanId,
        [fixture.fields.requestId]: incoming,
        traceId,
      });
    },
  );

  specTest(
    'the legacy header echoes the incoming value',
    { feature: FEATURE, requirement: 'request-trace-identity', check: 'the-legacy-header-echoes-the-incoming-value' },
    async () => {
      const memory = new MemoryLogger();
      setRootLogger(memory);
      const base = await serve({}, [TraceMiddleware()]);
      const tooLong = 'r'.repeat(fixture.maxRequestIdBytes + 1);
      const cases: Array<[string, string, string | undefined]> = [
        ['client-id', 'client-id', 'client-id'],
        ['', TRACE_ID, undefined],
        [TRACE_ID, TRACE_ID, undefined],
        [tooLong, tooLong, undefined],
      ];
      for (const [incoming, echo, requestId] of cases) {
        memory.entries.length = 0;
        const headers: Record<string, string> = { traceparent: TRACEPARENT };
        if (incoming) headers['X-Correlation-ID'] = incoming;
        const response = await fetch(`${base}/log`, { headers });
        await response.text();
        expect(response.headers.get('X-Correlation-ID')).toBe(echo);
        expect(responseIds(response).traceId).toBe(TRACE_ID);
        const record = memory.entries
          .map((entry) => buildJsonRecord(entry))
          .find((each) => each['message'] === 'handled');
        expect(record?.['request_id']).toBe(requestId);
      }
    },
  );
});
