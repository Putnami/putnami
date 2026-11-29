import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { ClientRequestError } from '../../src/runtime/errors';
import { HttpTransport, MAX_SPECULATIVE_JSON_BYTES } from '../../src/runtime/http-transport';

const feature = 'typescript/service-clients';
const requirement = 'declared-error-statuses';
const PROBLEM = { 'Content-Type': 'application/problem+json' };

let server: ReturnType<typeof Bun.serve>;
let baseUrl: string;

beforeAll(() => {
  server = Bun.serve({
    port: 0,
    fetch(req) {
      const path = new URL(req.url).pathname;
      if (path === '/large') {
        // Spaced out and over the speculative cap: only a JSON read compacts it.
        const padding = 'x'.repeat(MAX_SPECULATIVE_JSON_BYTES);
        return new Response(`{ "type": "about:blank", "title": "Conflict", "status": 409, "padding": "${padding}" }`, {
          status: 409,
          headers: PROBLEM,
        });
      }
      if (path === '/malformed') return new Response('{ "type": ', { status: 422, headers: PROBLEM });
      return new Response('{ "type": "about:blank", "title": "Conflict", "status": 409 }', {
        status: 409,
        headers: PROBLEM,
      });
    },
  });
  baseUrl = `http://localhost:${server.port}`;
});

afterAll(() => {
  server.stop(true);
});

async function failure(path: string): Promise<ClientRequestError> {
  const transport = new HttpTransport(baseUrl, 'accounts');
  const error = await transport.execute({ method: 'GET', path, headers: new Headers() }).catch((caught) => caught);
  expect(error).toBeInstanceOf(ClientRequestError);
  return error as ClientRequestError;
}

describe('HttpTransport: problem details errors', () => {
  specTest(
    'a problem+json error body is read as JSON whatever its size',
    { feature, requirement, check: 'the-generated-guard-narrows-an-error-by-status' },
    async () => {
      const small = await failure('/small');
      expect(small.status).toBe(409);
      expect(small.responseBody).toEqual({ type: 'about:blank', title: 'Conflict', status: 409 });

      // Read as JSON, the oversized body is re-serialized compactly before it is truncated.
      const large = await failure('/large');
      expect(large.status).toBe(409);
      expect(String(large.responseBody).startsWith('{"type":"about:blank","title":"Conflict"')).toBe(true);
    },
  );

  specTest(
    'a malformed problem+json body still throws the status error with its text',
    { feature, requirement, check: 'an-unread-body-fails-the-guard' },
    async () => {
      const malformed = await failure('/malformed');
      expect(malformed.status).toBe(422);
      expect(malformed.responseBody).toBe('{ "type": ');
    },
  );
});
