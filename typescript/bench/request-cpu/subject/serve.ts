/**
 * The service the bench measures, in the configuration `REQUEST_CPU_CONFIG`
 * names. It mirrors the `users` routes of `typescript/samples/06-database`
 * (`users.ts`), registered the way the generated route loader registers them,
 * and owns them, so a change to the sample never moves the baseline. Each
 * configuration differs only by documented options:
 *
 * - `default`: `http()` and `logger()` as shipped.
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
  http,
  logger,
  platform,
  type Plugin,
  type ServerOptions,
} from '@putnami/application';
import { sql, sqlSourceInline } from '@putnami/database';
import type { MigrationContributor } from '@putnami/migration';
import { createUser, getUser, listUsers, usersMigration } from './users';

const bare: ServerOptions = {
  secure: false,
  httpMethods: false,
  maxBodySizeBytes: 0,
  requestTimeoutMs: 0,
  contentNegotiation: false,
};

export const CONFIGS = {
  default: { http: {} satisfies ServerOptions, logger: true, requestAbort: true },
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

await bootstrapServe(() => {
  const app = application().use(http(config.http));
  if (config.logger) app.use(logger());
  return app
    .use(sql({ autoApply: true, requestAbort: config.requestAbort }))
    .use(migrations)
    .use(platform())
    .use(
      api({ autoScan: false })
        .register('users', listUsers, 'GET')
        .register('users', createUser, 'POST')
        .register('users/[id]', getUser, 'GET'),
    );
});
