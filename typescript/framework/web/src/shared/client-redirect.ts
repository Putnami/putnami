/**
 * Request header the client action sends with an enhanced `<Form>` submission.
 *
 * The client posts with `fetch`, which follows a redirect on its own and hands
 * back the target page's HTML. With this header, the action route answers a
 * redirect with {@link CLIENT_REDIRECT_HEADER} instead, so the client can let
 * the router navigate. A plain HTML form POST does not send it and still
 * receives the real redirect.
 */
export const ACTION_REQUEST_HEADER = 'X-Putnami-Action';

/**
 * Request header of the route data request a client navigation, a revalidation
 * or a fetcher's load sends: it names the routes to load, each id URL-encoded
 * and separated by commas. Without it, as a prefetch link sends the request,
 * every route the path matches answers. Each route's redirect answers in the
 * form the client follows, for the same reason as
 * {@link ACTION_REQUEST_HEADER}.
 */
export const LOADER_REQUEST_HEADER = 'X-Putnami-Loader';

/**
 * Marks the answer of a route data request: the client reads its routes'
 * entries whatever its status, which is a route's server error when one failed.
 */
export const ROUTE_DATA_HEADER = 'X-Putnami-Route-Data';

/** Response header carrying the location a client action or loader redirects to. */
export const CLIENT_REDIRECT_HEADER = 'X-Putnami-Redirect';

/** Response header carrying the status of that redirect (302 when absent). */
export const CLIENT_REDIRECT_STATUS_HEADER = 'X-Putnami-Redirect-Status';

/**
 * Marks a loader endpoint answer that is a response the loader threw (a
 * `Response`, an `HttpResponse` that is no redirect, or `data()`): the client
 * loader throws it as the route error response a full page load renders, with
 * its status and body, whatever its status.
 */
export const LOADER_THROWN_HEADER = 'X-Putnami-Loader-Thrown';
