import { type Application, HttpPlugin } from '@putnami/application';

/**
 * The port the server of a started application bound. Tests start a provider
 * on port 0 and read the port it got: a port reserved, released, then handed to
 * the provider races every other process on the machine, and a client of this
 * test could then reach another process's server.
 */
export function boundPort(app: Application): number {
  const server = app.collectPlugins().find(({ plugin }) => plugin instanceof HttpPlugin)?.plugin as
    | HttpPlugin
    | undefined;
  const port = server?.getServer()?.port;
  if (port === undefined) throw new Error('the application has no listening server');
  return port;
}
