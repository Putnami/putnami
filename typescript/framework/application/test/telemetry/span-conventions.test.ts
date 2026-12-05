import { describe, expect, it } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  CREDENTIAL_MARKERS,
  checkSubResourceSpan,
  HTTP_CLIENT_FAILURE_MESSAGE,
  HTTP_CLIENT_KNOWN_METHODS,
  HTTP_METHOD_OTHER,
  type HttpClientRequest,
  httpClientSpan,
  MAX_ATTRIBUTE_LENGTH,
  MAX_OBJECT_KEY_LENGTH,
  MAX_URL_FULL_LENGTH,
  MESSAGING_OPERATION_PUBLISH,
  MESSAGING_OPERATION_TYPE_SEND,
  messagingSystemOf,
  PUBLISH_FAILURE_MESSAGE,
  PUBLISH_SPAN_NAME_PREFIX,
  type PublishSpanOperation,
  publishSpan,
  redactUrl,
  SPAN_KIND_CLIENT,
  SPAN_KIND_PRODUCER,
  SPAN_STATUS_ERROR,
  STORAGE_ERROR_TYPES,
  STORAGE_FAILURE_MESSAGE,
  STORAGE_OPERATIONS,
  STORAGE_SYSTEMS,
  type SpanShape,
  type SpanViolation,
  type StorageSpanOperation,
  spanShapeOf,
  storageObjectKey,
  storageSpan,
  subResourceSpanFamily,
  TRANSPORT_ERROR_TYPES,
  TRUNCATION_MARKER,
  transportErrorTypeOf,
  truncateCodePoints,
} from '../../src/telemetry/span-conventions';

const FIXTURES = join(import.meta.dir, '../../../../../protocols/telemetry/fixtures/conventions');

function fixture<T>(name: string): T {
  return JSON.parse(readFileSync(join(FIXTURES, name), 'utf8')) as T;
}

interface Invalid {
  name: string;
  span: SpanShape;
  violations: SpanViolation[];
}

interface Family<Op> {
  kind: number;
  failureMessage: string;
  attributes: { required: string[]; optional: string[] };
  cases: Array<{ name: string; span: SpanShape } & Op>;
  invalid: Invalid[];
}

const http = fixture<
  Family<{ request: HttpClientRequest }> & {
    knownMethods: string[];
    otherMethod: string;
    otherMethodNamePrefix: string;
    errorStatusFrom: number;
    propagation: { headers: string[] };
    maxURLFullLength: number;
    urls: Array<{ name: string; url: string; redacted: string }>;
  }
>('http-client-spans.json');
const storage = fixture<
  Family<{ operation: StorageSpanOperation }> & {
    operations: string[];
    systems: string[];
    errorTypes: string[];
    credentialMarkers: string[];
    maxObjectKeyLength: number;
    keys: Array<{ name: string; key: string; recorded: string | null }>;
  }
>('storage-spans.json');
const publish = fixture<
  Family<{ operation: PublishSpanOperation }> & {
    namePrefix: string;
    operation: string;
    operationType: string;
    systems: Record<string, string>;
  }
>('publish-spans.json');
const shared = fixture<{
  maxAttributeLength: number;
  truncationMarker: string;
  transportErrorTypes: string[];
  errorStatusCode: number;
  invalid: Invalid[];
}>('sub-resource-spans.json');

describe('sub-resource span conventions', () => {
  it('keeps the shared values equal to the fixtures', () => {
    expect(shared.maxAttributeLength).toBe(MAX_ATTRIBUTE_LENGTH);
    expect(shared.truncationMarker).toBe(TRUNCATION_MARKER);
    expect(shared.transportErrorTypes).toEqual([...TRANSPORT_ERROR_TYPES]);
    expect(shared.errorStatusCode).toBe(SPAN_STATUS_ERROR);

    expect(http.kind).toBe(SPAN_KIND_CLIENT);
    expect(http.knownMethods).toEqual([...HTTP_CLIENT_KNOWN_METHODS]);
    expect(http.otherMethod).toBe(HTTP_METHOD_OTHER);
    expect(http.otherMethodNamePrefix).toBe('HTTP');
    expect(http.errorStatusFrom).toBe(400);
    expect(http.failureMessage).toBe(HTTP_CLIENT_FAILURE_MESSAGE);
    expect(http.maxURLFullLength).toBe(MAX_URL_FULL_LENGTH);
    expect(http.propagation.headers).toEqual(['traceparent', 'x-putnami-traceparent']);

    expect(storage.kind).toBe(SPAN_KIND_CLIENT);
    expect(storage.operations).toEqual([...STORAGE_OPERATIONS]);
    expect(storage.systems).toEqual([...STORAGE_SYSTEMS]);
    expect(storage.errorTypes).toEqual([...STORAGE_ERROR_TYPES]);
    expect(storage.credentialMarkers).toEqual([...CREDENTIAL_MARKERS]);
    expect(storage.failureMessage).toBe(STORAGE_FAILURE_MESSAGE);
    expect(storage.maxObjectKeyLength).toBe(MAX_OBJECT_KEY_LENGTH);

    expect(publish.kind).toBe(SPAN_KIND_PRODUCER);
    expect(publish.namePrefix).toBe(PUBLISH_SPAN_NAME_PREFIX);
    expect(publish.operation).toBe(MESSAGING_OPERATION_PUBLISH);
    expect(publish.operationType).toBe(MESSAGING_OPERATION_TYPE_SEND);
    expect(publish.failureMessage).toBe(PUBLISH_FAILURE_MESSAGE);
    for (const [transport, system] of Object.entries(publish.systems)) {
      expect(messagingSystemOf(transport)).toBe(system);
    }
    expect(messagingSystemOf('redis')).toBe('redis');
  });

  specTest(
    'builds every outbound HTTP case of the shared fixture',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'outbound-http-spans-are-shared',
      check: 'the-typescript-runtime-follows-the-outbound-http-fixture',
    },
    () => {
      expect(http.cases.length).toBeGreaterThan(0);
      for (const c of http.cases) {
        const span = httpClientSpan(c.request);
        expect({ name: c.name, span }).toEqual({ name: c.name, span: c.span });
        expect({ name: c.name, violations: checkSubResourceSpan(span) }).toEqual({ name: c.name, violations: [] });
      }
    },
  );

  specTest(
    'builds every storage case of the shared fixture',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'storage-spans-are-shared',
      check: 'the-typescript-runtime-follows-the-storage-fixture',
    },
    () => {
      expect(storage.cases.length).toBeGreaterThan(0);
      for (const c of storage.cases) {
        const span = storageSpan(c.operation);
        expect({ name: c.name, span }).toEqual({ name: c.name, span: c.span });
        expect({ name: c.name, violations: checkSubResourceSpan(span) }).toEqual({ name: c.name, violations: [] });
      }
    },
  );

  specTest(
    'builds every publish case of the shared fixture',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'publish-spans-are-shared',
      check: 'the-typescript-runtime-follows-the-publish-fixture',
    },
    () => {
      expect(publish.cases.length).toBeGreaterThan(0);
      for (const c of publish.cases) {
        const span = publishSpan(c.operation);
        expect({ name: c.name, span }).toEqual({ name: c.name, span: c.span });
        expect({ name: c.name, violations: checkSubResourceSpan(span) }).toEqual({ name: c.name, violations: [] });
      }
    },
  );

  specTest(
    'redacts every URL and object key of the shared fixtures',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'sub-resource-span-attributes-are-redacted',
      check: 'the-typescript-redaction-matches-its-fixtures',
    },
    () => {
      for (const c of http.urls) {
        expect({ name: c.name, redacted: redactUrl(c.url) }).toEqual({ name: c.name, redacted: c.redacted });
      }
      for (const c of storage.keys) {
        expect({ name: c.name, recorded: storageObjectKey(c.key) ?? null }).toEqual({
          name: c.name,
          recorded: c.recorded,
        });
      }
    },
  );

  specTest(
    'refuses every invalid outbound span of the shared fixtures with the rules it breaks',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'an-invalid-sub-resource-span-is-refused',
      check: 'the-typescript-checker-refuses-every-invalid-span',
    },
    () => {
      const invalid = [...http.invalid, ...storage.invalid, ...publish.invalid, ...shared.invalid];
      expect(invalid.length).toBeGreaterThan(0);
      for (const c of invalid) {
        expect({ name: c.name, violations: checkSubResourceSpan(c.span) }).toEqual({
          name: c.name,
          violations: c.violations,
        });
      }
    },
  );

  it('cuts a value to its bound in code points', () => {
    expect(truncateCodePoints('abc', 3)).toBe('abc');
    expect(truncateCodePoints('abcd', 3)).toBe(`ab${TRUNCATION_MARKER}`);
    expect(truncateCodePoints('😀😀😀', 3)).toBe('😀😀😀');
    expect(truncateCodePoints('😀😀😀😀', 3)).toBe(`😀😀${TRUNCATION_MARKER}`);
  });

  it('reads the transport error type of a failure without its text', () => {
    expect(transportErrorTypeOf(new DOMException('late', 'TimeoutError'))).toBe('timeout');
    expect(transportErrorTypeOf(new DOMException('stop', 'AbortError'))).toBe('canceled');
    const aborted = AbortSignal.abort(new DOMException('late', 'TimeoutError'));
    expect(transportErrorTypeOf(new Error('x'), aborted)).toBe('timeout');
    expect(transportErrorTypeOf(new Error('x'), AbortSignal.abort())).toBe('canceled');
    expect(transportErrorTypeOf(new TypeError('fetch failed'))).toBe('connection');
    expect(transportErrorTypeOf(Object.assign(new Error('refused'), { code: 'ECONNREFUSED' }))).toBe('connection');
    expect(transportErrorTypeOf(Object.assign(new Error('slow'), { code: 'ETIMEDOUT' }))).toBe('timeout');
    expect(transportErrorTypeOf(new Error('boom'))).toBe('_OTHER');
    expect(transportErrorTypeOf('boom')).toBe('_OTHER');
  });

  it('names the family of a database span without checking it here', () => {
    const query: SpanShape = {
      name: 'SELECT users',
      kind: SPAN_KIND_CLIENT,
      attributes: { 'db.system.name': 'postgresql' },
    };
    expect(subResourceSpanFamily(query)).toBe('database');
    expect(
      subResourceSpanFamily({ name: 'transaction', kind: 1, attributes: { 'db.system.name': 'postgresql' } }),
    ).toBe('transaction');
    expect(() => checkSubResourceSpan(query)).toThrow('database');
  });

  it('reads the shape of a recorded span', () => {
    const base = {
      traceId: '1'.repeat(32),
      spanId: '2'.repeat(16),
      name: 'GET example.com',
      kind: SPAN_KIND_CLIENT,
      startTimeUnixNano: '1',
      endTimeUnixNano: '2',
      attributes: { 'http.request.method': 'GET' },
    };
    expect(spanShapeOf({ ...base, statusCode: 0 })).toEqual({
      name: 'GET example.com',
      kind: SPAN_KIND_CLIENT,
      attributes: { 'http.request.method': 'GET' },
    });
    expect(spanShapeOf({ ...base, statusCode: 2, statusMessage: 'http.request_failed' }).status).toEqual({
      code: 2,
      message: 'http.request_failed',
    });
    expect(spanShapeOf({ ...base, statusCode: 1 }).status).toEqual({ code: 1 });
  });
});
