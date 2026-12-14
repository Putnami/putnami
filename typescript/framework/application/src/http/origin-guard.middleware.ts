import { useLogger } from '@putnami/runtime';
import type { HttpRequestContext } from './http-context.type';
import type { HttpMiddleware } from './http-middleware.type';
import { isMinimalRoute } from './minimal.util';
import { middlewareFromForm } from './middleware-form';
import { actsOnRoutes } from './route-scope';
import { refusal } from './problem-details';
import { markRequestPasses } from './request-passes';

export interface OriginGuardOptions {
  /** Origins to trust for cross-origin requests (e.g. `'https://admin.example.com'`). */
  trustedOrigins?: string[];
  /** Allow same-site requests (subdomains of the same registrable domain). Default: `true`. */
  allowSameSite?: boolean;
  /** `'enforce'` blocks violations (default). `'report'` logs a warning but allows the request through. */
  mode?: 'enforce' | 'report';
}

const SAFE_METHODS = new Set(['GET', 'HEAD', 'OPTIONS']);

/** Creates a middleware that blocks cross-origin state-changing requests unless the origin is trusted. */
export function OriginGuardMiddleware(options: OriginGuardOptions = {}): HttpMiddleware {
  const trustedHosts = new Set<string>();
  for (const origin of options.trustedOrigins ?? []) {
    const host = extractHostFromOrigin(origin);
    if (host) trustedHosts.add(host);
  }
  const allowSameSite = options.allowSameSite ?? true;
  const enforce = (options.mode ?? 'enforce') === 'enforce';

  // A request the guard lets through goes on untouched; a refused one is
  // answered 403 before the inner chain, or only reported in `report` mode.
  const middleware = middlewareFromForm({
    option: 'http({ originGuard })',
    passes: (ctx) =>
      // Per-route opt-out: skip only when every matched candidate is minimal.
      isMinimalRoute(ctx) || SAFE_METHODS.has(ctx.method) || isOriginAllowed(ctx, trustedHosts, allowSameSite),
    answer: (ctx) => {
      if (!enforce) {
        useLogger('origin-guard').warn('Cross-origin request would be blocked', {
          method: ctx.method,
          path: ctx.path(),
          origin: ctx.headers.get('Origin'),
          secFetchSite: ctx.headers.get('Sec-Fetch-Site'),
          host: ctx.host(),
        });
        return undefined;
      }
      return refusal(ctx, 403, { error: 'Cross-origin request blocked' }, 'Cross-origin request blocked');
    },
  });
  // A request the guard lets through without reading its host, read from the
  // native request: Bun's table answers it 405 at a path that does not serve
  // its method, as the server would after the guard.
  markRequestPasses(middleware, (req) => passesWithoutHost(req.headers, allowSameSite));
  // A route served on a safe method, or a minimal one, never runs it.
  return actsOnRoutes(middleware, (route) => !route.minimal && !SAFE_METHODS.has(route.method));
}

function isOriginAllowed(ctx: HttpRequestContext, trustedHosts: Set<string>, allowSameSite: boolean): boolean {
  const secFetchSite = ctx.headers.get('Sec-Fetch-Site');

  if (secFetchSite) {
    if (secFetchSite === 'same-origin' || secFetchSite === 'none') return true;
    if (secFetchSite === 'same-site' && allowSameSite) return true;
    // cross-site (or same-site when disallowed) — check trusted origins
    const origin = ctx.headers.get('Origin');
    if (origin) {
      const host = extractHostFromOrigin(origin);
      if (host && trustedHosts.has(host)) return true;
    }
    return false;
  }

  // Fallback: Origin vs Host
  const origin = ctx.headers.get('Origin');
  if (!origin) return true; // non-browser client
  const originHost = extractHostFromOrigin(origin);
  if (originHost === ctx.host()) return true;
  if (originHost && trustedHosts.has(originHost)) return true;
  return false;
}

/**
 * Whether {@link isOriginAllowed} lets a request with these headers through
 * whatever its host and the trusted origins: a non-browser request (no
 * `Sec-Fetch-Site`, no `Origin`), or a `Sec-Fetch-Site` it accepts as is.
 * `false` when the answer may read more: the guard itself decides then.
 */
function passesWithoutHost(headers: Headers, allowSameSite: boolean): boolean {
  const secFetchSite = headers.get('Sec-Fetch-Site');
  if (secFetchSite) {
    return secFetchSite === 'same-origin' || secFetchSite === 'none' || (secFetchSite === 'same-site' && allowSameSite);
  }
  return !headers.get('Origin');
}

function extractHostFromOrigin(origin: string): string | undefined {
  const doubleSlash = origin.indexOf('//');
  if (doubleSlash === -1) return undefined;
  const afterScheme = origin.slice(doubleSlash + 2);
  const slashIdx = afterScheme.indexOf('/');
  return slashIdx === -1 ? afterScheme : afterScheme.slice(0, slashIdx);
}
