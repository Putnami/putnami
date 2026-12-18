import { file } from 'bun';
import {
  type HttpPlugin,
  HttpResponse,
  precompressedFile,
  type RouteOptions,
  type RouteHandler,
} from '@putnami/application';
import { fileExists, joinPath } from '@putnami/utils';

/** The content type of a built client file, by its extension. */
function assetContentType(route: string): string {
  if (route.endsWith('.js')) return 'application/javascript';
  if (route.endsWith('.css')) return 'text/css; charset=utf-8';
  if (route.endsWith('.json')) return 'application/json';
  return file(route).type;
}

/**
 * Serve a built client file at its route. A path that ends in `.gz` names a script or
 * stylesheet the build wrote gzipped: a request whose Accept-Encoding accepts gzip gets it as
 * it is, any other request the decompressed bytes (see {@link precompressedFile}). A file that
 * is not on disk answers 404, as an executable started outside its project directory finds.
 */
export function registerScriptEndpoint(
  httpPlugin: HttpPlugin,
  route: string,
  path: string,
  outdir: string,
  routeOptions: RouteOptions = {},
): void {
  const headers: Record<string, string> = {
    'Cache-Control': 'public, max-age=31536000, immutable',
    'Content-Disposition': `filename="${route.substring(1)}"`,
    'Content-Type': assetContentType(route),
  };
  const filePath = joinPath(outdir, path);
  const handler: RouteHandler = filePath.endsWith('.gz')
    ? precompressedFile(filePath, headers)
    : () => (fileExists(filePath) ? new HttpResponse(file(filePath), { headers }) : HttpResponse.notFound());
  httpPlugin.get(route, handler, routeOptions);
}
