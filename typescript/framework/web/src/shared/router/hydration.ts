import { isRouteErrorResponse } from './responses';

/**
 * The hydration payload the server writes as `window.__staticRouterHydrationData`:
 * loader and action data keyed by route id, errors keyed by the id of the
 * boundary that renders them.
 */
export interface HydrationData {
  loaderData?: Record<string, unknown>;
  actionData?: Record<string, unknown> | null;
  errors?: Record<string, unknown> | null;
}

/**
 * Errors as `page.renderer.ts`'s `sanitizeErrors` writes them: a response error
 * as its own fields, an error as its message and status.
 */
export function serializeErrors(errors: Record<string, unknown> | null | undefined): Record<string, unknown> | null {
  if (!errors) return null;
  const out: Record<string, unknown> = {};
  for (const [id, error] of Object.entries(errors)) {
    out[id] =
      error instanceof Error ? { message: error.message, status: (error as { status?: number }).status } : error;
  }
  return out;
}

/** Errors read back from the payload: a response error stays plain JSON, an error comes back as one. */
export function deserializeErrors(errors: Record<string, unknown> | null | undefined): Record<string, unknown> | null {
  if (!errors) return null;
  const out: Record<string, unknown> = {};
  for (const [id, raw] of Object.entries(errors)) {
    const e = raw as { message?: unknown; status?: number } | null;
    if (!isRouteErrorResponse(raw) && e && typeof e.message === 'string') {
      // The stack is the server's, which the payload does not carry: none rather than the client's.
      out[id] = Object.assign(new Error(e.message), { stack: '' }, e.status === undefined ? {} : { status: e.status });
    } else out[id] = raw;
  }
  return out;
}
