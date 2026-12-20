import { application, api, grpc, http, logger, openapi, platform, proto, redirect } from '@putnami/application';
import type { ServiceBinding } from '@putnami/client';
import { clientGenerator } from '@putnami/client/generator';
import { provide, type Registration, type Token, useRawConfigSection } from '@putnami/runtime';
import {
  BlobsClient,
  bindBlobsClient,
  bindItemsClient,
  bindQuotesClient,
  ItemsClient,
  QuotesClient,
  registerBlobsClient,
  registerItemsClient,
  registerQuotesClient,
} from '@example/items-client';
import { TENANT_HEADER } from './caller-identity';
import { CATALOG_API_KEY, CATALOG_KEY_HEADER, catalogIdentityResolver } from './workload-identity';

/** The service this provider declares, and the one its own clients bind. */
const SERVICE_ID = 'catalog.items';

/** The port this sample serves by default: `options.serve.port` in putnami.json. */
const DEFAULT_PORT = 3910;

/**
 * The port this instance serves: the caller's, else `PORT`, else the sample's
 * declared one. `PORT=0` asks for an ephemeral port — what `putnami serve`
 * and `putnami qualify` pass so two instances never collide. The server binds
 * it atomically and announces the port it got in the ready marker; the
 * provider's own clients read that port when first used (`selfClient`).
 */
function resolvePort(requested?: number): number {
  const port = requested ?? Number(process.env['PORT'] ?? DEFAULT_PORT);
  return Number.isInteger(port) && port >= 0 ? port : DEFAULT_PORT;
}

/**
 * This provider is also its own consumer: `/proxy` calls it through the
 * generated client. A deployment binds that client through the `clients`
 * block, like any consumer, and that binding wins. When none declares one —
 * `putnami serve .`, a composition that runs this provider alone — the
 * provider binds itself to the port it serves, with the key it accepts; no
 * consumer wrote a URL, and no other instance is reached.
 */
function hasConfiguredServiceBinding(): boolean {
  const services = useRawConfigSection('clients')?.['services'];
  return services !== null && typeof services === 'object' && SERVICE_ID in services;
}

function selfBinding(port: number): ServiceBinding {
  return {
    url: `http://localhost:${port}`,
    clientId: 'service-to-service-sample',
    allowInsecure: true,
    credentials: { 'catalog-key': { source: 'static', value: CATALOG_API_KEY } },
  };
}

/**
 * A client that binds this provider to itself, registered with the others so
 * the design graph and the container see it. Its binding needs the port the
 * server bound, which a `PORT=0` run only learns once it listens, so the
 * client is lazy: the container builds it on its first use, when a request
 * has reached the server, and reads the port then. A binding made earlier would
 * have to name a port that another process may take before the server binds it.
 *
 * `bind…Client` gives each client its own credential manager and response
 * cache; `register…Client` shares one of each per service in the application,
 * but it resolves its binding from the `clients` block or at registration, so it
 * cannot take a port the server learns later. This sample's static api key
 * makes the difference unobservable: do not copy it for a profile that mints
 * or caches credentials, bind that one through the `clients` block.
 */
function selfClient<T extends { dispose(): void }>(
  clientClass: Token<T>,
  bind: (binding: ServiceBinding) => T,
  server: ReturnType<typeof http>,
): Registration<T> {
  return provide(
    clientClass,
    () => {
      const port = server.getServer()?.port;
      if (port === undefined) throw new Error('the server is not listening, so the provider has no port to bind to');
      return bind(selfBinding(port));
    },
    { lazy: true, depsComplete: true, onClose: (client) => client.dispose() },
  );
}

export function app(options: { port?: number } = {}) {
  const port = resolvePort(options.port);
  const server = http({ port })
    // Identity is established once, before every route, so an endpoint
    // only declares what it requires.
    .prepend(catalogIdentityResolver())
    .get('/', () => redirect('/items'));
  const instance = application()
    .feature({
      id: 'items/manage',
      name: 'Item management',
      outcome: 'Consumers can list and retrieve catalog items through a typed client',
      owner: 'samples',
    })
    .use(server)
    .use(logger())
    .use(platform())
    .use(
      api({
        client: {
          service: { id: SERVICE_ID, audience: 'api://catalog.items' },
          // The watch stream declares this profile, so every generated client
          // carries the credential and no consumer writes an Authorization
          // header. An unbound profile makes the call fail before dispatch
          // instead of reaching the provider anonymously.
          credentials: {
            'catalog-key': { kind: 'api-key', header: CATALOG_KEY_HEADER },
            // A named secondary credential, required together with the api key
            // by /tenant-check.
            tenant: { kind: 'named-header', header: TENANT_HEADER },
            // The caller's own user token, forwarded from the consumer's
            // inbound request by /whoami. It is never cached nor minted.
            user: { kind: 'forwarded-user-token' },
          },
        },
      }),
    )
    // The Connect wire: the proto plugin publishes the descriptor that is the
    // protobuf codec, and the gRPC plugin serves every unary and server-stream
    // route on the same port. Mounted, it puts Connect first on every route
    // that declares no order, so the REST and stream routes declare theirs and
    // only the quotes routes declare Connect.
    .use(proto({ packageName: 'catalog.items.v1' }))
    .use(grpc())
    .use(
      openapi({
        title: 'Items Service',
        version: '1.0.0',
        exposeRoute: true,
        publicRoute: '/openapi.json',
      }),
    )
    // The contract names each operation's producer. The clients under
    // clients/ name this provider in their own generatedFrom and generate
    // themselves from its committed schema/openapi.json.
    .use(clientGenerator());

  if (hasConfiguredServiceBinding()) {
    // The deployment's binding wins: the clients read it from config.
    registerItemsClient(instance);
    registerBlobsClient(instance);
    registerQuotesClient(instance);
  } else {
    instance.register(selfClient(ItemsClient, bindItemsClient, server));
    // The raw octet operations group under their own path segment, so the
    // emitter renders a second client class from the same contract. Both bind to
    // the same declared service and the same credential profiles.
    instance.register(selfClient(BlobsClient, bindBlobsClient, server));
    // The Connect-only quotes routes render a third class from the same contract.
    instance.register(selfClient(QuotesClient, bindQuotesClient, server));
  }
  return instance;
}
