import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import {
  checkSubResourceSpan,
  type SpanShape,
  setCollector,
  spanShapeOf,
  TelemetryCollector,
  type TelemetrySpanRecord,
} from '@putnami/application';
import { runInContext, Uuid } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { clearTransport, getPublisher, setTransport } from '../../src/publisher/publisher';
import { topic } from '../../src/topic/topic';
import { RoutingTransport } from '../../src/transport/routing-transport';
import type { Envelope, Transport } from '../../src/transport/transport';

const Orders = topic('spans.orders.created', { id: Uuid });
const ORDER = { id: '018f2b6e-6a8e-7c3a-9b1d-3f5e2a7c9d10' };
const TRACE_ID = '4bf92f3577b34da6a3ce929d0e0e4736';
const PARENT_SPAN_ID = '00f067aa0ba902b7';
const TRACEPARENT = /^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$/;

function parent(flags = '01') {
  return { __putnamiTrace: { traceId: TRACE_ID, spanId: PARENT_SPAN_ID, traceFlags: flags } };
}

function transport(system: string | undefined, fail?: unknown): Transport & { published: Envelope[] } {
  const published: Envelope[] = [];
  return {
    published,
    async publish(_topic, envelope) {
      if (fail) throw fail;
      published.push(structuredClone(envelope));
    },
    async subscribe() {},
    async start() {},
    async stop() {},
    ...(system ? { messagingSystem: () => system } : {}),
  };
}

describe('publish spans', () => {
  let collector: TelemetryCollector;

  beforeEach(() => {
    clearTransport();
    collector = new TelemetryCollector();
    setCollector(collector);
  });

  afterEach(() => {
    clearTransport();
    setCollector(undefined);
  });

  function recorded(): TelemetrySpanRecord[] {
    return collector.drainSpans();
  }

  specTest(
    'records a producer span, the child of the active span',
    {
      feature: 'typescript/event-messaging',
      requirement: 'publish-spans',
      check: 'a-publish-records-a-producer-span',
    },
    async () => {
      const sent = transport('gcp_pubsub');
      setTransport(sent);
      await runInContext(parent(), () => getPublisher(Orders)(ORDER));
      const [span, ...rest] = recorded();
      expect(rest).toHaveLength(0);
      expect(span?.traceId).toBe(TRACE_ID);
      expect(span?.parentSpanId).toBe(PARENT_SPAN_ID);
      const shape = spanShapeOf(span as TelemetrySpanRecord);
      expect(shape).toEqual({
        name: 'publish spans.orders.created',
        kind: 4,
        attributes: {
          'messaging.destination.name': 'spans.orders.created',
          'messaging.message.id': sent.published[0]?.id as string,
          'messaging.operation.name': 'publish',
          'messaging.operation.type': 'send',
          'messaging.system': 'gcp_pubsub',
        },
      });
      expect(checkSubResourceSpan(shape)).toEqual([]);
    },
  );

  specTest(
    'writes the publish span into the traceparent the event carries',
    {
      feature: 'typescript/event-messaging',
      requirement: 'publish-spans',
      check: 'the-event-traceparent-names-the-publish-span',
    },
    async () => {
      const sent = transport(undefined);
      setTransport(sent);
      await runInContext(parent(), () => getPublisher(Orders)(ORDER));
      const [span] = recorded();
      const match = TRACEPARENT.exec(sent.published[0]?.attributes?.['traceparent'] ?? '');
      expect(match?.[1]).toBe(TRACE_ID);
      expect(match?.[2]).toBe(span?.spanId);
      expect(match?.[2]).not.toBe(PARENT_SPAN_ID);
      expect(match?.[3]).toBe('01');
      // A transport with no system leaves the span without one.
      expect(spanShapeOf(span as TelemetrySpanRecord).attributes['messaging.system']).toBeUndefined();
    },
  );

  specTest(
    'ends a failed publish with status error and a transport error type',
    {
      feature: 'typescript/event-messaging',
      requirement: 'publish-spans',
      check: 'a-failed-publish-records-its-error-type',
    },
    async () => {
      setTransport(transport('putnami_eventserver', new DOMException('broker at 10.0.0.3 too slow', 'TimeoutError')));
      await expect(runInContext(parent(), () => getPublisher(Orders)(ORDER))).rejects.toThrow('too slow');
      const shape = spanShapeOf(recorded()[0] as TelemetrySpanRecord);
      expect(shape).toEqual({
        name: 'publish spans.orders.created',
        kind: 4,
        attributes: {
          'error.type': 'timeout',
          'messaging.destination.name': 'spans.orders.created',
          'messaging.operation.name': 'publish',
          'messaging.operation.type': 'send',
          'messaging.system': 'putnami_eventserver',
        },
        status: { code: 2, message: 'events.publish_failed' },
      } satisfies SpanShape);
      expect(checkSubResourceSpan(shape)).toEqual([]);
      expect(JSON.stringify(shape)).not.toContain('10.0.0.3');
    },
  );

  specTest(
    'records nothing outside a span, nor in an unsampled trace',
    {
      feature: 'typescript/event-messaging',
      requirement: 'publish-spans',
      check: 'a-publish-outside-a-span-records-nothing',
    },
    async () => {
      const sent = transport('gcp_pubsub');
      setTransport(sent);
      await getPublisher(Orders)(ORDER);
      expect(sent.published[0]?.attributes?.['traceparent']).toBeUndefined();
      await runInContext(parent('00'), () => getPublisher(Orders)(ORDER));
      expect(recorded()).toEqual([]);
      expect(TRACEPARENT.exec(sent.published[1]?.attributes?.['traceparent'] ?? '')?.[3]).toBe('00');
    },
  );

  it('names the system a routing transport shares, and none when its routes differ', () => {
    const routing = new RoutingTransport({
      transports: { pubsub: transport('gcp_pubsub'), redis: transport('redis'), other: transport('gcp_pubsub') },
      routes: [
        { match: 'spans.*', transport: ['pubsub', 'other'] },
        { match: 'mixed.*', transport: ['pubsub', 'redis'] },
      ],
    } as unknown as ConstructorParameters<typeof RoutingTransport>[0]);
    expect(routing.messagingSystem('spans.orders')).toBe('gcp_pubsub');
    expect(routing.messagingSystem('mixed.orders')).toBeUndefined();
  });
});
