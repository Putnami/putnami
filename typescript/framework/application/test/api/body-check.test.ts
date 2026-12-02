import { describe, expect, it } from 'bun:test';
import { Optional } from '@putnami/runtime';
import { applyInputValidation } from '../../src/api/route/validation';
import { buildHttpContext } from '../../src/http/http-context.builder';
import type { HttpRequestContextInternal } from '../../src/http/http-context.type';

const TaskInput = { title: String, done: Optional(Boolean) };

function jsonRequest(body: string): Request {
  return new Request('http://localhost/tasks', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body,
  });
}

function context(req: Request, maxBodySizeBytes: number): HttpRequestContextInternal {
  return buildHttpContext<HttpRequestContextInternal>({ req, url: req.url, method: 'POST', maxBodySizeBytes });
}

/** The microtask turns `work` takes to settle. */
async function turns(work: () => Promise<unknown>): Promise<number> {
  let settled = false;
  work().then(
    () => {
      settled = true;
    },
    () => {
      settled = true;
    },
  );
  let count = 0;
  while (!settled) {
    await null;
    count++;
  }
  return count;
}

describe('a checked request body', () => {
  it('is read and checked in as many turns as one async read of the request, with no body limit', async () => {
    const body = JSON.stringify({ title: 'write', done: false });
    const one = jsonRequest(body);
    const read = await turns(async () => JSON.parse(await one.text()));

    const ctx = context(jsonRequest(body), 0);
    applyInputValidation(ctx, { body: TaskInput });
    expect(await turns(() => ctx.body())).toBe(read);

    const again = context(jsonRequest(body), 0);
    applyInputValidation(again, { body: TaskInput });
    expect(await again.body<Record<string, unknown>>()).toEqual({ title: 'write', done: false });
  });

  it('refuses a body its schema refuses, and checks an empty body as an empty object', async () => {
    const refused = context(jsonRequest(JSON.stringify({ done: 'no' })), 0);
    applyInputValidation(refused, { body: TaskInput });
    await expect(refused.body()).rejects.toThrow();

    const empty = context(jsonRequest(''), 0);
    applyInputValidation(empty, { body: { done: Optional(Boolean) } });
    expect(await empty.body<Record<string, unknown>>()).toEqual({});

    const malformed = context(jsonRequest('{'), 0);
    applyInputValidation(malformed, { body: TaskInput });
    await expect(malformed.body()).rejects.toThrow('Malformed JSON body');
  });

  it('checks the body of an accessor someone replaced, and keeps the body limit', async () => {
    const replaced = context(jsonRequest('{}'), 0);
    replaced.body = (async () => ({ title: 'from a middleware' })) as HttpRequestContextInternal['body'];
    applyInputValidation(replaced, { body: TaskInput });
    expect(await replaced.body<Record<string, unknown>>()).toEqual({ title: 'from a middleware' });

    const limited = context(
      new Request('http://localhost/tasks', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'Content-Length': '64' },
        body: JSON.stringify({ title: 'x'.repeat(50) }),
      }),
      16,
    );
    applyInputValidation(limited, { body: TaskInput });
    await expect(limited.body()).rejects.toThrow('Payload Too Large');
  });
});
