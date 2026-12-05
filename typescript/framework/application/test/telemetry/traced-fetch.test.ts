import { afterEach, describe, expect, it } from 'bun:test';
import { registerTelemetryTokenSource, runInContext } from '@putnami/runtime';
import { resetTelemetryTokenSourceForTest } from '@putnami/runtime/testing';
import { specTest } from '@putnami/runtime/spectest';
import { activeTelemetryContext, type TelemetryTraceContext } from '../../src/telemetry/client-telemetry';
import { checkSubResourceSpan, spanShapeOf } from '../../src/telemetry/span-conventions';
import { traceSubResource, tracedFetch } from '../../src/telemetry/sub-resource-span';
import { TelemetryCollector, type TelemetrySpanRecord } from '../../src/telemetry/telemetry.collector';
import { LOG_BATCH_SIZE, OtlpLogSink } from '../../src/telemetry/otlp-log.sink';
import { postOtlp } from '../../src/telemetry/telemetry.sender';
import { clearCollector, setCollector } from '../../src/telemetry/telemetry.utils';

const TRACE_ID = '4bf92f3577b34da6a3ce929d0e0e4736';
const PARENT_SPAN_ID = '00f067aa0ba902b7';
const TRACEPARENT = /^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$/;

function parent(flags = '01'): { __putnamiTrace: TelemetryTraceContext } {
  return { __putnamiTrace: { traceId: TRACE_ID, spanId: PARENT_SPAN_ID, traceFlags: flags } };
}

interface Sent {
  url: string;
  method: string;
  headers: Headers;
}

describe('tracedFetch', () => {
  const originalFetch = globalThis.fetch;
  let collector: TelemetryCollector;
  let sent: Sent[];

  function stub(answer: (url: string) => Response | Promise<Response>): void {
    sent = [];
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      const request = new Request(input, init);
      sent.push({ url: request.url, method: request.method, headers: request.headers });
      return answer(request.url);
    }) as typeof fetch;
  }

  function spans(): TelemetrySpanRecord[] {
    return collector.drainSpans();
  }

  afterEach(() => {
    globalThis.fetch = originalFetch;
    clearCollector(collector);
  });

  function setup(): void {
    collector = new TelemetryCollector();
    setCollector(collector);
  }

  specTest(
    'records a request as the convention span, the child of the active span',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'outbound-http-spans',
      check: 'a-traced-fetch-records-the-convention-span',
    },
    async () => {
      setup();
      stub(() => new Response('ok', { status: 200 }));
      const response = await runInContext(parent(), () =>
        tracedFetch('https://bot:hunter2@API.example.com:8443/v1/rates?key=s3cr3t#top', { method: 'post', body: '{}' }),
      );
      expect(await response.text()).toBe('ok');
      const [span, ...rest] = spans();
      expect(rest).toHaveLength(0);
      expect(span?.traceId).toBe(TRACE_ID);
      expect(span?.parentSpanId).toBe(PARENT_SPAN_ID);
      const shape = spanShapeOf(span as TelemetrySpanRecord);
      expect(shape).toEqual({
        name: 'POST api.example.com',
        kind: 3,
        attributes: {
          'http.request.method': 'POST',
          'http.response.status_code': 200,
          'server.address': 'api.example.com',
          'server.port': 8443,
          'url.full': 'https://api.example.com:8443/v1/rates',
        },
      });
      expect(checkSubResourceSpan(shape)).toEqual([]);
    },
  );

  it('reads the URL and method of a Request and of a URL object', async () => {
    setup();
    stub(() => new Response(null, { status: 204 }));
    await runInContext(parent(), async () => {
      await tracedFetch(new Request('https://example.com/a?b=c', { method: 'DELETE' }));
      await tracedFetch(new URL('http://example.com:80/x'));
      await tracedFetch('https://cdn.example.com/a', { method: 'PURGE' });
    });
    const [request, url, purge] = spans().map((span) => spanShapeOf(span));
    expect(request?.name).toBe('DELETE example.com');
    expect(request?.attributes['url.full']).toBe('https://example.com/a');
    expect(url?.name).toBe('GET example.com');
    expect(url?.attributes['url.full']).toBe('http://example.com/x');
    expect(purge?.name).toBe('HTTP cdn.example.com');
    expect(purge?.attributes['http.request.method_original']).toBe('PURGE');
    expect(sent.map((s) => s.method)).toEqual(['DELETE', 'GET', 'PURGE']);
  });

  specTest(
    'sends the span context in both trace headers and keeps the caller headers',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'outbound-http-spans',
      check: 'a-traced-fetch-carries-the-proxy-safe-context',
    },
    async () => {
      setup();
      stub(() => new Response(null, { status: 200 }));
      await runInContext(parent(), () =>
        tracedFetch('https://api.example.com/', { headers: { accept: 'application/json', traceparent: 'forged' } }),
      );
      const [span] = spans();
      const headers = sent[0]?.headers as Headers;
      expect(headers.get('accept')).toBe('application/json');
      const match = TRACEPARENT.exec(headers.get('traceparent') ?? '');
      expect(match?.[1]).toBe(TRACE_ID);
      expect(match?.[2]).toBe(span?.spanId);
      expect(match?.[3]).toBe('01');
      expect(headers.get('x-putnami-traceparent')).toBe(headers.get('traceparent'));

      // A Request's own headers are kept as well.
      await runInContext(parent(), () =>
        tracedFetch(new Request('https://api.example.com/', { headers: { 'x-tenant': 'blue' } })),
      );
      expect(sent[1]?.headers.get('x-tenant')).toBe('blue');
      expect(sent[1]?.headers.get('traceparent')).toMatch(TRACEPARENT);
    },
  );

  specTest(
    'ends with the status error and the error type of a failed request',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'outbound-http-spans',
      check: 'a-failed-traced-fetch-records-its-error-type',
    },
    async () => {
      setup();
      stub((url) => {
        if (url.includes('missing')) return new Response('no', { status: 404 });
        throw new TypeError('fetch failed: connection refused to secret-host');
      });
      await runInContext(parent(), async () => {
        const response = await tracedFetch('https://api.example.com/missing');
        expect(response.status).toBe(404);
        await expect(tracedFetch('https://down.example.com/')).rejects.toThrow('fetch failed');
        const controller = new AbortController();
        controller.abort();
        await expect(tracedFetch('https://down.example.com/', { signal: controller.signal })).rejects.toThrow();
        await expect(
          tracedFetch('https://down.example.com/', {
            signal: AbortSignal.abort(new DOMException('t', 'TimeoutError')),
          }),
        ).rejects.toThrow();
      });
      const shapes = spans().map((span) => spanShapeOf(span));
      expect(shapes.map((s) => [s.attributes['error.type'], s.status])).toEqual([
        ['404', { code: 2, message: 'http.request_failed' }],
        ['connection', { code: 2, message: 'http.request_failed' }],
        ['canceled', { code: 2, message: 'http.request_failed' }],
        ['timeout', { code: 2, message: 'http.request_failed' }],
      ]);
      for (const shape of shapes) {
        expect(checkSubResourceSpan(shape)).toEqual([]);
        expect(JSON.stringify(shape)).not.toContain('secret-host');
      }
    },
  );

  specTest(
    'sends the request unchanged and records nothing outside a span',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'outbound-http-spans',
      check: 'a-traced-fetch-outside-a-span-records-nothing',
    },
    async () => {
      setup();
      stub(() => new Response(null, { status: 200 }));
      await tracedFetch('https://api.example.com/', { headers: { accept: 'text/plain' } });
      await runInContext({}, () => tracedFetch('https://api.example.com/'));
      expect(spans()).toEqual([]);
      expect(sent[0]?.headers.get('traceparent')).toBeNull();
      expect(sent[0]?.headers.get('accept')).toBe('text/plain');
      expect(sent[1]?.headers.get('x-putnami-traceparent')).toBeNull();
    },
  );

  specTest(
    'records nothing in an unsampled trace and sends the unsampled flag',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'outbound-http-spans',
      check: 'an-unsampled-traced-fetch-records-nothing',
    },
    async () => {
      setup();
      stub(() => new Response(null, { status: 500 }));
      let described = 0;
      await runInContext(parent('00'), async () => {
        await tracedFetch('https://api.example.com/');
        await traceSubResource(
          'client',
          async () => 1,
          () => {
            described++;
            throw new Error('never described');
          },
        );
      });
      expect(spans()).toEqual([]);
      expect(described).toBe(0);
      expect(TRACEPARENT.exec(sent[0]?.headers.get('traceparent') ?? '')?.[3]).toBe('00');
    },
  );

  specTest(
    'never traces the requests of the OTLP exporter',
    {
      feature: 'typescript/service-telemetry',
      requirement: 'outbound-http-spans',
      check: 'the-exporter-push-is-never-traced',
    },
    async () => {
      setup();
      const seen: Array<TelemetryTraceContext | undefined> = [];
      // A process that routes every fetch through tracedFetch: the push still
      // finds no span to record a child of.
      const answer = (async () => {
        seen.push(activeTelemetryContext());
        return new Response(null, { status: 200 });
      }) as unknown as typeof fetch;
      globalThis.fetch = ((input: string | URL | Request, init?: RequestInit) =>
        activeTelemetryContext() ? tracedFetchWith(answer, input, init) : answer(input, init)) as typeof fetch;
      const result = await runInContext(parent(), () => postOtlp('https://collector.example.com', '/v1/traces', '{}'));
      expect(result.ok).toBe(true);
      expect(seen).toEqual([undefined]);
      expect(spans()).toEqual([]);
    },
  );

  it('records nothing for a log push a request starts, credential included', async () => {
    setup();
    const urls: string[] = [];
    stub((url) => {
      urls.push(url);
      return url.includes('metadata') ? new Response('token') : new Response(null, { status: 200 });
    });
    // A token source that traces its own call, as a GCP metadata token source does.
    registerTelemetryTokenSource(async () => (await tracedFetch('http://metadata.example.internal/token')).text());
    const sink = new OtlpLogSink({ endpoint: 'https://collector.example.com', flushIntervalMs: 1_000_000 });
    try {
      await runInContext(parent(), async () => {
        for (let i = 0; i < LOG_BATCH_SIZE; i++) {
          sink.write({ level: 'info', message: `m${i}`, timestamp: new Date().toISOString() });
        }
        await sink.flush();
      });
    } finally {
      await sink.close();
      resetTelemetryTokenSourceForTest();
    }
    expect(urls.some((url) => url.includes('metadata'))).toBe(true);
    expect(urls.some((url) => url.endsWith('/v1/logs'))).toBe(true);
    expect(spans()).toEqual([]);
  });

  it('falls back to the platform fetch when the global is tracedFetch itself', async () => {
    setup();
    globalThis.fetch = tracedFetch as typeof fetch;
    const server = Bun.serve({ port: 0, fetch: (request) => new Response(request.headers.get('traceparent') ?? '-') });
    try {
      const body = await runInContext(parent(), async () =>
        (await tracedFetch(`http://127.0.0.1:${server.port}/`)).text(),
      );
      expect(body).toMatch(TRACEPARENT);
      expect(spans()).toHaveLength(1);
    } finally {
      server.stop(true);
    }
  });

  it('keeps the outcome of a call whose description fails', async () => {
    setup();
    const value = await runInContext(parent(), () =>
      traceSubResource(
        'producer',
        async () => 'sent',
        () => {
          throw new Error('bad shape');
        },
      ),
    );
    expect(value).toBe('sent');
    expect(spans()).toEqual([]);
  });
});

/** A traced wrapper around another fetch, as an app might install one. */
function tracedFetchWith(send: typeof fetch, input: string | URL | Request, init?: RequestInit): Promise<Response> {
  return traceSubResource(
    'client',
    () => send(input, init),
    () => ({ name: 'GET', kind: 3, attributes: { 'http.request.method': 'GET' } }),
  );
}
