/**
 * The reference application of route generation: the routes of the
 * request-cpu bench subject (typescript/bench/request-cpu/subject), the
 * `users` endpoints beside `platform()`'s probes, over an in-memory store,
 * with an update and a delete the subject does not serve,
 * reading `?limit=0` as zero (the subject reads it as its default),
 * in the bench's `bare` and `matched` configurations, `off`, `deadline`, `deadline-off`, and the server's `defaults`. Beside them,
 * the answers the subject does not exercise: a synchronous one, one that reads few
 * fields of its context and sets its status, a route that reads its query, an empty one
 * (204), a throw, a thenable, a plain route, and a route whose Accept is
 * matched (served negotiated in `negotiated`). Its generated routes are the
 * golden files beside this module.
 */

import { Email, Int, Optional, Uuid } from '@putnami/runtime';
import { api } from '../../../src/api';
import { endpoint } from '../../../src/api/route/endpoint';
import { application, type Plugin } from '../../../src/application';
import { HttpResponse, json, noContent, notFound } from '../../../src/http/http-response';
import type { HttpPlugin } from '../../../src/http/http.plugin';
import { http } from '../../../src/http/http.plugin';
import type { GeneratedRoutes } from '../../../src/http/route-generation';
import type { ServerOptions } from '../../../src/http/server.config';
import { platform } from '../../../src/platform';

const bare: ServerOptions = {
  secure: false,
  httpMethods: false,
  maxBodySizeBytes: 0,
  requestTimeoutMs: 0,
  contentNegotiation: false,
};

/** The bench's configurations, through documented options only. */
export const CONFIGS = {
  bare,
  matched: { contentNegotiation: false, securityHeaders: { strictTransportSecurity: false } } satisfies ServerOptions,
  off: { ...bare, asyncContext: false } satisfies ServerOptions,
  negotiated: { ...bare, contentNegotiation: true } satisfies ServerOptions,
  /** The server's defaults: every protection on, content negotiated, a 30 s request deadline. */
  defaults: {} satisfies ServerOptions,
  /** `matched` with HSTS on, as the server's defaults: an HTTPS request's answers carry it. */
  hsts: { contentNegotiation: false } satisfies ServerOptions,
  /** `matched` with a request deadline a test can pass, and wide enough that no fast request meets it. */
  deadline: {
    contentNegotiation: false,
    securityHeaders: { strictTransportSecurity: false },
    requestTimeoutMs: 1000,
  } satisfies ServerOptions,
  /** `deadline` without async context: a route's continuations carry its request and settle its deadline. */
  'deadline-off': {
    contentNegotiation: false,
    securityHeaders: { strictTransportSecurity: false },
    requestTimeoutMs: 1000,
    asyncContext: false,
  } satisfies ServerOptions,
} as const;

export type ReferenceConfig = keyof typeof CONFIGS;

interface User {
  id: string;
  email: string;
  name: string;
  age: number;
}

/** The reference endpoints over `users`, an in-memory table. */
function usersApi(users: Map<string, User>) {
  const listUsers = endpoint()
    .query({ limit: Optional(Number), offset: Optional(Number), orderBy: Optional(String) })
    .handle(async (ctx) => {
      const query = ctx.queryParams();
      const limit = query.limit ?? 50;
      const offset = query.offset ?? 0;
      const page = [...users.values()].slice(offset, offset + limit);
      return { users: page, total: users.size, limit, offset };
    });
  const createUser = endpoint()
    .body({ email: Email, name: String, age: Int })
    .handle(async (ctx) => {
      const body = await ctx.body();
      const user = { id: crypto.randomUUID(), email: body.email, name: body.name, age: body.age };
      users.set(user.id, user);
      return json({ user }, { status: 201 });
    });
  const getUser = endpoint()
    .params({ id: Uuid })
    .handle(async (ctx) => {
      const user = users.get(ctx.params.id);
      if (!user) return notFound({ error: 'User not found' });
      return { user };
    });
  const updateUser = endpoint()
    .params({ id: Uuid })
    .body({ name: Optional(String), age: Optional(Int) })
    .handle(async (ctx) => {
      const user = users.get(ctx.params.id);
      if (!user) return notFound({ error: 'User not found' });
      const body = await ctx.body();
      const updated = {
        ...user,
        ...(body.name !== undefined ? { name: body.name } : {}),
        ...(body.age !== undefined ? { age: body.age } : {}),
      };
      users.set(updated.id, updated);
      return { user: updated };
    });
  const deleteUser = endpoint()
    .params({ id: Uuid })
    .handle(async (ctx) => {
      if (!users.delete(ctx.params.id)) return notFound({ error: 'User not found' });
      return noContent();
    });
  return api({ autoScan: false })
    .register('users', listUsers, 'GET')
    .register('users', createUser, 'POST')
    .register('users/[id]', getUser, 'GET')
    .register('users/[id]', updateUser, 'PATCH')
    .register('users/[id]', deleteUser, 'DELETE')
    .register(
      'answers/sync',
      endpoint().handle(() => ({ sync: true })),
      'GET',
    )
    .register(
      'answers/fields/[word]',
      // A synchronous handler that reads few fields of its context, and sets its status.
      endpoint()
        .params({ word: String })
        .handle((ctx) => {
          ctx.statusCode = 202;
          return { word: ctx.params.word, route: ctx.route, method: ctx.method, user: ctx.user ?? null };
        }),
      'GET',
    )
    .register(
      'answers/empty',
      endpoint().handle(() => undefined),
      'GET',
    )
    .register(
      'answers/throws',
      endpoint().handle(() => {
        throw new Error('boom');
      }),
      'GET',
    )
    .register(
      'answers/thenable',
      endpoint().handle(
        () =>
          ({
            // biome-ignore lint/suspicious/noThenProperty: the route answers a thenable that is not a Promise
            then: (resolve: (value: unknown) => void) => resolve({ thenable: true }),
          }) as unknown as Promise<{ thenable: boolean }>,
      ),
      'GET',
    );
}

/**
 * The reference application in `config`, on an ephemeral port, serving `routes`: its compiled
 * routes by default, the build's with `'default'` (no `routes` option) or `true`,
 * with `plugins` used before its routes.
 */
export function referenceApp(
  config: ReferenceConfig,
  routes: GeneratedRoutes | boolean | 'default' = false,
  users = new Map<string, User>(),
  plugins: Plugin[] = [],
) {
  const server: HttpPlugin = http({ ...CONFIGS[config], port: 0, ...(routes !== 'default' ? { routes } : {}) });
  // A plain route, and one that answers HTML only: its Accept is matched when the server negotiates.
  server.get('/plain', () => ({ plain: true }));
  // A synchronous route that reads its query, a field its context adds on first use.
  server.get('/answers/query', (ctx) => ({ q: ctx.queryParams()['q'] ?? null, path: ctx.path() }));
  server.get('/page', () => new HttpResponse('<p>page</p>', { headers: { 'Content-Type': 'text/html' } }), {
    accept: ['text/html'],
  });
  const app = application();
  for (const plugin of plugins) app.use(plugin);
  app.use(server).use(platform()).use(usersApi(users));
  return { app, server, users };
}
