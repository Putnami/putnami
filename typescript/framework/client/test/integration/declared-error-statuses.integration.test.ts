import { afterEach, describe, expect } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { api, application, endpoint, http, Int, openapi } from '@putnami/application';
import { ArrayOf, NotFoundException } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { readOpenApiSource } from '../../src/generator/openapi-reader';
import { generateTypeScriptClient } from '../../src/generator/ts/ts-generator';
import { type ClientError, ClientRequestError } from '../../src/runtime/errors';
import { type ClientStatusError, isClientStatusError } from '../../src/runtime/declared-error-status';

/**
 * A TypeScript provider declares error statuses with `.throws(status, desc,
 * schema)` and answers them with `ctx.error`; the generated TypeScript client,
 * emitted from the document the provider publishes and loaded from disk,
 * calls it on a real port, and its guard narrows the caught error by status.
 */

const CLIENT_ENTRY = resolve(import.meta.dir, '..', '..', 'src', 'index.ts');
const temporaryDirectories: string[] = [];
const feature = 'typescript/service-clients';
const requirement = 'declared-error-statuses';

afterEach(() => {
  for (const directory of temporaryDirectories.splice(0)) rmSync(directory, { recursive: true, force: true });
});

function accounts(problemDetails: boolean) {
  const builder = endpoint()
    .params({ id: String })
    .returns({ id: String })
    .throws(404, 'No such account', { id: String, reason: String })
    .throws(409, 'Overdrawn', { balance: Int, missing: ArrayOf(String) });
  return (problemDetails ? builder.problemDetails() : builder).handle((ctx) => {
    if (ctx.params.id === 'gone') return ctx.error(404, { id: ctx.params.id, reason: 'closed' });
    if (ctx.params.id === 'low') return ctx.error(409, { balance: -3, missing: ['funds'] });
    if (ctx.params.id === 'missing') throw new NotFoundException('no such account');
    return { id: ctx.params.id };
  });
}

async function generatedClient(
  problemDetails: boolean,
  run: (call: (id: string) => Promise<unknown>, generated: Record<string, unknown>) => Promise<void>,
) {
  const providerHttp = http({ port: 0 });
  const providerApi = api({ autoScan: false });
  providerApi.register('/accounts/[id]', { GET: accounts(problemDetails) }, 'GET');
  const providerOpenApi = openapi({ title: 'Accounts', version: '1.0.0' });
  const provider = application().use(providerHttp).use(providerApi).use(providerOpenApi);
  await provider.start();
  try {
    const server = providerHttp.getServer();
    if (!server) throw new Error('provider HTTP server did not start');
    const document = providerOpenApi.spec();
    if (!document) throw new Error('provider OpenAPI contract was not emitted');
    const ir = readOpenApiSource(JSON.stringify(document), { mode: 'thirdParty' });
    const service = ir.services.find((entry) => entry.methods.some((method) => method.path === '/accounts/{id}'));
    const method = service?.methods.find((entry) => entry.path === '/accounts/{id}');
    if (!service || !method) throw new Error('the provider operation did not reach the generated IR');

    const directory = mkdtempSync(join(tmpdir(), 'putnami-error-statuses-client-'));
    temporaryDirectories.push(directory);
    for (const file of generateTypeScriptClient(ir, { packageName: '@test/accounts-client' })) {
      const destination = join(directory, file.path);
      mkdirSync(dirname(destination), { recursive: true });
      writeFileSync(destination, file.content.replaceAll("'@putnami/client'", `'${CLIENT_ENTRY}'`));
    }
    const generated = (await import(join(directory, 'src', 'index.ts'))) as Record<string, unknown>;
    const Client = generated[service.className] as new (config: {
      baseUrl: string;
      transport: 'http';
    }) => Record<string, (input: unknown) => Promise<unknown>>;
    const client = new Client({ baseUrl: `http://localhost:${server.port}`, transport: 'http' });
    await run((id) => client[method.name].call(client, { id }), generated);
  } finally {
    await provider.stop();
  }
}

function guardOf(generated: Record<string, unknown>): (error: unknown) => boolean {
  const name = Object.keys(generated).find((key) => key.startsWith('is') && key.endsWith('Error'));
  if (!name) throw new Error('the generated client exports no error guard');
  return generated[name] as (error: unknown) => boolean;
}

describe('declared error statuses: TypeScript provider to generated TypeScript consumer', () => {
  specTest(
    'the generated guard narrows a declared error by status, its body typed',
    { feature, requirement, check: 'the-generated-guard-narrows-an-error-by-status' },
    async () => {
      for (const problemDetails of [false, true]) {
        await generatedClient(problemDetails, async (call, generated) => {
          const isAccountError = guardOf(generated);
          const gone = await call('gone').catch((error: unknown) => error);
          expect(gone).toBeInstanceOf(ClientRequestError);
          expect(isAccountError(gone)).toBe(true);
          expect((gone as ClientError).status).toBe(404);
          expect((gone as ClientError).responseBody).toMatchObject({ id: 'gone', reason: 'closed' });

          const low = await call('low').catch((error: unknown) => error);
          expect(isAccountError(low)).toBe(true);
          expect((low as ClientError).responseBody).toMatchObject({ balance: -3, missing: ['funds'] });
          if (problemDetails) {
            // Problem details add their members; the declared ones arrive unchanged.
            expect((low as ClientError).responseBody).toMatchObject({
              type: 'about:blank',
              title: 'Conflict',
              status: 409,
            });
          }

          // The framework's own 404 at a declared status is not the declared body.
          const refused = await call('missing').catch((error: unknown) => error);
          expect((refused as ClientError).status).toBe(404);
          expect(isAccountError(refused)).toBe(false);

          expect(await call('a1')).toEqual({ id: 'a1' });
        });
      }
    },
    60_000,
  );

  specTest(
    'a declared error member that is not an identifier is quoted, and generation succeeds',
    { feature, requirement, check: 'the-generated-guard-narrows-an-error-by-status' },
    () => {
      const document = {
        openapi: '3.0.3',
        info: { title: 'Ledger', version: '1.0.0' },
        paths: {
          '/entries': {
            get: {
              operationId: 'listEntries',
              responses: {
                '200': { description: 'ok' },
                '409': {
                  description: 'Conflict',
                  content: {
                    'application/json': {
                      schema: {
                        type: 'object',
                        properties: { 'error-code': { type: 'string' }, '@type': { type: 'string' } },
                        required: ['error-code'],
                      },
                    },
                  },
                },
              },
            },
          },
        },
      };
      const ir = readOpenApiSource(JSON.stringify(document), { mode: 'thirdParty' });
      const types = generateTypeScriptClient(ir, { packageName: '@test/ledger-client' }).find((file) =>
        file.path.endsWith('types.ts'),
      );
      expect(types?.content).toContain(`{ status: 409; body: { "error-code": string; "@type"?: string } }`);
      expect(types?.content).toContain(`409: { "error-code": 'string' }`);

      // A nullable or untyped required member is checked for presence only.
      const loose = structuredClone(document);
      const schema = loose.paths['/entries'].get.responses['409'].content['application/json'].schema as {
        properties: Record<string, unknown>;
        required: string[];
      };
      schema.properties['hint'] = { type: 'string', nullable: true };
      schema.required.push('hint');
      const looseTypes = generateTypeScriptClient(readOpenApiSource(JSON.stringify(loose), { mode: 'thirdParty' }), {
        packageName: '@test/ledger-client',
      }).find((file) => file.path.endsWith('types.ts'));
      expect(looseTypes?.content).toContain(`"hint": 'present'`);

      // An OpenAPI 3.1 type list and a reference are checked for presence only too.
      schema.properties['since'] = { type: ['string', 'null'] };
      schema.properties['entry'] = { $ref: '#/components/schemas/Entry' };
      schema.required.push('since', 'entry');
      const listed = structuredClone(loose) as typeof loose & { components?: unknown };
      listed.components = {
        schemas: { Entry: { oneOf: [{ type: 'string' }, { type: 'object', properties: {} }], nullable: true } },
      };
      const listedTypes = generateTypeScriptClient(readOpenApiSource(JSON.stringify(listed), { mode: 'thirdParty' }), {
        packageName: '@test/ledger-client',
      }).find((file) => file.path.endsWith('types.ts'));
      expect(listedTypes?.content).toContain(`"since": 'present'`);
      expect(listedTypes?.content).toContain(`"entry": 'present'`);
      const identity = {
        method: 'GET /entries',
        bodies: { 409: { 'error-code': 'string', hint: 'present' } },
      } as const;
      const refusal = new ClientRequestError({
        service: '',
        method: 'GET /entries',
        status: 409,
        message: 'HTTP 409',
        responseBody: { 'error-code': 'busy', hint: null },
      });
      expect(isClientStatusError(refusal, identity)).toBe(true);

      // An operation whose union a component already names fails generation.
      const clash = structuredClone(document) as typeof document & { components?: unknown };
      clash.components = { schemas: { ListEntriesErrors: { type: 'object', properties: { id: { type: 'string' } } } } };
      expect(() =>
        generateTypeScriptClient(readOpenApiSource(JSON.stringify(clash), { mode: 'thirdParty' }), {
          packageName: '@test/ledger-client',
        }),
      ).toThrow(/ListEntriesErrors/);
    },
  );

  specTest(
    'the guard refuses another operation, an undeclared status and a body the client could not read',
    { feature, requirement, check: 'an-unread-body-fails-the-guard' },
    () => {
      const identity = {
        method: 'GET /accounts/{id}',
        bodies: { 404: { id: 'string', reason: 'string' }, 409: { balance: 'number' } },
      } as const;
      const error = (method: string, status: number, responseBody: unknown) =>
        new ClientRequestError({ service: 'accounts', method, status, message: `HTTP ${status}`, responseBody });

      expect(isClientStatusError(error('GET /accounts/{id}', 404, { id: 'a', reason: 'closed' }), identity)).toBe(true);
      expect(isClientStatusError(error('GET /other/{id}', 404, { id: 'a', reason: 'closed' }), identity)).toBe(false);
      // A refusal at a declared status, or a body off its schema, is not the declared error.
      const envelope = { statusCode: 404, message: 'Not Found', error: 'Not Found' };
      expect(isClientStatusError(error('GET /accounts/{id}', 404, envelope), identity)).toBe(false);
      expect(isClientStatusError(error('GET /accounts/{id}', 404, { id: 'a', reason: 3 }), identity)).toBe(false);
      expect(isClientStatusError(error('GET /accounts/{id}', 409, { balance: '3' }), identity)).toBe(false);
      expect(isClientStatusError(error('GET /accounts/{id}', 410, { id: 'a' }), identity)).toBe(false);
      expect(isClientStatusError(error('GET /accounts/{id}', 404, 'not json'), identity)).toBe(false);
      expect(isClientStatusError(error('GET /accounts/{id}', 404, undefined), identity)).toBe(false);
      expect(isClientStatusError(new Error('boom'), identity)).toBe(false);

      // A status check narrows the body: the compiler is the check.
      type AccountErrors = { status: 404; body: { reason: string } } | { status: 409; body: { balance: number } };
      const narrow = (caught: ClientStatusError<AccountErrors>): string | number => {
        if (caught.status === 404) {
          // @ts-expect-error a 404 body declares no balance
          void caught.responseBody.balance;
          return caught.responseBody.reason;
        }
        return caught.responseBody.balance;
      };
      expect(typeof narrow).toBe('function');
    },
  );
});
