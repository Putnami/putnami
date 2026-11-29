import { afterEach, describe, expect } from 'bun:test';
import { ConflictException, Desc, Int, NotFoundException, Optional, Url } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import type { EndpointDefinition } from '../../src/api/route/endpoint.types';
import { type Application, application } from '../../src/application';
import { HttpResponse } from '../../src/http/http-response';
import { http } from '../../src/http/http.plugin';
import type { HttpMiddleware } from '../../src/http/http-middleware.type';
import { PROBLEM_JSON } from '../../src/http/problem-details';
import { openapi } from '../../src/openapi/openapi.plugin';

const feature = 'typescript/http-services';
const requirement = 'problem-details';

type ApiOptions = NonNullable<Parameters<typeof api>[0]>;
type ServerOptions = NonNullable<Parameters<typeof http>[0]>;

/** A declared body that names members the framework's envelopes also use. */
const Probe = { error: String, message: String, status: Int, field: String };

/** Endpoints that fail in each way an error reaches the error path. */
function routes(problemDetails: boolean): Record<string, EndpointDefinition> {
  const opt = <T extends { problemDetails(): T }>(builder: T): T =>
    problemDetails ? builder.problemDetails() : builder;
  return {
    '/missing': opt(endpoint()).handle(() => {
      throw new NotFoundException('no such account');
    }),
    '/overdrawn': opt(endpoint().throws(409, 'Overdrawn', { balance: Int, type: String })).handle((ctx) =>
      ctx.error(409, { balance: -3, type: 'https://example.test/overdrawn' }),
    ),
    '/conflict': opt(endpoint()).handle(() => {
      throw new ConflictException({ message: 'already there', holder: 'acme' });
    }),
    '/crash': opt(endpoint()).handle(() => {
      throw new Error('database password leaked');
    }),
    '/probe': opt(endpoint().throws(422, 'Invalid', Probe)).handle((ctx) =>
      ctx.error(422, { error: 'invalid', message: 'name is taken', status: 422, field: 'name' }),
    ),
    '/fine': opt(endpoint()).handle(() => ({ ok: true })),
  };
}

describe('problem details', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(
    definitions: Record<string, EndpointDefinition>,
    server: ServerOptions = {},
    options: ApiOptions = {},
    middleware: HttpMiddleware[] = [],
  ): Promise<string> {
    const httpPlugin = http({ port: 0, ...server });
    for (const each of middleware) httpPlugin.use(each);
    const plugin = api({ autoScan: false, ...options });
    for (const [path, definition] of Object.entries(definitions)) plugin.register(path, { GET: definition }, 'GET');
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  async function problem(res: Response): Promise<Record<string, unknown>> {
    expect(res.headers.get('content-type')).toBe(PROBLEM_JSON);
    return (await res.json()) as Record<string, unknown>;
  }

  async function expectProblems(baseUrl: string): Promise<void> {
    const missing = await fetch(`${baseUrl}/missing`);
    expect(missing.status).toBe(404);
    expect(await problem(missing)).toEqual({
      type: 'about:blank',
      title: 'Not Found',
      status: 404,
      detail: 'no such account',
    });

    // The declared body is extension members; it may name its own type, never another status.
    const overdrawn = await fetch(`${baseUrl}/overdrawn`);
    expect(overdrawn.status).toBe(409);
    expect(await problem(overdrawn)).toEqual({
      type: 'https://example.test/overdrawn',
      title: 'Conflict',
      status: 409,
      balance: -3,
    });

    const conflict = await fetch(`${baseUrl}/conflict`);
    expect(await problem(conflict)).toEqual({
      type: 'about:blank',
      title: 'Conflict',
      status: 409,
      detail: 'already there',
      holder: 'acme',
    });

    const crash = await fetch(`${baseUrl}/crash`);
    expect(crash.status).toBe(500);
    const crashed = await problem(crash);
    expect(crashed).toMatchObject({ type: 'about:blank', title: 'Internal Server Error', status: 500 });
    expect(JSON.stringify(crashed)).not.toContain('password');

    // A declared body goes out whole: no member is dropped, renamed or overwritten.
    const probe = await fetch(`${baseUrl}/probe`);
    expect(probe.status).toBe(422);
    const probed = await problem(probe);
    expect(probed).toMatchObject({ error: 'invalid', message: 'name is taken', status: 422, field: 'name' });
    expect(Object.keys(probed).sort()).toEqual(['error', 'field', 'message', 'status', 'title', 'type']);

    const fine = await fetch(`${baseUrl}/fine`);
    expect(fine.status).toBe(200);
    expect(fine.headers.get('content-type')).toContain('application/json');
    expect(await fine.json()).toEqual({ ok: true });
  }

  specTest(
    'http({ problemDetails: true }) answers every error of the app as problem details',
    { feature, requirement, check: 'an-app-opts-into-problem-details' },
    async () => {
      const previous = process.env['PUTNAMI_DEV_ERRORS'];
      process.env['PUTNAMI_DEV_ERRORS'] = 'false';
      try {
        const refuse: HttpMiddleware = async (ctx, next) => {
          if (new URL(ctx.url).pathname === '/guarded') throw new ConflictException('locked');
          return next();
        };
        const baseUrl = await serve(
          {
            ...routes(false),
            '/guarded': endpoint().handle(() => ({ ok: true })),
            '/own': endpoint().handle(() =>
              HttpResponse.json(
                { error: 'invalid_grant', error_description: 'expired', message: 'm' },
                { status: 400 },
              ),
            ),
            '/own-unauthorized': endpoint().handle(() =>
              HttpResponse.unauthorized({ error: 'invalid_token', realm: 'api' }),
            ),
            '/own-forbidden': endpoint().handle(() => HttpResponse.forbidden({ error: 'insufficient_scope' })),
            '/limited': endpoint()
              .rateLimit({ max: 1, windowMs: 60_000 })
              .handle(() => ({ ok: true })),
            '/private': endpoint()
              .secure()
              .handle(() => ({ ok: true })),
          },
          { problemDetails: true },
          {},
          [refuse],
        );
        await expectProblems(baseUrl);

        // An error a middleware throws answers problem details too.
        const guarded = await fetch(`${baseUrl}/guarded`);
        expect(guarded.status).toBe(409);
        expect(await problem(guarded)).toEqual({
          type: 'about:blank',
          title: 'Conflict',
          status: 409,
          detail: 'locked',
        });

        const unmatched = await fetch(`${baseUrl}/nowhere`);
        expect(unmatched.status).toBe(404);
        expect(await problem(unmatched)).toEqual({ type: 'about:blank', title: 'Not Found', status: 404 });

        // A response the application builds itself leaves as written.
        const own = await fetch(`${baseUrl}/own`);
        expect(own.status).toBe(400);
        expect(own.headers.get('content-type')).toContain('application/json');
        expect(await own.json()).toEqual({ error: 'invalid_grant', error_description: 'expired', message: 'm' });

        const ownUnauthorized = await fetch(`${baseUrl}/own-unauthorized`);
        expect(ownUnauthorized.status).toBe(401);
        expect(ownUnauthorized.headers.get('content-type')).toContain('application/json');
        expect(await ownUnauthorized.json()).toEqual({ error: 'invalid_token', realm: 'api' });
        const ownForbidden = await fetch(`${baseUrl}/own-forbidden`);
        expect(ownForbidden.headers.get('content-type')).toContain('application/json');
        expect(await ownForbidden.json()).toEqual({ error: 'insufficient_scope' });

        // The default rate-limit refusal is the framework's own.
        expect((await fetch(`${baseUrl}/limited`)).status).toBe(200);
        const limited = await fetch(`${baseUrl}/limited`);
        expect(limited.status).toBe(429);
        expect(limited.headers.get('retry-after')).not.toBeNull();
        expect(await problem(limited)).toEqual({ type: 'about:blank', title: 'Too Many Requests', status: 429 });

        // A refusal the framework writes itself leaves as problem details too.
        const refused = await fetch(`${baseUrl}/private`);
        expect(refused.status).toBe(401);
        expect(await problem(refused)).toMatchObject({ type: 'about:blank', title: 'Unauthorized', status: 401 });

        const wrongMethod = await fetch(`${baseUrl}/fine`, { method: 'DELETE' });
        expect(wrongMethod.status).toBe(405);
        expect(wrongMethod.headers.get('allow')).toContain('GET');
        expect(await problem(wrongMethod)).toEqual({ type: 'about:blank', title: 'Method Not Allowed', status: 405 });
      } finally {
        if (previous === undefined) delete process.env['PUTNAMI_DEV_ERRORS'];
        else process.env['PUTNAMI_DEV_ERRORS'] = previous;
      }
    },
  );

  specTest(
    '.problemDetails() answers the errors of that endpoint alone as problem details',
    { feature, requirement, check: 'an-endpoint-opts-into-problem-details' },
    async () => {
      const previous = process.env['PUTNAMI_DEV_ERRORS'];
      process.env['PUTNAMI_DEV_ERRORS'] = 'false';
      try {
        const baseUrl = await serve({
          ...routes(true),
          '/plain': endpoint().handle(() => {
            throw new NotFoundException('no such account');
          }),
        });
        await expectProblems(baseUrl);

        const plain = await fetch(`${baseUrl}/plain`);
        expect(plain.status).toBe(404);
        expect(plain.headers.get('content-type')).toContain('application/json');
        expect(await plain.json()).toEqual({ statusCode: 404, message: 'no such account', error: 'Not Found' });
      } finally {
        if (previous === undefined) delete process.env['PUTNAMI_DEV_ERRORS'];
        else process.env['PUTNAMI_DEV_ERRORS'] = previous;
      }
    },
  );

  specTest(
    'under a first-party client contract, problem details keep the stable code and the details',
    { feature, requirement, check: 'an-endpoint-opts-into-problem-details' },
    async () => {
      const definition = endpoint()
        .throws(409, 'Overdrawn', { balance: Int })
        .problemDetails()
        .client({ security: { alternatives: [{ allOf: [] }] }, idempotency: { kind: 'idempotent' } })
        .handle((ctx) => ctx.error(409, { balance: -3 }));
      const baseUrl = await serve(
        { '/overdrawn': definition },
        {},
        {
          client: { service: { id: 'accounts', audience: 'api://accounts' }, credentials: {} },
        },
      );

      const res = await fetch(`${baseUrl}/overdrawn`);
      expect(res.status).toBe(409);
      expect(await problem(res)).toEqual({
        type: 'about:blank',
        title: 'Conflict',
        status: 409,
        code: 'conflict',
        message: 'Conflict',
        details: { balance: -3 },
      });
    },
  );

  specTest(
    'a problem details endpoint refuses a declared member that would make the document invalid',
    { feature, requirement, check: 'an-endpoint-opts-into-problem-details' },
    () => {
      expect(() =>
        endpoint()
          .throws(409, 'Overdrawn', { status: String })
          .problemDetails()
          .handle(() => undefined),
      ).toThrow(/invalid problem details member/);
      // Wrapped forms keep their base type, and are valid problem members.
      expect(() =>
        endpoint()
          .throws(409, 'Overdrawn', {
            type: Url,
            title: Desc('Short summary', String),
            detail: Optional(String),
            instance: Optional(String),
            status: Optional(Int),
          })
          .problemDetails()
          .handle(() => undefined),
      ).not.toThrow();
    },
  );

  specTest(
    'without the option, every error keeps its default envelope',
    { feature, requirement, check: 'the-default-error-envelope-is-unchanged' },
    async () => {
      const previous = process.env['PUTNAMI_DEV_ERRORS'];
      process.env['PUTNAMI_DEV_ERRORS'] = 'false';
      try {
        const baseUrl = await serve(routes(false));

        const missing = await fetch(`${baseUrl}/missing`);
        expect(missing.status).toBe(404);
        expect(missing.headers.get('content-type')).toContain('application/json');
        expect(await missing.json()).toEqual({ statusCode: 404, message: 'no such account', error: 'Not Found' });

        const overdrawn = await fetch(`${baseUrl}/overdrawn`);
        expect(await overdrawn.json()).toEqual({ balance: -3, type: 'https://example.test/overdrawn' });

        const probe = await fetch(`${baseUrl}/probe`);
        expect(probe.headers.get('content-type')).toContain('application/json');
        expect(await probe.json()).toEqual({ error: 'invalid', message: 'name is taken', status: 422, field: 'name' });

        const crash = await fetch(`${baseUrl}/crash`);
        expect(crash.status).toBe(500);
        expect(await crash.json()).toEqual({ error: 'Internal Server Error' });

        const unmatched = await fetch(`${baseUrl}/nowhere`);
        expect(unmatched.status).toBe(404);
        expect(await unmatched.json()).toEqual({ error: 'Not Found', statusCode: 404 });
      } finally {
        if (previous === undefined) delete process.env['PUTNAMI_DEV_ERRORS'];
        else process.env['PUTNAMI_DEV_ERRORS'] = previous;
      }
    },
  );
});

describe('problem details in the contract', () => {
  specTest(
    'an opted-in endpoint declares its error responses as application/problem+json',
    { feature, requirement, check: 'the-contract-declares-problem-details-responses' },
    async () => {
      const httpPlugin = http({ port: 0 });
      const plugin = api({ autoScan: false });
      plugin.register(
        '/accounts/[id]',
        {
          GET: endpoint()
            .params({ id: String })
            .returns({ id: String })
            .throws(409, 'Overdrawn', { balance: Int })
            .problemDetails()
            .handle((ctx) => ({ id: ctx.params.id })),
        },
        'GET',
      );
      plugin.register(
        '/plain',
        {
          GET: endpoint()
            .throws(409, 'Overdrawn', { balance: Int })
            .handle(() => ({})),
        },
        'GET',
      );
      const openapiPlugin = openapi({ title: 'Accounts', version: '1.0.0' });
      const served = application().use(httpPlugin).use(plugin).use(openapiPlugin);
      await served.start();
      try {
        const spec = openapiPlugin.spec();
        const responses = spec?.paths['/accounts/{id}']['get'].responses ?? {};
        const overdrawn = responses['409'].content?.[PROBLEM_JSON]?.schema;
        expect(Object.keys(responses['409'].content ?? {})).toEqual([PROBLEM_JSON]);
        expect(Object.keys(overdrawn?.properties ?? {}).sort()).toEqual(['balance', 'status', 'title', 'type'].sort());
        expect(overdrawn?.required).toEqual(expect.arrayContaining(['type', 'title', 'status', 'balance']));
        const standard = responses['500'].content?.[PROBLEM_JSON]?.schema;
        expect(standard?.properties).toMatchObject({ type: {}, title: {}, status: {}, detail: {}, code: {} });
        expect(standard?.properties?.['statusCode']).toBeUndefined();
        // The success and the endpoints that did not opt in are unchanged.
        expect(Object.keys(responses['200'].content ?? {})).toEqual(['application/json']);
        const plain = spec?.paths['/plain']['get'].responses['409'];
        expect(Object.keys(plain?.content ?? {})).toEqual(['application/json']);
      } finally {
        await served.stop();
      }

      // App-wide, every operation declares its errors so, the framework's 400 included.
      const appHttp = http({ port: 0, problemDetails: true });
      const appApi = api({ autoScan: false });
      appApi.register('/plain', { GET: endpoint().handle(() => ({})) }, 'GET');
      const appOpenApi = openapi({ title: 'Accounts', version: '1.0.0' });
      const app = application().use(appHttp).use(appApi).use(appOpenApi);
      await app.start();
      try {
        const responses = appOpenApi.spec()?.paths['/plain']['get'].responses ?? {};
        expect(Object.keys(responses['400'].content ?? {})).toEqual([PROBLEM_JSON]);
        expect(Object.keys(responses['500'].content ?? {})).toEqual([PROBLEM_JSON]);
      } finally {
        await app.stop();
      }
    },
  );
});
