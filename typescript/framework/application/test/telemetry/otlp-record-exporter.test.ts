import { afterEach, beforeEach, describe, expect, type Mock, mock, spyOn } from 'bun:test';
import { registerTelemetryTokenSource, resetDefaultLogger, setRootLogger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger, resetTelemetryTokenSourceForTest } from '@putnami/runtime/testing';
import { OtlpLogSink } from '../../src/telemetry/otlp-log.sink';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { SignalDelays, setSignalDelays } from '../../src/telemetry/export-directive';
import {
  type OtlpEventRecord,
  OtlpRecordExporter,
  RECORD_BATCH_SIZE,
  renderRecord,
} from '../../src/telemetry/otlp-record.exporter';

interface OtlpAny {
  stringValue?: string;
  intValue?: string;
}
interface OtlpLogRecord {
  timeUnixNano?: string;
  severityNumber?: number;
  body?: OtlpAny;
  attributes?: Array<{ key: string; value: OtlpAny }>;
  traceId?: string;
  spanId?: string;
  eventName?: string;
}
interface OtlpLogsRequest {
  resourceLogs: Array<{
    scopeLogs: Array<{ scope: { name?: string; version?: string }; logRecords: OtlpLogRecord[] }>;
  }>;
}

const REQUIREMENT = { feature: 'typescript/event-records', requirement: 'event-records-on-their-own-channel' };
const ENDPOINT = 'https://collector.test';

const record = (over: Partial<OtlpEventRecord> = {}): OtlpEventRecord => ({
  timeUnixNano: '1788343198250000000',
  eventName: 'putnami.analytics.event',
  attributes: { 'analytics.name': 'page_view', 'analytics.seq': 3 },
  ...over,
});

describe('OtlpRecordExporter', () => {
  const originalFetch = globalThis.fetch;
  let stderr: Mock<typeof console.error>;
  let calls: Array<{ url: string; authorization: string | undefined; body: string }>;

  beforeEach(() => {
    stderr = spyOn(console, 'error').mockImplementation(() => undefined);
    setRootLogger(new MemoryLogger());
    calls = [];
    globalThis.fetch = mock((url: string, init: RequestInit) => {
      const headers = init.headers as Record<string, string>;
      calls.push({ url, authorization: headers['Authorization'], body: init.body as string });
      return Promise.resolve(new Response(null, { status: 200 }));
    }) as unknown as typeof fetch;
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    resetTelemetryTokenSourceForTest();
    resetDefaultLogger();
    stderr.mockRestore();
  });

  const logRecords = (body: string) => (JSON.parse(body) as OtlpLogsRequest).resourceLogs[0].scopeLogs[0];

  specTest(
    'pushes each record with its scope, event name, typed attributes and trace, and no body',
    { ...REQUIREMENT, check: 'a-record-carries-its-scope-event-name-and-trace' },
    async () => {
      const exporter = new OtlpRecordExporter({
        endpoint: ENDPOINT,
        scopeName: 'putnami.analytics',
        scopeVersion: '1',
      });
      exporter.emit(record({ traceId: '4bf92f3577b34da6a3ce929d0e0e4736', spanId: '00f067aa0ba902b7' }));
      exporter.emit(record());
      await exporter.close();

      expect(calls).toHaveLength(1);
      expect(calls[0].url).toBe(`${ENDPOINT}/v1/logs`);
      const scope = logRecords(calls[0].body);
      expect(scope.scope).toEqual({ name: 'putnami.analytics', version: '1' });
      const [traced, plain] = scope.logRecords;
      expect(traced.eventName).toBe('putnami.analytics.event');
      expect(traced.timeUnixNano).toBe('1788343198250000000');
      expect(traced.body).toBeUndefined();
      expect(traced.traceId).toBe('4bf92f3577b34da6a3ce929d0e0e4736');
      expect(traced.spanId).toBe('00f067aa0ba902b7');
      expect(traced.attributes).toEqual([
        { key: 'analytics.name', value: { stringValue: 'page_view' } },
        { key: 'analytics.seq', value: { intValue: '3' } },
      ]);
      expect(plain.traceId).toBeUndefined();
      expect(plain.spanId).toBeUndefined();
    },
  );

  specTest(
    'asks the registered token source, as the log sink does',
    { ...REQUIREMENT, check: 'records-are-pushed-with-the-collector-credential' },
    async () => {
      const asked: string[] = [];
      registerTelemetryTokenSource(async (endpoint) => {
        asked.push(endpoint);
        return 'workload-token';
      });
      const exporter = new OtlpRecordExporter({ endpoint: ENDPOINT, scopeName: 'putnami.analytics' });
      exporter.emit(record());
      await exporter.close();

      expect(asked).toEqual([ENDPOINT]);
      expect(calls[0].authorization).toBe('Bearer workload-token');
    },
  );

  specTest(
    'drops the oldest past its bound, apart from the log sink, and counts the drop',
    { ...REQUIREMENT, check: 'the-record-queue-is-bounded-and-its-own' },
    async () => {
      const drops: number[] = [];
      const exporter = new OtlpRecordExporter({
        endpoint: ENDPOINT,
        scopeName: 'putnami.analytics',
        maxQueue: 2,
        onDrop: (records) => drops.push(records),
      });
      const logs = new OtlpLogSink({ endpoint: ENDPOINT, maxQueue: 2 });
      logs.write({ level: 'info', message: 'kept', timestamp: new Date().toISOString() });
      for (const seq of [1, 2, 3]) {
        exporter.emit(record({ attributes: { 'analytics.seq': seq } }));
      }
      expect(exporter.pending).toBe(2);
      expect(drops).toEqual([1]);
      await exporter.close();
      await logs.close();

      const pushed = calls.map((call) => logRecords(call.body));
      const analytics = pushed.find((scope) => scope.scope.name === 'putnami.analytics');
      expect(analytics?.logRecords.map((r) => r.attributes?.[0]?.value.intValue)).toEqual(['2', '3']);
      const ordinary = pushed.find((scope) => scope.scope.name !== 'putnami.analytics');
      expect(ordinary?.logRecords.map((r) => r.body?.stringValue)).toEqual(['kept']);
    },
  );

  specTest(
    'pushes a full batch ahead of its timer, and ignores records after close',
    { ...REQUIREMENT, check: 'the-record-queue-is-bounded-and-its-own' },
    async () => {
      const exporter = new OtlpRecordExporter({ endpoint: ENDPOINT, scopeName: 'putnami.analytics' });
      for (let i = 0; i < RECORD_BATCH_SIZE; i += 1) {
        exporter.emit(record());
      }
      await exporter.flush();
      expect(calls).toHaveLength(1);
      expect(logRecords(calls[0].body).logRecords).toHaveLength(RECORD_BATCH_SIZE);

      await exporter.close();
      exporter.emit(record());
      expect(exporter.pending).toBe(0);
    },
  );

  specTest(
    'renders the record the telemetry protocol fixture holds, event name included',
    { ...REQUIREMENT, check: 'a-record-carries-its-scope-event-name-and-trace' },
    () => {
      const fixture = JSON.parse(
        readFileSync(
          join(__dirname, '../../../../../protocols/telemetry/fixtures/logs/valid/event-record.json'),
          'utf8',
        ),
      ) as OtlpLogsRequest;
      const [expected] = fixture.resourceLogs[0].scopeLogs[0].logRecords;
      const rendered = renderRecord(
        record({ traceId: '4bf92f3577b34da6a3ce929d0e0e4736', spanId: '00f067aa0ba902b7' }),
      );
      expect(JSON.parse(JSON.stringify(rendered))).toEqual(expected);
      expect(renderRecord(record({ attributes: { ratio: 0.5 } }))['attributes']).toEqual([
        { key: 'ratio', value: { doubleValue: 0.5 } },
      ]);
      expect(renderRecord(record({ attributes: { big: 1e21, nan: Number.NaN } }))['attributes']).toEqual([
        { key: 'big', value: { doubleValue: 1e21 } },
        { key: 'nan', value: { stringValue: 'NaN' } },
      ]);
    },
  );

  specTest(
    'is built from the environment, and not when telemetry is off',
    { ...REQUIREMENT, check: 'records-are-pushed-with-the-collector-credential' },
    () => {
      const options = { scopeName: 'putnami.analytics' };
      const exporter = OtlpRecordExporter.fromEnvironment(options, { OTEL_EXPORTER_OTLP_ENDPOINT: ENDPOINT });
      expect(exporter).toBeInstanceOf(OtlpRecordExporter);
      void exporter?.close();
      expect(OtlpRecordExporter.fromEnvironment(options, {})).toBeUndefined();
      expect(
        OtlpRecordExporter.fromEnvironment(options, {
          OTEL_EXPORTER_OTLP_ENDPOINT: ENDPOINT,
          OTEL_SDK_DISABLED: 'true',
        }),
      ).toBeUndefined();
    },
  );

  specTest(
    'drops what is left at close while the collector asks to wait, and says so',
    { ...REQUIREMENT, check: 'the-record-queue-is-bounded-and-its-own' },
    async () => {
      const endpoint = 'https://waiting.collector.test';
      const delays = new SignalDelays();
      const previous = setSignalDelays(delays);
      try {
        delays.observe(endpoint, '/v1/logs', 429, '120');
        const drops: number[] = [];
        const exporter = new OtlpRecordExporter({
          endpoint,
          scopeName: 'putnami.analytics',
          onDrop: (n) => drops.push(n),
        });
        exporter.emit(record());
        await exporter.close();
        expect(calls).toHaveLength(0);
        expect(drops).toEqual([1]);
        expect(stderr.mock.calls.map((call) => String(call[0])).join('\n')).toContain(
          'dropped event records at shutdown',
        );
      } finally {
        setSignalDelays(previous);
      }
    },
  );

  specTest(
    'sends a backlog in requests of at most one batch, and counts a refused one',
    { ...REQUIREMENT, check: 'the-record-queue-is-bounded-and-its-own' },
    async () => {
      const endpoint = 'https://backlog.collector.test';
      const waiting = new SignalDelays();
      const previous = setSignalDelays(waiting);
      try {
        waiting.observe(endpoint, '/v1/logs', 429, '120');
        const drops: number[] = [];
        const exporter = new OtlpRecordExporter({
          endpoint,
          scopeName: 'putnami.analytics',
          onDrop: (n) => drops.push(n),
        });
        for (let i = 0; i < RECORD_BATCH_SIZE * 2 + 100; i += 1) {
          exporter.emit(record());
        }
        await exporter.flush();
        expect(calls).toHaveLength(0);
        expect(exporter.pending).toBe(RECORD_BATCH_SIZE * 2 + 100);

        setSignalDelays(new SignalDelays());
        await exporter.close();
        expect(calls.map((call) => logRecords(call.body).logRecords.length)).toEqual([
          RECORD_BATCH_SIZE,
          RECORD_BATCH_SIZE,
          100,
        ]);
        expect(drops).toEqual([]);

        const refused = new OtlpRecordExporter({
          endpoint,
          scopeName: 'putnami.analytics',
          onDrop: (n) => drops.push(n),
        });
        globalThis.fetch = mock(() => Promise.resolve(new Response(null, { status: 500 }))) as unknown as typeof fetch;
        refused.emit(record());
        refused.emit(record());
        await refused.close();
        expect(drops).toEqual([2]);
      } finally {
        setSignalDelays(previous);
      }
    },
  );

  specTest(
    'puts a batch the collector answered with a 429 back at the head, and drops one sent without a credential',
    { ...REQUIREMENT, check: 'the-record-queue-is-bounded-and-its-own' },
    async () => {
      const endpoint = 'https://throttling.collector.test';
      const previous = setSignalDelays(new SignalDelays());
      try {
        globalThis.fetch = mock(() =>
          Promise.resolve(new Response(null, { status: 429, headers: { 'Retry-After': '120' } })),
        ) as unknown as typeof fetch;
        const drops: number[] = [];
        const exporter = new OtlpRecordExporter({
          endpoint,
          scopeName: 'putnami.analytics',
          onDrop: (n) => drops.push(n),
        });
        exporter.emit(record());
        exporter.emit(record());
        await exporter.flush();
        expect(exporter.pending).toBe(2);
        expect(drops).toEqual([]);
        await exporter.close();
        expect(drops).toEqual([2]);

        setSignalDelays(new SignalDelays());
        registerTelemetryTokenSource(async () => {
          throw new Error('no token');
        });
        const uncredentialed = new OtlpRecordExporter({
          endpoint,
          scopeName: 'putnami.analytics',
          onDrop: (n) => drops.push(n),
        });
        for (let i = 0; i < RECORD_BATCH_SIZE + 1; i += 1) {
          uncredentialed.emit(record());
        }
        await uncredentialed.close();
        expect(drops).toEqual([2, RECORD_BATCH_SIZE, 1]);
      } finally {
        setSignalDelays(previous);
      }
    },
  );

  specTest(
    'starts no batch past its close deadline, and counts what it leaves',
    { ...REQUIREMENT, check: 'the-record-queue-is-bounded-and-its-own' },
    async () => {
      const drops: number[] = [];
      const exporter = new OtlpRecordExporter({
        endpoint: ENDPOINT,
        scopeName: 'putnami.analytics',
        onDrop: (n) => drops.push(n),
      });
      exporter.emit(record());
      await exporter.close(0);
      expect(calls).toHaveLength(0);
      expect(drops).toEqual([1]);
      expect(stderr.mock.calls.map((call) => String(call[0])).join('\n')).toContain('the shutdown deadline passed');
    },
  );

  specTest(
    'bounds a push already scheduled when close is called, with at most one request past the deadline',
    { ...REQUIREMENT, check: 'the-record-queue-is-bounded-and-its-own' },
    async () => {
      let sent = 0;
      globalThis.fetch = mock(
        () =>
          new Promise<Response>((resolve) => {
            sent += 1;
            setTimeout(() => resolve(new Response(null, { status: 200 })), 50);
          }),
      ) as unknown as typeof fetch;
      const drops: number[] = [];
      const exporter = new OtlpRecordExporter({
        endpoint: ENDPOINT,
        scopeName: 'putnami.analytics',
        onDrop: (n) => drops.push(n),
      });
      for (let i = 0; i < RECORD_BATCH_SIZE * 2; i += 1) {
        exporter.emit(record());
      }
      await exporter.close(10);

      expect(sent).toBeLessThanOrEqual(1);
      const later = Date.now();
      await exporter.close(60_000);
      expect(Date.now() - later).toBeLessThan(1000);
      expect(drops.reduce((sum, n) => sum + n, 0)).toBe(RECORD_BATCH_SIZE * 2 - RECORD_BATCH_SIZE * sent);
      expect(exporter.pending).toBe(0);
    },
  );
});
