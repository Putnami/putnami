import { api, application, http, logger, openapi } from '@putnami/application';
import { clientGenerator } from '@putnami/client/generator';
import { provide } from '@putnami/runtime';
import { bindItemsClient, ItemsClient } from '../clients/items/src';

/** The service this provider declares, and the one its own generated client binds. */
const SERVICE_ID = 'dx-bench.items';

/** The port to serve: `PORT`, where `0` asks for a free one that the server binds itself, else 3000. */
function resolvePort(): number {
  const requested = Number(process.env['PORT'] ?? 3000);
  return Number.isInteger(requested) && requested >= 0 ? requested : 3000;
}

export const app = () => {
  const server = http({ port: resolvePort() });
  return (
    application()
      .use(server)
      .use(logger())
      .use(api({ client: { service: { id: SERVICE_ID, audience: 'api://dx-bench.items' }, credentials: {} } }))
      .use(openapi({ title: 'Items', version: '1.0.0' }))
      .use(clientGenerator())
      // The provider is its own consumer: its generated client calls the port the server bound. The registration is
      // lazy, so the port is read when the client is first resolved, once the server listens.
      .register(
        provide(
          ItemsClient,
          () => {
            const port = server.getServer()?.port;
            if (port === undefined) throw new Error('the server is not listening, so there is no port to bind to');
            return bindItemsClient({ url: `http://127.0.0.1:${port}`, clientId: 'dx-bench', allowInsecure: true });
          },
          { lazy: true, depsComplete: true, onClose: (client) => client.dispose() },
        ),
      )
  );
};
