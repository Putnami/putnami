import { afterEach, describe, expect, mock } from 'bun:test';
import type { OtlpEventRecord } from '@putnami/application';
import { OtlpRecordExporter } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { toRow } from '../src/server/http/ingest.route';
import { requestTrace, serverPageViewRow } from '../src/server/http/page-view.middleware';
import { visitorHash } from '../src/server/identity/visitor-hash';
import { createPlatformSink, platformForwarding, bothSinks } from '../src/server/platform/sink';
import { RECORD_SCOPE_NAME } from '../src/server/platform/record';
import { sanitizeBatch } from '../src/server/sanitize/sanitizer';
import type { EventRow } from '../src/server/sink/fold';
import { createMetricsSink } from '../src/server/sink/metrics';
import { fakeContext } from './utils/context';
import { createFakeSink } from './utils/fake-sink';
import { TEST_SECRET, testRuntime } from './utils/runtime';

const REQUIREMENT = {
  feature: 'typescript/web-analytics-collection',
  requirement: 'on-putnami-cloud-events-are-forwarded-to-the-platform',
};
const check = (name: string) => ({ ...REQUIREMENT, check: name });

const CLOUD_ENV = {
  PUTNAMI_ANALYTICS_FORWARD: '1',
  PUTNAMI_TELEMETRY_COLLECTOR_URL: 'https://collector.workspace.test',
  OTEL_EXPORTER_OTLP_ENDPOINT: 'https://collector.workspace.test/',
};

const CHROME =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36';
const TRACE = { traceId: '4bf92f3577b34da6a3ce929d0e0e4736', spanId: '00f067aa0ba902b7' };

/** A request from one visitor, with the request span the telemetry middleware attaches. */
function request(path = '/tasks/42', trace: typeof TRACE | null = TRACE) {
  const ctx = fakeContext({
    method: 'GET',
    url: `https://tasks.example.com${path}?utm_source=newsletter&utm_campaign=jane%40example.com`,
    headers: { 'user-agent': CHROME, 'x-forwarded-for': '203.0.113.7', referer: 'https://www.google.com/search?q=x' },
    route: '/tasks/[id]',
    user: { sub: 'user-42' },
  });
  if (trace) {
    (ctx as unknown as Record<string, unknown>)['__putnamiTrace'] = { ...trace, traceFlags: 1 };
  }
  return ctx;
}

/** A fake emitter that keeps what it was given. */
function recording() {
  const records: OtlpEventRecord[] = [];
  return { records, emit: (record: OtlpEventRecord) => records.push(record) };
}

/** A server page view row as the middleware builds it. */
function serverView(rt: ReturnType<typeof testRuntime>, ctx = request()): EventRow {
  const pv = {
    eventId: '0199116c-9000-7a1b-9c2d-3e4f5a6b7c01',
    startedAt: rt.now().getTime() - 12,
    route: '/tasks/[id]',
    bootstrap: {},
  };
  return serverPageViewRow(
    ctx,
    rt,
    pv as unknown as Parameters<typeof serverPageViewRow>[2],
    { status: 200 } as unknown as Parameters<typeof serverPageViewRow>[3],
    { visitorId: 'cookie-visitor-id-12345', visitorKind: 'cookie' },
    CHROME,
  );
}

/** Client rows of one batch, received at `receivedAt`. */
function clientRows(rt: ReturnType<typeof testRuntime>, batch: unknown, receivedAt: Date): EventRow[] {
  const result = sanitizeBatch(batch, new Set(['signup_click']));
  const ctx = request('/_putnami/analytics/events', null);
  return result.events.map((event) =>
    toRow(event, {
      ctx,
      rt,
      identity: { visitorId: '__none__', visitorKind: 'daily' },
      ua: CHROME,
      receivedAt,
      sentAt: result.sentAt,
    }),
  );
}

/** The daily hash of the test visitor, keyed on the day of `iso`. */
const hashOn = (iso: string) => {
  const rt = testRuntime({ sink: createFakeSink().sink });
  const clientIp = rt.clientIp(request());
  return visitorHash({ secret: TEST_SECRET, ts: new Date(iso), app: 'demo', clientIp, uaFamily: 'chrome/macos' });
};

describe('platform forwarding: when it happens', () => {
  specTest(
    'needs the runtime flag and an exporter endpoint on the platform collector',
    check('forwarding-needs-the-runtime-flag-and-the-platform-collector'),
    () => {
      expect(platformForwarding(true, CLOUD_ENV)).toBe('forward');
      expect(platformForwarding(true, { ...CLOUD_ENV, PUTNAMI_ANALYTICS_FORWARD: undefined })).toBe('off');
      expect(platformForwarding(true, { ...CLOUD_ENV, PUTNAMI_ANALYTICS_FORWARD: '0' })).toBe('off');
      expect(platformForwarding(true, { ...CLOUD_ENV, PUTNAMI_TELEMETRY_COLLECTOR_URL: '' })).toBe('off');
      expect(platformForwarding(true, { ...CLOUD_ENV, PUTNAMI_TELEMETRY_COLLECTOR_URL: 'not a url' })).toBe('off');
      expect(platformForwarding(true, { ...CLOUD_ENV, OTEL_EXPORTER_OTLP_ENDPOINT: undefined })).toBe('elsewhere');
      const sameOrigin = { ...CLOUD_ENV, OTEL_EXPORTER_OTLP_ENDPOINT: 'https://COLLECTOR.workspace.test:443/v1' };
      expect(platformForwarding(true, sameOrigin)).toBe('forward');
    },
  );

  specTest(
    'never forwards to a collector the workload chose itself',
    check('forwarding-needs-the-runtime-flag-and-the-platform-collector'),
    () => {
      const vendor = { ...CLOUD_ENV, OTEL_EXPORTER_OTLP_ENDPOINT: 'https://otlp.vendor.example' };
      expect(platformForwarding(true, vendor)).toBe('elsewhere');
      const plainHttp = { ...CLOUD_ENV, OTEL_EXPORTER_OTLP_ENDPOINT: 'http://collector.workspace.test' };
      expect(platformForwarding(true, plainHttp)).toBe('elsewhere');
    },
  );

  specTest(
    'is off with platform: false whatever the environment says',
    check('platform-false-turns-forwarding-off'),
    () => {
      expect(platformForwarding(false, CLOUD_ENV)).toBe('off');
    },
  );

  specTest(
    'derives no day hash and no trace on a runtime that does not forward',
    check('platform-false-turns-forwarding-off'),
    () => {
      const rt = testRuntime({ sink: createFakeSink().sink, keepsVisitors: false });
      const row = serverView(rt);
      expect(row.dayVisitor).toBeUndefined();
      expect(row.trace).toBeUndefined();
      const emitter = recording();
      createPlatformSink(emitter).write([row]);
      expect(emitter.records).toEqual([]);
    },
  );
});

describe('platform forwarding: what is sent', () => {
  specTest(
    'forwards each accepted event once, as the protocol record, beside the metrics',
    check('each-accepted-event-is-forwarded-once-as-the-record'),
    async () => {
      const rt = testRuntime({ sink: createFakeSink().sink, keepsVisitors: false, forwards: true });
      const emitter = recording();
      const metrics = createMetricsSink({ config: rt.config, isServerPageView: () => false, now: rt.now });
      const sink = bothSinks(metrics, createPlatformSink(emitter));
      const rows = [serverView(rt)];

      await sink.write(rows);

      expect(emitter.records).toHaveLength(1);
      const [record] = emitter.records;
      expect(record.eventName).toBe('putnami.analytics.event');
      expect(record.attributes['analytics.event_id']).toBe(rows[0].eventId);
      expect(record.attributes['analytics.route']).toBe('/tasks/[id]');
      expect(record.attributes['analytics.referrer_host']).toBe('google.com');
      expect(record.attributes['analytics.utm_campaign']).toBe('other');
      expect(JSON.stringify(record)).not.toContain('user-42');
      expect(JSON.stringify(record)).not.toContain('203.0.113.7');
      expect(JSON.stringify(record)).not.toContain('jane');
    },
  );

  specTest(
    'sends the hash of each event’s own day, never the row’s visitor id',
    check('the-visitor-is-the-hash-of-the-event-day'),
    () => {
      const rt = testRuntime({ sink: createFakeSink().sink, keepsVisitors: false, forwards: true });
      const server = serverView(rt);
      expect(server.dayVisitor).toBe(hashOn('2026-09-02T10:00:00.000Z'));

      // Queued at 23:59 on Sept 1 and sent after midnight: the event's day is
      // Sept 1, and so is the key of its hash, not the day it was received.
      const late = clientRows(
        rt,
        {
          protocolVersion: 1,
          sentAt: '2026-09-02T00:00:30.000Z',
          events: [
            {
              eventId: '0199116c-9100-7a1b-ac2d-3e4f5a6b7c02',
              name: 'action',
              clientTs: '2026-09-01T23:59:00.000Z',
              seq: 2,
              sessionId: '0199116c-8e00-7a1b-8c2d-3e4f5a6b7c00',
              action: 'signup_click',
            },
          ],
        },
        new Date('2026-09-02T00:00:31.000Z'),
      );
      expect(late[0].day).toBe('2026-09-01');
      expect(late[0].dayVisitor).toBe(hashOn('2026-09-01T12:00:00.000Z'));
      expect(late[0].dayVisitor).not.toBe(hashOn('2026-09-02T12:00:00.000Z'));

      const emitter = recording();
      createPlatformSink(emitter).write([server, ...late]);
      expect(emitter.records.map((r) => r.attributes['analytics.visitor'])).toEqual([
        server.dayVisitor as string,
        late[0].dayVisitor as string,
      ]);
      expect(emitter.records.map((r) => r.attributes['analytics.day'])).toEqual(['2026-09-02', '2026-09-01']);
      expect(JSON.stringify(emitter.records)).not.toContain('cookie-visitor-id-12345');
    },
  );

  specTest(
    'keeps the request trace on a server page view only',
    check('only-a-server-page-view-carries-its-trace'),
    () => {
      const rt = testRuntime({ sink: createFakeSink().sink, keepsVisitors: false, forwards: true });
      const server = serverView(rt);
      expect(server.trace).toEqual(TRACE);
      expect(requestTrace(request('/x', null))).toBeUndefined();

      const client = clientRows(
        rt,
        {
          protocolVersion: 1,
          sentAt: '2026-09-02T09:59:59.000Z',
          events: [
            {
              eventId: '0199116c-9000-7a1b-9c2d-3e4f5a6b7c01',
              name: 'page_view',
              clientTs: '2026-09-02T09:59:58.000Z',
              seq: 1,
              sessionId: '0199116c-8e00-7a1b-8c2d-3e4f5a6b7c00',
              engagementMs: 900,
              page: { path: '/tasks/42' },
            },
          ],
        },
        new Date('2026-09-02T10:00:00.000Z'),
      );
      const emitter = recording();
      createPlatformSink(emitter).write([server, { ...client[0], trace: TRACE }]);
      expect(emitter.records[0].traceId).toBe(TRACE.traceId);
      expect(emitter.records[0].spanId).toBe(TRACE.spanId);
      expect(emitter.records[1].traceId).toBeUndefined();
      expect(emitter.records[1].attributes['analytics.engagement_ms']).toBe(900);
    },
  );

  specTest('sends every string well formed', check('strings-are-sent-well-formed'), () => {
    const rt = testRuntime({ sink: createFakeSink().sink, keepsVisitors: false, forwards: true });
    const row: EventRow = {
      ...serverView(rt),
      utmTerm: JSON.parse('"spring\\ud800"') as string,
      appVersion: '1.0\udc00',
    };
    const emitter = recording();
    createPlatformSink(emitter).write([row]);
    for (const value of Object.values(emitter.records[0].attributes)) {
      if (typeof value === 'string') {
        expect(value.isWellFormed()).toBe(true);
      }
    }
    expect(emitter.records[0].attributes['analytics.utm_term']).toBe('spring�');
  });
});

describe('platform forwarding: never in the response path', () => {
  const originalFetch = globalThis.fetch;
  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  specTest(
    'a write hands records to the exporter queue and touches no network',
    check('forwarding-never-delays-a-response'),
    async () => {
      const fetched = mock(() => Promise.resolve(new Response(null, { status: 200 })));
      globalThis.fetch = fetched as unknown as typeof fetch;
      const exporter = new OtlpRecordExporter({
        endpoint: 'https://collector.workspace.test',
        scopeName: RECORD_SCOPE_NAME,
      });
      const rt = testRuntime({ sink: createFakeSink().sink, keepsVisitors: false, forwards: true });

      await createPlatformSink(exporter).write([serverView(rt)]);

      expect(exporter.pending).toBe(1);
      expect(fetched).not.toHaveBeenCalled();
      await exporter.close();
      expect(fetched).toHaveBeenCalledTimes(1);
    },
  );
});
