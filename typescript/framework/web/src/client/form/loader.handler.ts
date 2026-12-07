import { data, generatePath } from 'react-router';
import { LOADER_REQUEST_HEADER, LOADER_THROWN_HEADER } from '../../shared/client-redirect';
import { clientFetchTimeoutMs } from './fetch-timeout';
import { routerRedirect } from './follow-redirect';
import { httpStatusText } from './status-text';

type LoaderHandlerArgs = {
  request: Request;
  params: Record<string, string>;
  // React Router's experimental matched-pattern field. Kept only as a
  // last-resort fallback — see `resolveLayoutPath`.
  unstable_pattern?: string;
  context: unknown;
};

/**
 * Read the mounted basename injected by SSR (`window.__basename`, e.g. `/docs`).
 * Absent during pure client-side navigation before hydration or when the app is
 * mounted at the root, in which case there is no prefix to apply.
 */
function clientBasename(): string {
  const basename = typeof window !== 'undefined' ? window.__basename : undefined;
  if (!basename || basename === '/') {
    return '';
  }
  // Normalize to a leading-slash, no-trailing-slash prefix so it composes
  // cleanly with an absolute route pattern (`/docs` + `/guide`).
  const withLeadingSlash = basename.startsWith('/') ? basename : `/${basename}`;
  return withLeadingSlash.endsWith('/') ? withLeadingSlash.slice(0, -1) : withLeadingSlash;
}

/**
 * Resolve the path of a layout's JSON endpoint, without basename or suffix.
 *
 * The pattern is the framework-owned one threaded by the route generator
 * (`layoutLoaderHandler('/w/:workspace')`), so the derivation does not depend on
 * React Router's experimental `unstable_pattern` field, which can be renamed or
 * removed across react-router 7.x minors. `unstable_pattern` is used only when
 * the framework did not supply a pattern (e.g. an older generated bundle).
 *
 * A trailing catch-all is dropped so the endpoint matches the layout's mount
 * path (`/docs/*` -> `/docs`). Each dynamic segment is filled from the matched
 * params and URL-encoded, as React Router's `generatePath` does
 * (`/w/:workspace` with `{ workspace: 'a b' }` -> `/w/a%20b`); an optional
 * segment without a value is dropped. A required segment without a value
 * throws, so the route's error boundary renders instead of a request to a
 * literal `/:name` URL.
 */
function resolveLayoutPath(args: LoaderHandlerArgs, frameworkPattern?: string): string | undefined {
  const pattern = frameworkPattern ?? args.unstable_pattern;
  if (pattern === undefined) {
    return undefined;
  }
  return generatePath(pattern.replace(/\/\*$/, ''), args.params);
}

export const pageLoaderHandler = () => async (args: LoaderHandlerArgs) => loaderHandler({ args });
export const layoutLoaderHandler = (pattern?: string) => async (args: LoaderHandlerArgs) =>
  loaderHandler({ args, suffix: 'layout', layoutPattern: pattern, usePattern: true });

async function loaderHandler(opt: {
  args: LoaderHandlerArgs;
  suffix?: string;
  usePattern?: boolean;
  layoutPattern?: string;
}) {
  const { args, suffix, usePattern, layoutPattern } = opt;

  // For layouts, build the URL from the route pattern filled with the matched
  // params (e.g., '/docs', '/w/acme') instead of the full request URL (e.g.,
  // '/docs/principles'). This ensures layout data is fetched from the correct
  // endpoint (/docs-layout.json, not /docs/principles-layout.json). The pattern
  // is supplied by the framework's own route metadata (see resolveLayoutPath);
  // the request URL already carries the mounted basename, but a path built from
  // the pattern does not, so it is re-applied.
  // Both endpoints keep the request's query string: the suffix goes on the path
  // (`/tasks.json?page=2`), so the loader reads the same query as on a full page
  // load.
  const requestUrl = new URL(args.request.url);
  const endpointSuffix = `${suffix ? `-${suffix}` : ''}.json`;
  let url: string;
  const layoutPath = usePattern ? resolveLayoutPath(args, layoutPattern) : undefined;
  if (layoutPath !== undefined) {
    url = `${requestUrl.origin}${clientBasename()}${layoutPath || '/'}${endpointSuffix}${requestUrl.search}`;
  } else {
    requestUrl.pathname += endpointSuffix;
    url = requestUrl.href;
  }

  // The router aborts the request of a navigation another one interrupts: the
  // fetch stops with it, so a stale navigation downloads no data it drops.
  const res = await fetch(url, {
    headers: { Accept: 'application/json', [LOADER_REQUEST_HEADER]: '1' },
    signal: AbortSignal.any([args.request.signal, AbortSignal.timeout(clientFetchTimeoutMs())]),
  });

  // A response the loader threw: the route error response a full page load
  // renders, with its status and body, whatever its status.
  if (res.headers.get(LOADER_THROWN_HEADER)) throw await thrownError(res);
  // A loader that redirects: resolved against the page the router navigates
  // to, not the JSON endpoint, as the server render does on a full page load.
  // A followed redirect is data only when it ends on a loader endpoint: a page
  // answers the JSON request with an error, never with loader data.
  const redirected = routerRedirect(res, args.request.url, isLoaderEndpoint);
  if (redirected) return redirected;
  // A loader that failed, an `HttpException` among them, reaches the error
  // boundary with its status, as on a full page load: the not-found page for a
  // 404, the error page otherwise, never the page rendered with the error as
  // its data.
  if (res.status >= 400) throw await loaderError(res);
  return res;
}

/**
 * The route error of a loader endpoint that failed. The server answers an
 * `HttpException` with the `data` a full page load gives the boundary,
 * `{ statusCode, error, message }`, which the client keeps as it came. Any
 * other answer, such as a proxy's 502 page or an unexpected error's 500, gets
 * the status and its text from the status table: HTTP/2 answers carry none.
 * The table is the client's own (`status-text.ts`), which keeps the runtime's
 * error barrel out of the client bundles.
 */
async function loaderError(res: Response) {
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    body = undefined;
  }
  if (isLoaderErrorData(body, res.status)) {
    return data(body, { status: res.status, statusText: body.error });
  }
  const statusText = httpStatusText(res.status) ?? (res.statusText || 'Error');
  return data({ statusCode: res.status, error: statusText, message: statusText }, { status: res.status, statusText });
}

/**
 * The route error response of a response the loader threw, read as React Router
 * reads a thrown `Response` on the server: its JSON body for a JSON content
 * type, its text otherwise, and nothing when the body is unreadable.
 */
async function thrownError(res: Response) {
  let body: unknown = null;
  try {
    const contentType = res.headers.get('Content-Type');
    body = contentType && /\bapplication\/json\b/.test(contentType) ? await res.json() : await res.text();
  } catch {
    // An unreadable body answers its status alone.
  }
  return data(body, { status: res.status, statusText: httpStatusText(res.status) ?? 'Error' });
}

/** Whether `body` is the error projection the server answers for `status`. */
function isLoaderErrorData(
  body: unknown,
  status: number,
): body is { statusCode: number; error: string; message: string } {
  if (typeof body !== 'object' || body === null || Array.isArray(body)) return false;
  const { statusCode, error, message, ...rest } = body as Record<string, unknown>;
  return (
    statusCode === status &&
    typeof error === 'string' &&
    error !== '' &&
    typeof message === 'string' &&
    Object.keys(rest).length === 0
  );
}

/** Whether a followed loader fetch ended on a loader JSON endpoint. */
function isLoaderEndpoint(followed: Response): boolean {
  return new URL(followed.url).pathname.endsWith('.json');
}
