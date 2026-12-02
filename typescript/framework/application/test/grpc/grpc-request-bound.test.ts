import { describe, expect, it } from 'bun:test';
import { HttpException } from '@putnami/runtime';
import { MAX_GRPC_MESSAGE_BYTES, mapErrorToGrpcStatus } from '../../src/grpc/grpc-protocol';
import { parseRequestBody } from '../../src/grpc/grpc-request';
import { buildHttpContext } from '../../src/http/http-context.builder';

/** `body` as a stream, which carries no `Content-Length`. */
function streamed(body: string): ReadableStream<Uint8Array> {
  const bytes = new TextEncoder().encode(body);
  return new ReadableStream({
    start(controller) {
      for (let i = 0; i < bytes.length; i += 64 * 1024) controller.enqueue(bytes.slice(i, i + 64 * 1024));
      controller.close();
    },
  });
}

/** A Connect JSON unary call, as a gRPC route serves it: with no server body limit of its own. */
function call(body: string, chunked: boolean) {
  const req = new Request('http://localhost/pkg.Service/Method', {
    method: 'POST',
    headers: chunked
      ? { 'Content-Type': 'application/json' }
      : { 'Content-Type': 'application/json', 'Content-Length': String(new TextEncoder().encode(body).length) },
    body: chunked ? streamed(body) : body,
    duplex: 'half',
  } as RequestInit);
  return buildHttpContext({ req, maxBodySizeBytes: 0 });
}

async function refusal(promise: Promise<unknown>): Promise<unknown> {
  try {
    await promise;
  } catch (error) {
    return error;
  }
  return undefined;
}

describe('Connect JSON unary request bound', () => {
  for (const chunked of [false, true]) {
    const how = chunked ? 'without a Content-Length' : 'with a Content-Length';

    it(`refuses a JSON message over MAX_GRPC_MESSAGE_BYTES ${how} as resource_exhausted`, async () => {
      const body = JSON.stringify({ name: 'x'.repeat(MAX_GRPC_MESSAGE_BYTES + 1) });
      const thrown = await refusal(parseRequestBody(call(body, chunked), false, undefined, {}));
      expect(thrown).toBeInstanceOf(HttpException);
      expect((thrown as HttpException).getStatus()).toBe(413);
      expect(mapErrorToGrpcStatus(thrown).code).toBe('resource_exhausted');
    });

    it(`reads a JSON message within the bound ${how}`, async () => {
      const body = JSON.stringify({ name: 'x'.repeat(2 * 1024 * 1024) });
      const parsed = await parseRequestBody(call(body, chunked), false, undefined, {});
      expect((parsed as { name: string }).name.length).toBe(2 * 1024 * 1024);
    });
  }

  it('answers malformed JSON as invalid_argument', async () => {
    const thrown = await refusal(parseRequestBody(call('not-json', false), false, undefined, {}));
    expect(thrown).toBeInstanceOf(HttpException);
    expect((thrown as HttpException).getStatus()).toBe(400);
    expect(mapErrorToGrpcStatus(thrown).code).toBe('invalid_argument');
  });

  it('reads an empty JSON body as an empty message', async () => {
    expect(await parseRequestBody(call('', false), false, undefined, {})).toEqual({});
  });
});
