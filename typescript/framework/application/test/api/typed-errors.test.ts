import { afterEach, describe, expect } from 'bun:test';
import { ArrayOf, Int, type SchemaDefinition } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';

type ApiOptions = NonNullable<Parameters<typeof api>[0]>;
import { type EndpointBuilder, endpoint } from '../../src/api/route/endpoint';
import type { EndpointDefinition } from '../../src/api/route/endpoint.types';
import { type Application, application } from '../../src/application';
import { DeclaredErrorException, declaredError } from '../../src/http/declared-error';
import { http } from '../../src/http/http.plugin';

const feature = 'typescript/api-contracts';
const requirement = 'typed-error-statuses';

const UnknownUser = { id: String, reason: String };
const Overdrawn = { balance: Int, missing: ArrayOf(String) };

/** An endpoint that answers 404 or 409 with their declared bodies, and 403 without a schema. */
function account(): EndpointDefinition {
  return endpoint()
    .params({ id: String })
    .returns({ id: String })
    .throws(404, 'No such account', UnknownUser)
    .throws(409, 'Overdrawn', Overdrawn)
    .throws(403, 'Frozen')
    .handle((ctx) => {
      if (ctx.params.id === 'gone') return ctx.error(404, { id: ctx.params.id, reason: 'closed' });
      if (ctx.params.id === 'low') return ctx.error(409, { balance: -3, missing: ['funds'] });
      if (ctx.params.id === 'frozen') return ctx.error(403, 'frozen by support');
      return { id: ctx.params.id };
    });
}

describe('typed error statuses', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(definition: EndpointDefinition, options: ApiOptions = {}): Promise<string> {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false, ...options });
    plugin.register('/accounts/[id]', { GET: definition }, 'GET');
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  specTest(
    'a handler answers a declared status with the body its schema types',
    { feature, requirement, check: 'a-declared-error-status-answers-its-typed-body' },
    async () => {
      const baseUrl = await serve(account());

      const gone = await fetch(`${baseUrl}/accounts/gone`);
      expect(gone.status).toBe(404);
      expect(gone.headers.get('content-type')).toContain('application/json');
      expect(await gone.json()).toEqual({ id: 'gone', reason: 'closed' });

      const low = await fetch(`${baseUrl}/accounts/low`);
      expect(low.status).toBe(409);
      expect(await low.json()).toEqual({ balance: -3, missing: ['funds'] });

      // A status declared without a schema answers the default envelope with the message.
      const frozen = await fetch(`${baseUrl}/accounts/frozen`);
      expect(frozen.status).toBe(403);
      expect(await frozen.json()).toEqual({ statusCode: 403, message: 'frozen by support', error: 'Forbidden' });

      const ok = await fetch(`${baseUrl}/accounts/a1`);
      expect(ok.status).toBe(200);
      expect(await ok.json()).toEqual({ id: 'a1' });
    },
  );

  specTest(
    'an undeclared status or a body of another shape does not type-check',
    { feature, requirement, check: 'an-undeclared-error-status-does-not-type-check' },
    () => {
      // The handlers are never served: the compiler is the check.
      const declared = endpoint()
        .throws(404, 'No such account', UnknownUser)
        .handle((ctx) => {
          if (ctx.params === undefined) return ctx.error(404, { id: 'a', reason: 'closed' });
          // @ts-expect-error 410 is not declared with .throws()
          if (ctx.url === '/410') return ctx.error(410, { id: 'a', reason: 'closed' });
          // @ts-expect-error the 404 body lacks its declared reason
          if (ctx.url === '/short') return ctx.error(404, { id: 'a' });
          // @ts-expect-error the 404 body is not a string
          if (ctx.url === '/text') return ctx.error(404, 'closed');
          return undefined;
        });
      const undeclared = endpoint().handle((ctx) => {
        // @ts-expect-error an endpoint without .throws() declares no error status
        if (ctx.url === '/') return ctx.error(404);
        return undefined;
      });
      expect(declared.responses?.throws?.map((entry) => entry.status)).toEqual([404]);
      expect(undeclared.responses?.throws ?? []).toEqual([]);

      // A schema or status not known at compile time still documents the error.
      const maybe: SchemaDefinition | undefined = UnknownUser;
      const dynamic = endpoint()
        .throws(400, 'Bad', maybe)
        .handle(() => undefined);
      // biome-ignore lint/suspicious/noExplicitAny: a helper generic over any builder state
      const withAuthErrors = <B extends EndpointBuilder<any>>(builder: B) =>
        builder.throws(401, 'Unauthorized').throws(403, 'Forbidden');
      const generic = withAuthErrors(endpoint()).handle(() => undefined);
      expect(dynamic.responses?.throws?.map((entry) => entry.status)).toEqual([400]);
      expect(generic.responses?.throws?.map((entry) => entry.status)).toEqual([401, 403]);

      // A status declared again takes its last body.
      endpoint()
        .throws(404, 'No such account', UnknownUser)
        .throws(404, 'Gone', { since: String })
        .handle((ctx) => {
          if (ctx.url === '/since') return ctx.error(404, { since: 'yesterday' });
          // @ts-expect-error the first 404 body was replaced
          if (ctx.url === '/old') return ctx.error(404, { id: 'a', reason: 'closed' });
          return undefined;
        });
    },
  );

  specTest(
    'a first-party client contract carries the declared body as details',
    { feature, requirement, check: 'a-first-party-contract-carries-the-body-as-details' },
    async () => {
      const definition = endpoint()
        .params({ id: String })
        .throws(409, 'Overdrawn', Overdrawn)
        .client({ security: { alternatives: [{ allOf: [] }] }, idempotency: { kind: 'idempotent' } })
        .handle((ctx) => ctx.error(409, { balance: -3, missing: ['funds'] }));
      const baseUrl = await serve(definition, {
        client: { service: { id: 'accounts', audience: 'api://accounts' }, credentials: {} },
      });

      const low = await fetch(`${baseUrl}/accounts/low`);
      expect(low.status).toBe(409);
      expect(await low.json()).toEqual({
        code: 'conflict',
        error: 'Conflict',
        message: 'Conflict',
        details: { balance: -3, missing: ['funds'] },
      });
    },
  );

  specTest(
    'a status outside 4xx and 5xx is refused at the call',
    { feature, requirement, check: 'a-declared-error-status-answers-its-typed-body' },
    () => {
      expect(() => declaredError(302, {})).toThrow(TypeError);
      expect(() => declaredError(404, { id: 'a' })).toThrow(DeclaredErrorException);
      try {
        declaredError(422, { field: 'name' });
      } catch (error) {
        expect((error as DeclaredErrorException).getStatus()).toBe(422);
        expect((error as DeclaredErrorException).getResponse()).toEqual({ field: 'name' });
      }
    },
  );
});
