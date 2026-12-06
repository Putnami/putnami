import { file, gunzipSync } from 'bun';
import { negotiateContentEncoding } from '../http/content-coding';
import { HttpResponse } from '../http/http-response';
import type { RouteHandler } from '../http/route.type';

const GZIP = ['gzip'] as const;

/**
 * A route handler that answers a file the build wrote gzipped, at `gzipPath`, by the
 * request's `Accept-Encoding`: the gzip bytes as they are, with `Content-Encoding: gzip`,
 * when the header accepts gzip (see {@link negotiateContentEncoding}); the bytes it
 * decompresses otherwise. Both answers carry `headers` and `Vary: Accept-Encoding`, so a
 * cache in front keeps one per coding.
 *
 * The build ships the gzip copy alone, so no other route finds a plain file to serve.
 * A request that refuses gzip is rare, and its answer costs one decompression.
 *
 * ```typescript
 * httpPlugin.get('/react/hydrate.main.js', precompressedFile('.gen/public/react/hydrate.main.js.gz', {
 *   'Content-Type': 'application/javascript',
 * }));
 * ```
 */
export function precompressedFile(gzipPath: string, headers: Record<string, string>): RouteHandler {
  const plainHeaders = { ...headers, Vary: 'Accept-Encoding' };
  const gzipHeaders = { ...plainHeaders, 'Content-Encoding': 'gzip' };
  return async (ctx) =>
    negotiateContentEncoding(ctx.headers.get('Accept-Encoding'), GZIP)
      ? new HttpResponse(file(gzipPath), { headers: gzipHeaders })
      : new HttpResponse(gunzipSync(await file(gzipPath).bytes()), { headers: plainHeaders });
}
