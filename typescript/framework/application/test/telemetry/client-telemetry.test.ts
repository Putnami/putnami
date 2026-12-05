import { afterEach, describe, expect, it } from 'bun:test';
import { runInContext, tryContext } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { startTelemetrySpan, type TelemetryTraceContext } from '../../src/telemetry/client-telemetry';
import { TelemetryCollector } from '../../src/telemetry/telemetry.collector';
import { clearCollector, setCollector } from '../../src/telemetry/telemetry.utils';

const TRACE_ID = '11111111111111111111111111111111';
const PARENT_SPAN_ID = '2222222222222222';

describe('framework telemetry spans', () => {
  let collector: TelemetryCollector | undefined;

  afterEach(() => {
    if (collector) clearCollector(collector);
    collector = undefined;
  });

  it('leaves the status of a successful span unset when it asks to, and records an error either way', () => {
    collector = new TelemetryCollector();
    setCollector(collector);
    startTelemetrySpan({ name: 'SELECT tasks', kind: 'client', successStatus: 'unset' }).finish();
    startTelemetrySpan({ name: 'SELECT runs', kind: 'client', successStatus: 'unset' }).finish({
      code: 'db.operation_failed',
    });
    startTelemetrySpan({ name: 'GET /widgets', kind: 'client' }).finish();
    expect(collector.drainSpans().map((span) => [span.name, span.statusCode, span.statusMessage])).toEqual([
      ['SELECT tasks', 0, undefined],
      ['SELECT runs', 2, 'db.operation_failed'],
      ['GET /widgets', 1, undefined],
    ]);
  });

  it('gives a root span a 16-byte trace ID and an 8-byte span ID in lowercase hex', () => {
    const ids = new Set<string>();
    for (let i = 0; i < 64; i++) {
      const { context } = startTelemetrySpan({ name: 'root', kind: 'internal', newRoot: true });
      expect(context.traceId).toMatch(/^[0-9a-f]{32}$/);
      expect(context.spanId).toMatch(/^[0-9a-f]{16}$/);
      ids.add(context.traceId);
    }
    expect(ids.size).toBe(64);
  });

  specTest(
    'continues W3C context, creates a child span, and injects only bounded propagation headers',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'trace-propagation',
      check: 'a-span-continues-the-caller-trace',
    },
    async () => {
      collector = new TelemetryCollector();
      setCollector(collector);
      const ambient = {
        __putnamiTrace: {
          traceId: TRACE_ID,
          spanId: PARENT_SPAN_ID,
          traceFlags: '01',
          tracestate: 'vendor=value',
          baggage: 'tenant=blue',
        } satisfies TelemetryTraceContext,
      };

      await runInContext(ambient, async () => {
        const span = startTelemetrySpan({
          name: 'listWidgets',
          kind: 'client',
          attributes: { 'rpc.system': 'putnami', 'rpc.service': 'catalog.items' },
        });
        const headers = new Headers({ traceparent: 'attacker-controlled' });
        span.inject(headers);

        expect(headers.get('traceparent')).toMatch(new RegExp(`^00-${TRACE_ID}-[0-9a-f]{16}-01$`));
        expect(headers.get('tracestate')).toBe('vendor=value');
        expect(headers.get('baggage')).toBe('tenant=blue');

        await span.run(async () => {
          const current = tryContext<{ __putnamiTrace: TelemetryTraceContext }>();
          expect(current?.__putnamiTrace.traceId).toBe(TRACE_ID);
          expect(current?.__putnamiTrace.spanId).not.toBe(PARENT_SPAN_ID);
        });
        span.finish({ attributes: { 'http.response.status_code': 200 } });
        span.finish({ code: 'must.not.record.twice' });
      });

      const spans = collector.drainSpans();
      expect(spans).toHaveLength(1);
      expect(spans[0]).toMatchObject({
        traceId: TRACE_ID,
        parentSpanId: PARENT_SPAN_ID,
        name: 'listWidgets',
        kind: 3,
        statusCode: 1,
        attributes: {
          'rpc.system': 'putnami',
          'rpc.service': 'catalog.items',
          'http.response.status_code': 200,
        },
      });
    },
  );

  specTest(
    'rejects malformed remote context and never propagates unbounded headers',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'trace-propagation',
      check: 'malformed-or-unbounded-remote-context-is-refused',
    },
    () => {
      collector = new TelemetryCollector();
      setCollector(collector);
      const remoteHeaders = new Headers({
        traceparent: '00-00000000000000000000000000000000-0000000000000000-01',
        tracestate: `vendor=${'x'.repeat(600)}`,
        baggage: `tenant=${'y'.repeat(9000)}`,
      });
      const span = startTelemetrySpan({ name: 'GET /widgets', kind: 'server', remoteHeaders });
      expect(span.context.traceId).not.toBe('00000000000000000000000000000000');
      expect(span.context.tracestate).toBeUndefined();
      expect(span.context.baggage).toBeUndefined();
      span.finish({ code: 'client.remote' });
      expect(collector.drainSpans()[0]).toMatchObject({ kind: 2, statusCode: 2, statusMessage: 'client.remote' });
    },
  );
  specTest(
    'a sequential step writes to the request it runs in and restores its parent',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'request-step-spans',
      check: 'a-step-span-keeps-the-writes-of-its-step',
    },
    async () => {
      collector = new TelemetryCollector();
      setCollector(collector);
      const request: Record<string, unknown> = {};
      const parent = startTelemetrySpan({ name: 'GET /orders', kind: 'server' });
      await runInContext(request, () =>
        parent.within(async () => {
          const step = startTelemetrySpan({ name: 'session load', kind: 'internal' });
          await step.within(async () => {
            const current = tryContext<Record<string, unknown>>() ?? {};
            current['written'] = 'kept';
            const active = current['__putnamiTrace'] as TelemetryTraceContext;
            expect(active.spanId).toBe(step.context.spanId);
          });
          step.finish();
          expect((request['__putnamiTrace'] as TelemetryTraceContext).spanId).toBe(parent.context.spanId);
        }),
      );
      parent.finish();
      expect(request['written']).toBe('kept');
      expect(request['__putnamiTrace']).toBeUndefined();
      const step = collector.drainSpans().find((span) => span.name === 'session load');
      expect(step?.parentSpanId).toBe(parent.context.spanId);
    },
  );
});
