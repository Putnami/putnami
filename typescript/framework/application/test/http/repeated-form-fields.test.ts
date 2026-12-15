import { afterEach, describe, expect } from 'bun:test';
import { ArrayOf, Int, Optional } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import type { EndpointDefinition } from '../../src/api/route/endpoint.types';
import { type Application, application } from '../../src/application';
import { applyInputValidation } from '../../src/api/route/validation';
import { FORM_DATA } from '../../src/http/http-context.builder';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { http } from '../../src/http/http.plugin';

const feature = 'typescript/http-services';
const requirement = 'repeated-form-fields';

/** The two form encodings, each carrying `tag` once per value and `title` once. */
const encodings: Record<string, (tags: string[]) => RequestInit> = {
  urlencoded: (tags) => ({
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: new URLSearchParams([['title', 'Post'], ...tags.map((tag) => ['tag', tag])]).toString(),
  }),
  multipart: (tags) => {
    const body = new FormData();
    body.append('title', 'Post');
    for (const tag of tags) body.append('tag', tag);
    return { method: 'POST', body };
  },
};

describe('repeated form fields', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(definition: EndpointDefinition): Promise<string> {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    plugin.register('/posts', { POST: definition }, 'POST');
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}/posts`;
  }

  for (const [encoding, request] of Object.entries(encodings)) {
    specTest(
      `without a schema, a repeated ${encoding} field reads as every value, and a single one as its value`,
      { feature, requirement, check: `a-schemaless-form-keeps-every-value-${encoding}` },
      async () => {
        const url = await serve(endpoint().handle(async (ctx) => ctx.body()));
        const many = await fetch(url, request(['a', 'b']));
        expect(await many.json()).toEqual({ title: 'Post', tag: ['a', 'b'] });
        const one = await fetch(url, request(['a']));
        expect(await one.json()).toEqual({ title: 'Post', tag: 'a' });
      },
    );

    specTest(
      `a single-value field sent twice in a ${encoding} body answers 400 and names the field`,
      { feature, requirement, check: `a-repeated-single-value-field-answers-400-${encoding}` },
      async () => {
        const url = await serve(
          endpoint()
            .body({ title: String, tag: String })
            .handle(async (ctx) => ctx.body()),
        );
        const res = await fetch(url, request(['a', 'b']));
        expect(res.status).toBe(400);
        expect(((await res.json()) as { errors: unknown[] }).errors).toEqual([
          { field: 'body.tag', message: 'body.tag must be a single value' },
        ]);
        const one = await fetch(url, request(['a']));
        expect(await one.json()).toEqual({ title: 'Post', tag: 'a' });
      },
    );

    specTest(
      `a list field reads every value of a ${encoding} body, and one value as a list of one`,
      { feature, requirement, check: `a-list-field-reads-every-value-${encoding}` },
      async () => {
        const url = await serve(
          endpoint()
            .body({ title: String, tag: ArrayOf(String) })
            .handle(async (ctx) => ctx.body()),
        );
        expect(await (await fetch(url, request(['a', 'b']))).json()).toEqual({ title: 'Post', tag: ['a', 'b'] });
        expect(await (await fetch(url, request(['a']))).json()).toEqual({ title: 'Post', tag: ['a'] });
      },
    );
  }

  specTest(
    'a name an object inherits, sent once, reads as its value, and __proto__ names no field',
    { feature, requirement, check: `a-schemaless-form-keeps-every-value-urlencoded` },
    async () => {
      const url = await serve(
        endpoint().handle(async (ctx) => {
          const body = (await ctx.body<Record<string, unknown>>()) ?? {};
          return { ...body, plain: Object.getPrototypeOf(body) === Object.prototype };
        }),
      );
      for (const [encoding, request] of Object.entries(encodings)) {
        const init = request([]);
        const fields = [
          ['constructor', 'c'],
          ['toString', 't'],
          ['__proto__', 'p'],
        ];
        if (init.body instanceof FormData) {
          for (const [key, value] of fields) init.body.append(key!, value!);
          // A file part is an object: assigned to `__proto__`, it would replace the prototype.
          init.body.append('__proto__', new globalThis.File(['x'], 'p.txt'));
        } else init.body = `${init.body}&${new URLSearchParams(fields).toString()}`;
        const res = await fetch(url, init);
        expect(res.status, encoding).toBe(200);
        const body = (await res.json()) as Record<string, unknown>;
        expect(body, encoding).toEqual({ title: 'Post', constructor: 'c', toString: 't', plain: true });
      }
    },
  );

  specTest(
    'a check built per request refuses a repeated single-value field as the prepared one does',
    { feature, requirement, check: 'a-repeated-single-value-field-answers-400-urlencoded' },
    async () => {
      const form = new FormData();
      form.append('tag', 'a');
      form.append('tag', 'b');
      const raw = Object.defineProperty({ tag: ['a', 'b'] }, FORM_DATA, { value: form });
      const ctx = { body: async () => raw } as unknown as HttpRequestContext;
      applyInputValidation(ctx, { body: { tag: String } });
      await expect(ctx.body()).rejects.toThrow(/body.tag must be a single value/);
    },
  );

  specTest(
    'a repeat is reported together with the other fields the schema refuses',
    { feature, requirement, check: 'a-repeated-single-value-field-answers-400-urlencoded' },
    async () => {
      const url = await serve(
        endpoint()
          .body({ tag: String, count: Int })
          .handle(async (ctx) => ctx.body()),
      );
      const res = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
        body: 'tag=a&tag=b&count=abc',
      });
      expect(res.status).toBe(400);
      const errors = ((await res.json()) as { errors: { field: string; message: string }[] }).errors;
      expect(errors.map((error) => error.field)).toEqual(['body.tag', 'body.count']);
      expect(errors[0]?.message).toBe('body.tag must be a single value');
    },
  );

  specTest(
    'a repeated name the schema does not declare does not refuse the body',
    { feature, requirement, check: 'an-undeclared-repeated-name-is-not-refused' },
    async () => {
      const url = await serve(
        endpoint()
          .body({ title: String, note: Optional(String) })
          .handle(async (ctx) => ctx.body()),
      );
      const res = await fetch(url, encodings['urlencoded']!(['a', 'b']));
      expect(res.status).toBe(200);
      expect(((await res.json()) as { title: string }).title).toBe('Post');
    },
  );
});
