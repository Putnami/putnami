import { afterEach, describe, expect, it } from 'bun:test';
import {
  checkSubResourceSpan,
  type SpanShape,
  setCollector,
  spanShapeOf,
  TelemetryCollector,
} from '@putnami/application';
import { runInContext } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryBackend } from '../src/backend/memory.backend';
import { RemoteBackend, StorageRemoteError } from '../src/backend/remote.backend';
import type { StorageBackend } from '../src/backend/storage.backend';
import { Bucket } from '../src/bucket/bucket.builders';
import { bucketRegistry } from '../src/bucket/bucket.registry';
import { StorageClient } from '../src/client/storage.client';
import { StorageError } from '../src/errors';
import { storageErrorTypeOf, storageSystemOf } from '../src/observability';

const TRACE_ID = '4bf92f3577b34da6a3ce929d0e0e4736';
const PARENT_SPAN_ID = '00f067aa0ba902b7';

function parent(flags = '01') {
  return { __putnamiTrace: { traceId: TRACE_ID, spanId: PARENT_SPAN_ID, traceFlags: flags } };
}

let collector: TelemetryCollector;

function client(name = 'uploads', backend: StorageBackend = new MemoryBackend()): StorageClient {
  collector = new TelemetryCollector();
  setCollector(collector);
  return new StorageClient(Bucket(name), backend);
}

function recorded(): SpanShape[] {
  const spans = collector.drainSpans();
  for (const span of spans) {
    expect(span.traceId).toBe(TRACE_ID);
    expect(span.parentSpanId).toBe(PARENT_SPAN_ID);
  }
  return spans.map((span) => spanShapeOf(span));
}

afterEach(() => {
  bucketRegistry.clear();
  setCollector(undefined);
});

describe('storage operation spans', () => {
  specTest(
    'records a storage span per object operation inside a span',
    {
      feature: 'typescript/object-storage',
      requirement: 'operation-spans',
      check: 'every-object-operation-records-a-storage-span',
    },
    async () => {
      const avatars = client();
      await runInContext(parent(), async () => {
        await avatars.put('avatars/42.png', Buffer.from('hello'));
        const got = await avatars.get('avatars/42.png');
        await got?.body.cancel();
        expect(await avatars.exists('avatars/42.png')).toBe(true);
        await avatars.copy('avatars/42.png', 'avatars/43.png');
        await avatars.list({ prefix: 'avatars/' });
        await avatars.delete('users/42/api_key.txt');
        expect(await avatars.get('missing.png')).toBeNull();
        avatars.url('avatars/42.png');
        await avatars.signedDownloadUrl('avatars/42.png').catch(() => undefined);
      });
      const spans = recorded();
      expect(spans).toEqual([
        {
          name: 'put uploads',
          kind: 3,
          attributes: {
            'putnami.storage.bucket': 'uploads',
            'putnami.storage.object.key': 'avatars/42.png',
            'putnami.storage.object.size': 5,
            'putnami.storage.operation': 'put',
            'putnami.storage.system': 'memory',
          },
        },
        {
          name: 'get uploads',
          kind: 3,
          attributes: {
            'putnami.storage.bucket': 'uploads',
            'putnami.storage.object.key': 'avatars/42.png',
            'putnami.storage.object.size': 5,
            'putnami.storage.operation': 'get',
            'putnami.storage.system': 'memory',
          },
        },
        {
          name: 'exists uploads',
          kind: 3,
          attributes: {
            'putnami.storage.bucket': 'uploads',
            'putnami.storage.object.key': 'avatars/42.png',
            'putnami.storage.operation': 'exists',
            'putnami.storage.system': 'memory',
          },
        },
        {
          name: 'copy uploads',
          kind: 3,
          attributes: {
            'putnami.storage.bucket': 'uploads',
            'putnami.storage.object.key': 'avatars/43.png',
            'putnami.storage.operation': 'copy',
            'putnami.storage.system': 'memory',
          },
        },
        {
          name: 'list uploads',
          kind: 3,
          attributes: {
            'putnami.storage.bucket': 'uploads',
            'putnami.storage.operation': 'list',
            'putnami.storage.system': 'memory',
          },
        },
        {
          // A key holding a credential marker is never recorded.
          name: 'delete uploads',
          kind: 3,
          attributes: {
            'putnami.storage.bucket': 'uploads',
            'putnami.storage.operation': 'delete',
            'putnami.storage.system': 'memory',
          },
        },
        {
          // A get that finds no object records not_found, as the shared fixture's case does.
          name: 'get uploads',
          kind: 3,
          attributes: {
            'error.type': 'not_found',
            'putnami.storage.bucket': 'uploads',
            'putnami.storage.object.key': 'missing.png',
            'putnami.storage.operation': 'get',
            'putnami.storage.system': 'memory',
          },
          status: { code: 2, message: 'storage.operation_failed' },
        },
      ]);
      for (const span of spans) expect(checkSubResourceSpan(span)).toEqual([]);
    },
  );

  specTest(
    'ends a failed operation with status error and its error type',
    {
      feature: 'typescript/object-storage',
      requirement: 'operation-spans',
      check: 'a-failed-operation-records-its-error-type',
    },
    async () => {
      const avatars = client();
      await runInContext(parent(), async () => {
        await expect(avatars.copy('absent.png', 'b.png')).rejects.toThrow('not found');
      });
      const [span] = recorded();
      expect(span).toEqual({
        name: 'copy uploads',
        kind: 3,
        attributes: {
          'error.type': 'not_found',
          'putnami.storage.bucket': 'uploads',
          'putnami.storage.object.key': 'b.png',
          'putnami.storage.operation': 'copy',
          'putnami.storage.system': 'memory',
        },
        status: { code: 2, message: 'storage.operation_failed' },
      });
      expect(checkSubResourceSpan(span as SpanShape)).toEqual([]);
      expect(JSON.stringify(span)).not.toContain('absent.png');
    },
  );

  specTest(
    'records nothing outside a span or in an unsampled trace',
    {
      feature: 'typescript/object-storage',
      requirement: 'operation-spans',
      check: 'an-operation-outside-a-span-records-nothing',
    },
    async () => {
      const avatars = client();
      await avatars.put('a.txt', Buffer.from('a'));
      await runInContext(parent('00'), () => avatars.get('a.txt'));
      expect(collector.drainSpans()).toEqual([]);
    },
  );

  specTest(
    'sends a remote object request with the storage span context and no span of its own',
    {
      feature: 'typescript/object-storage',
      requirement: 'operation-spans',
      check: 'a-remote-object-request-records-no-http-span',
    },
    async () => {
      const originalFetch = globalThis.fetch;
      const sent: Headers[] = [];
      globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
        sent.push(new Request(input, init).headers);
        return new Response(null, { status: 204 });
      }) as typeof fetch;
      try {
        const remote = client('private', new RemoteBackend({ endpoint: 'https://storage.example.com' }));
        await runInContext(parent(), () => remote.delete('users/42/api_key.txt'));
      } finally {
        globalThis.fetch = originalFetch;
      }
      const spans = collector.drainSpans();
      expect(spans.map((span) => span.name)).toEqual(['delete private']);
      expect(JSON.stringify(spans)).not.toContain('api_key');
      const traceparent = `00-${TRACE_ID}-${spans[0]?.spanId}-01`;
      expect(sent[0]?.get('traceparent')).toBe(traceparent);
      expect(sent[0]?.get('x-putnami-traceparent')).toBe(traceparent);
    },
  );

  it('names the system of a backend and the error type of a failure', () => {
    expect(storageSystemOf(new MemoryBackend())).toBe('memory');
    expect(storageSystemOf({} as StorageBackend)).toBe('other');
    expect(storageErrorTypeOf(new StorageError('x', 'NOT_FOUND'))).toBe('not_found');
    expect(storageErrorTypeOf(new StorageError('x', 'TIMEOUT'))).toBe('timeout');
    expect(storageErrorTypeOf(new StorageError('x', 'PATH_TRAVERSAL'))).toBe('_OTHER');
    expect(storageErrorTypeOf(new StorageRemoteError('get', 404, ''))).toBe('not_found');
    expect(storageErrorTypeOf(new StorageRemoteError('put', 403, ''))).toBe('permission_denied');
    expect(storageErrorTypeOf(new StorageRemoteError('put', 412, ''))).toBe('already_exists');
    expect(storageErrorTypeOf(new StorageRemoteError('put', 504, ''))).toBe('timeout');
    expect(storageErrorTypeOf(new StorageRemoteError('put', 500, ''))).toBe('_OTHER');
    expect(storageErrorTypeOf({ code: 'NoSuchKey' })).toBe('not_found');
    expect(storageErrorTypeOf({ code: 'AccessDenied' })).toBe('permission_denied');
    expect(storageErrorTypeOf(new TypeError('fetch failed'))).toBe('connection');
    expect(storageErrorTypeOf(new Error('boom'))).toBe('_OTHER');
  });
});
