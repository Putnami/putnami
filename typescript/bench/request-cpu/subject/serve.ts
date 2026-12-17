/**
 * The service the bench measures, in the configuration `REQUEST_CPU_CONFIG`
 * names. It mirrors the `users` routes of `typescript/samples/06-database`
 * (`users.ts`), registered the way the generated route loader registers them,
 * and owns them, so a change to the sample never moves the baseline. Each
 * configuration differs only by documented options:
 *
 * - `default`: `http()` and `logger()` as shipped.
 * - `default-aa`: `default` again: `default` against it is the ablation's
 *   A/A band.
 * - the ablated configurations (`../ablation.ts`): `default` with one option
 *   of `http()` or `logger()` switched off, such as `nolog`, `default`
 *   without `logger()`: what the option costs is `default` against it;
 *   `no-op` switches nothing off.
 * - `bare`: no protection, no request log, no content negotiation.
 *   `secure: false` and `httpMethods: false` drop the origin guard, the
 *   security headers and the HEAD, OPTIONS and 405 handling; no body bound, no
 *   request deadline.
 * - `matched`: the reference protections on, through the framework's secure
 *   defaults: the security headers (HSTS off, as on plain HTTP), the origin
 *   check, the 1 MiB body bound, the 30 s request deadline, and HEAD, OPTIONS
 *   and 405 with `Allow`; input validation, as in every configuration. No
 *   request log, no content negotiation. CSRF tokens, CORS, rate limiting,
 *   compression and telemetry stay off in every configuration.
 * - `off`: `bare` without the async context, and the SQL layer not following
 *   the end of the request.
 */

import {
  api,
  application,
  bootstrapServe,
  emitRoutes,
  type GeneratedRoutes,
  http,
  logger,
  platform,
  type Plugin,
  type ServerOptions,
} from '@putnami/application';
import { sql, sqlSourceInline } from '@putnami/database';
import type { MigrationContributor } from '@putnami/migration';
import { ABLATIONS } from '../ablation';
import { PORT_LINE_PREFIX } from './port-line';
import { check, createUser, Greeting, getUser, health, inject, listUsers, usersMigration } from './users';

const bare: ServerOptions = {
  secure: false,
  httpMethods: false,
  maxBodySizeBytes: 0,
  requestTimeoutMs: 0,
  contentNegotiation: false,
  traceResponse: false,
};

export const CONFIGS = {
  default: { http: {} satisfies ServerOptions, logger: true, requestAbort: true },
  'default-aa': { http: {} satisfies ServerOptions, logger: true, requestAbort: true },
  ...(Object.fromEntries(
    Object.entries(ABLATIONS).map(([name, ablation]) => [
      name,
      { http: ablation.http as ServerOptions, logger: ablation.logger, requestAbort: true },
    ]),
  ) as Record<keyof typeof ABLATIONS, { http: ServerOptions; logger: boolean; requestAbort: boolean }>),
  bare: { http: bare, logger: false, requestAbort: true },
  matched: {
    http: { contentNegotiation: false, securityHeaders: { strictTransportSecurity: false } } satisfies ServerOptions,
    logger: false,
    requestAbort: true,
  },
  off: { http: { ...bare, asyncContext: false } satisfies ServerOptions, logger: false, requestAbort: false },
} as const;

const name = process.env['REQUEST_CPU_CONFIG'] as keyof typeof CONFIGS | undefined;
const config = name ? CONFIGS[name] : undefined;
if (!config) throw new Error(`REQUEST_CPU_CONFIG must be one of ${Object.keys(CONFIGS).join(', ')}`);

const migrations: Plugin & MigrationContributor = {
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'app',
      datasource: { name: 'default', schema: 'public' },
      definitions: [usersMigration],
    }),
  ],
};

/**
 * With `REQUEST_CPU_ROUTES`, the server serves the routes generated for its
 * shape at that path (`http({ routes })`), as a built application serves its
 * build's by default, otherwise its compiled routes; with `REQUEST_CPU_EMIT_ROUTES`, it
 * starts, writes the routes of its shape there, as a build would, and exits.
 */
const routesPath = process.env['REQUEST_CPU_ROUTES'];
const routes = routesPath ? ((await import(routesPath)) as GeneratedRoutes) : undefined;
const emitPath = process.env['REQUEST_CPU_EMIT_ROUTES'];

// Without a module, the compiled routes, whatever a build left in the project's .gen.
const server = http({ ...config.http, routes: routes ?? false });
const build = () => {
  const app = application()
    .provide(Greeting, () => new Greeting())
    .use(server);
  if (config.logger) app.use(logger());
  return app
    .use(sql({ autoApply: true, requestAbort: config.requestAbort }))
    .use(migrations)
    .use(platform())
    .use(
      api({ autoScan: false })
        .register('health', health, 'GET')
        .register('check', check, 'POST')
        .register('inject', inject, 'GET')
        .register('users', listUsers, 'GET')
        .register('users', createUser, 'POST')
        .register('users/[id]', getUser, 'GET'),
    );
};

if (emitPath) {
  const app = build();
  await app.start();
  const shape = server.routeShape();
  if (!shape) throw new Error('the server compiled no route shape');
  await Bun.write(emitPath, emitRoutes(shape));
  await app.stop();
  process.exit(0);
}
// The subject binds PORT=0 itself, so the bench reads the port it got rather than reserving one that another process can take first.
await bootstrapServe(build);
process.stderr.write(`${PORT_LINE_PREFIX}${server.getServer()?.port}\n`);
