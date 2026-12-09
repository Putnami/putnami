import { HttpResponse, type RouteHandler, type RouteHandlerResult } from '@putnami/application';
import { ACTION_REQUEST_HEADER } from '../shared/client-redirect';
import { DOCUMENT_ACTION_RESULT_CONTEXT_KEY, type DocumentActionResult, setContextSlot } from '../shared/context-slots';

/**
 * Answers a form posted without JavaScript with its page, when its action
 * returned data.
 *
 * A browser that runs no script submits the form itself and shows whatever
 * comes back: the action's data as JSON would replace the page. For a request
 * that carries no {@link ACTION_REQUEST_HEADER} and asks for HTML before JSON,
 * an action that returns a plain object, or a JSON response that is no
 * redirect, publishes that data on the request and the page renders, with it
 * as its action data and the action's status. The action ran once, behind the
 * route middleware: the page render reads the data back (see the server
 * `actionHandler`) and runs only the loaders. A JSON response's other headers,
 * such as a cookie, stay on the page.
 *
 * An enhanced submission, a client that does not ask for HTML, a redirect and
 * any other result answer as before; so does a thrown error.
 *
 * @param handler - The action route, middleware included.
 * @param render - The page renderer, built at the first document submission.
 * @returns The same route, rendering the page for a document submission.
 */
export function documentSubmissions(handler: RouteHandler, render: () => RouteHandler): RouteHandler {
  let renderer: RouteHandler | undefined;
  const document: RouteHandler = async (ctx) => {
    const result = await handler(ctx);
    const submitted = submittedData(result);
    if (!submitted) {
      return result;
    }
    setContextSlot(ctx, DOCUMENT_ACTION_RESULT_CONTEXT_KEY, submitted.result);
    renderer ??= render();
    const page = await renderer(ctx);
    if (page instanceof HttpResponse) {
      for (const [name, value] of submitted.headers) page.pushHeader(name, value);
    }
    return page;
  };
  // The enhanced submission and a data client reach the route as before: no
  // frame of their own.
  return (ctx) =>
    ctx.headers.get(ACTION_REQUEST_HEADER) || !asksForHtml(ctx.headers.get('Accept')) ? handler(ctx) : document(ctx);
}

/**
 * Whether an Accept header asks for HTML before JSON, as a browser's document
 * request does. A missing header, `*\/*` alone or JSON first keeps the data.
 */
export function asksForHtml(accept: string | null): boolean {
  if (!accept) return false;
  for (const part of accept.split(',')) {
    const semi = part.indexOf(';');
    const type = (semi >= 0 ? part.slice(0, semi) : part).trim().toLowerCase();
    if (type === 'text/html' || type === 'application/xhtml+xml') return true;
    if (type === 'application/json') return false;
  }
  return false;
}

/** The data an action returned, its status and the headers that go with it, or `undefined`. */
function submittedData(
  result: RouteHandlerResult | unknown,
): { result: DocumentActionResult; headers: [string, string][] } | undefined {
  if (result instanceof HttpResponse) {
    if (result.redirected) return undefined;
    const data = result.rawData();
    if (!isRecord(data)) return undefined;
    const headers = result.getHeaderEntries().filter(([name]) => !isBodyHeader(name));
    return { result: { data, status: result.status ?? 200 }, headers };
  }
  if (result instanceof Response || !isRecord(result)) return undefined;
  return { result: { data: result, status: 200 }, headers: [] };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/** Headers that describe the JSON body, which the page replaces. */
function isBodyHeader(name: string): boolean {
  const lower = name.toLowerCase();
  return lower === 'content-type' || lower === 'content-length' || lower === 'content-encoding' || lower === 'etag';
}
