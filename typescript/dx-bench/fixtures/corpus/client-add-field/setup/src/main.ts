import { api, application, http, logger, openapi } from '@putnami/application';
import { clientGenerator } from '@putnami/client/generator';
import { registerItemsClient } from '../clients/items/src';

/** The service this provider declares, and the one its own generated client binds. */
const SERVICE_ID = 'dx-bench.items';

/** The port to serve: `PORT`, where `0` asks for a free one, else 3000. */
function resolvePort(): number {
  const requested = Number(process.env['PORT'] ?? 3000);
  if (Number.isInteger(requested) && requested > 0) {
    return requested;
  }
  const reservation = Bun.serve({ port: 0, hostname: '127.0.0.1', fetch: () => new Response(null, { status: 503 }) });
  const port = reservation.port ?? 3000;
  reservation.stop(true);
  return port;
}

export const app = () => {
  const port = resolvePort();
  const instance = application()
    .use(http({ port }))
    .use(logger())
    .use(api({ client: { service: { id: SERVICE_ID, audience: 'api://dx-bench.items' }, credentials: {} } }))
    .use(openapi({ title: 'Items', version: '1.0.0' }))
    .use(clientGenerator());
  // The provider is its own consumer: its generated client calls the port it serves.
  registerItemsClient(instance, { url: `http://127.0.0.1:${port}`, clientId: 'dx-bench', allowInsecure: true });
  return instance;
};
