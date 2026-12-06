/**
 * The index policy of a deployment: `app.indexable`.
 *
 * With `app.indexable` true, the default and what `prod` runs, the plugin
 * changes nothing: no header is added and `/robots.txt` is the committed
 * `public/robots.txt`, served by the static route.
 *
 * With `app.indexable` false, as in the `staging` environment, which runs the
 * artifact `prod` runs:
 *
 * - every response the application answers carries `X-Robots-Tag: noindex,
 *   nofollow`: pages, the not-found page, static files, API routes, redirects
 *   and the platform probes. The middleware is prepended at warmup; composed
 *   last in `main.ts`, it runs ahead of every other plugin's middleware, the
 *   platform probes and the trace middleware included, and inside the
 *   server's own compression, security headers and origin guard, which still
 *   handle the response, `/robots.txt` included. A request no route
 *   answers, or answers with another method, reaches the middleware with no
 *   response, and the server builds its 404 or 405 (with `Allow`) after the
 *   chain, exactly as in prod; that answer is never indexed and carries no
 *   header;
 * - `GET` and `HEAD /robots.txt` answer `User-agent: *` and `Disallow: /`
 *   instead of the committed file, whose `Allow: /` and sitemap line would
 *   invite the crawl the header turns away.
 *
 * The plugin registers no route. `/robots.txt` is already an `exact` route of
 * the public-surface inventory, and a second route for the same path would
 * fail the inventory with `http_routes.duplicate_route`; the middleware
 * answers the request before the static route sees it.
 */
import { HttpPlugin, HttpResponse, type Module, type Plugin } from '@putnami/application';
import { useConfig } from '@putnami/runtime';
import { SiteConfig } from '../config';

/** The header every response carries when the deployment is not indexable. */
export const ROBOTS_TAG_HEADER = 'X-Robots-Tag';
export const ROBOTS_TAG_VALUE = 'noindex, nofollow';

/** The `/robots.txt` of a deployment that is not indexable. */
export const DISALLOW_ALL_ROBOTS_TXT = 'User-agent: *\nDisallow: /\n';

function disallowAllRobots(method: string): HttpResponse {
  const headers = {
    'Content-Type': 'text/plain; charset=utf-8',
    'Cache-Control': 'no-store',
    'Content-Length': String(Buffer.byteLength(DISALLOW_ALL_ROBOTS_TXT, 'utf8')),
  };
  return new HttpResponse(method === 'HEAD' ? undefined : DISALLOW_ALL_ROBOTS_TXT, { status: 200, headers });
}

class IndexPolicyPlugin implements Plugin {
  async warmup(app: Module): Promise<void> {
    if (useConfig(SiteConfig).indexable) return;
    const httpPlugin = await app.ensurePlugin(HttpPlugin);

    httpPlugin.prepend(async (ctx, next) => {
      // `ctx.path()` is the request path without its leading slash.
      const robots = (ctx.method === 'GET' || ctx.method === 'HEAD') && ctx.path() === 'robots.txt';
      const response = robots ? disallowAllRobots(ctx.method) : await next();
      return response?.setHeader(ROBOTS_TAG_HEADER, ROBOTS_TAG_VALUE);
    });
  }
}

export function indexPolicy(): IndexPolicyPlugin {
  return new IndexPolicyPlugin();
}
