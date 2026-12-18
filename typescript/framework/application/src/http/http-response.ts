import { getHttpStatusText } from './http-status.type';
import { JSON_HEADER_ENTRIES, JSON_HEADERS, sharedInit } from './response-init';

/** Shared empty header list returned by {@link HttpResponse.rawHeaderEntries} to avoid per-call allocation. */
const EMPTY_HEADERS: readonly [string, string][] = [];

/** The init of a response built with a status alone, by status: read by the constructor, never changed. */
const statusInits: ResponseInit[] = [];

/** The init carrying `status` alone, frozen and shared for a status from 0 to 999. */
function statusInit(status: number): ResponseInit {
  if (!Number.isInteger(status) || status < 0 || status > 999) return { status };
  let init = statusInits[status];
  if (init === undefined) {
    init = Object.freeze({ status });
    statusInits[status] = init;
  }
  return init;
}

/**
 * Whether two header names are the same name: HTTP compares them ignoring
 * ASCII case. Equal strings answer at once, and others are compared code by
 * code, so no lowercase copy is allocated.
 */
function sameHeaderName(a: string, b: string): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const x = a.charCodeAt(i);
    const y = b.charCodeAt(i);
    if (x === y) continue;
    // ASCII letters differ by 0x20 between cases.
    const lower = x | 0x20;
    if (lower !== (y | 0x20) || lower < 0x61 || lower > 0x7a) return false;
  }
  return true;
}

/**
 * The headers a fetch `Response` carries that describe its own connection or
 * its encoded size, not its content: the server writes its own.
 */
const CONNECTION_HEADERS = new Set([
  'connection',
  'keep-alive',
  'proxy-authenticate',
  'proxy-authorization',
  'proxy-connection',
  'te',
  'trailer',
  'transfer-encoding',
  'upgrade',
  'content-length',
]);

/**
 * The entries of any `HeadersInit`, a new list: the pairs of an array, the
 * entries of a `Headers`, each `Set-Cookie` apart as it was set, or those of a
 * plain object.
 */
function headerEntries(headers: HeadersInit): [string, string][] {
  if (Array.isArray(headers)) return headers.map(([k, v]): [string, string] => [k, v]);
  if (headers instanceof Headers) return [...headers];
  return Object.entries(headers);
}

type XMLHttpRequestBodyInit = Blob | BufferSource | FormData | URLSearchParams | string;
type BodyInit = ReadableStream | XMLHttpRequestBodyInit;

type HeadersInit = Headers | Record<string, string> | [string, string][];

interface ResponseInit {
  headers?: HeadersInit;
  status?: number;
  statusText?: string;
}

export class HttpResponse {
  private headers?: [string, string][];

  /**
   * A shared, prebuilt `Headers` holding exactly the entries of `headers`, set
   * by {@link useHeaderTemplate}. `get()` hands it to the native `Response`
   * instead of rebuilding the header list; any header change drops it.
   */
  private headerTemplate?: Headers;

  readonly status?;

  readonly statusText?: string;

  private readonly bodyInit?: BodyInit;

  private bodyUsed = false;

  /**
   * The original unserialized data passed to `HttpResponse.json()`.
   * Used by the gRPC plugin to encode binary protobuf directly,
   * avoiding a JSON stringify -> parse round-trip.
   */
  private _rawData?: unknown;

  constructor(bodyInit?: BodyInit, resInit?: ResponseInit) {
    this.status = resInit?.status;
    this.statusText = resInit?.statusText;
    if (resInit?.headers) this.headers = headerEntries(resInit.headers);

    this.bodyInit = bodyInit;
  }

  /**
   * Returns the original unserialized data if this response was created via
   * `HttpResponse.json()`. Returns `undefined` for non-JSON responses.
   */
  rawData(): unknown {
    return this._rawData;
  }

  get ok(): boolean {
    return !this.status || this.status < 300;
  }

  get redirected(): boolean {
    return !!this.status && this.status >= 300 && this.status < 400 && !!this.getHeader('Location');
  }

  copy(): HttpResponse {
    const rh = new HttpResponse(this.bodyInit, {
      headers: this.headers,
      status: this.status,
      statusText: this.statusText,
    });
    rh._rawData = this._rawData;
    return rh;
  }

  getHeader(name: string): string | undefined {
    return this.headers?.find(([n]) => sameHeaderName(n, name))?.[1];
  }

  getHeaders(name: string): string[] {
    return this.headers?.filter(([n]) => sameHeaderName(n, name)).map(([_, v]) => v) || [];
  }

  getHeaderEntries(): [string, string][] {
    return this.headers ? [...this.headers] : [];
  }

  /**
   * Internal, non-copying view of the header entries for hot paths (e.g. the
   * security-headers middleware). Callers MUST NOT mutate the returned array;
   * use {@link getHeaderEntries} when a defensive copy is required.
   */
  rawHeaderEntries(): readonly [string, string][] {
    return this.headers ?? EMPTY_HEADERS;
  }

  /** Returns the raw body init value (before Response construction). */
  getBodyInit(): BodyInit | undefined {
    return this.bodyInit;
  }

  get(): Response {
    if (this.bodyUsed) {
      throw new Error('response already built');
    }
    this.bodyUsed = true;

    if (this.headerTemplate) {
      const status = this.status || 200;
      // The template and its status share one frozen init across responses.
      if (!this.statusText) return new Response(this.bodyInit, sharedInit(this.headerTemplate, status));
      return new Response(this.bodyInit, { headers: this.headerTemplate, status, statusText: this.statusText });
    }

    if (this.redirected) {
      return new Response(undefined, {
        status: this.status,
        headers: [...(this.headers || [])],
      });
    }

    const status = this.status || 200;
    const statusText = this.statusText || getHttpStatusText(status);

    return new Response(this.bodyInit, {
      headers: this.headers || {},
      status,
      statusText,
    });
  }

  /**
   * Set a header, replacing any existing header with the same name.
   * Mutates in-place and returns `this` to allow chaining.
   */
  setHeader(name: string, value: string): HttpResponse {
    this.detachHeaderTemplate();
    if (!this.headers) {
      this.headers = [[name, value]];
      return this;
    }
    // Remove existing entries with this name, then append
    let writeIdx = 0;
    for (let i = 0; i < this.headers.length; i++) {
      if (!sameHeaderName(this.headers[i][0], name)) {
        this.headers[writeIdx] = this.headers[i];
        writeIdx++;
      }
    }
    this.headers.length = writeIdx;
    this.headers.push([name, value]);
    return this;
  }

  /**
   * Append a header value (allows duplicates).
   * Mutates in-place and returns `this` to allow chaining.
   */
  pushHeader(name: string, value: string): HttpResponse {
    this.detachHeaderTemplate();
    this.headers ??= [];
    this.headers.push([name, value]);
    return this;
  }

  /**
   * Replaces the headers with `entries`, which `template` holds prebuilt, so
   * the native `Response` reuses the template instead of building its header
   * list again. Both are shared between responses and never mutated: a later
   * header change works on a copy of `entries` and drops the template.
   * @internal
   */
  useHeaderTemplate(entries: readonly [string, string][], template: Headers): HttpResponse {
    this.headers = entries as [string, string][];
    this.headerTemplate = template;
    return this;
  }

  /** Before a header change: copy the shared template entries and stop using the template. */
  private detachHeaderTemplate(): void {
    if (this.headerTemplate) {
      this.headerTemplate = undefined;
      this.headers = this.headers ? [...this.headers] : undefined;
    }
  }

  withStatus(status: number, statusText?: string): HttpResponse {
    const rh = new HttpResponse(this.bodyInit, {
      headers: this.headers,
      status,
      // The reason phrase belongs to its status: another status takes its own.
      statusText: statusText || (status === this.status ? this.statusText : undefined),
    });
    rh._rawData = this._rawData;
    return rh;
  }

  withBody(bodyInit?: BodyInit): HttpResponse {
    return new HttpResponse(bodyInit, {
      headers: this.headers,
      status: this.status,
      statusText: this.statusText,
    });
  }

  /**
   * AMBIGUOUS = 300,
   * MOVED_PERMANENTLY = 301,
   * FOUND = 302,
   * SEE_OTHER = 303,
   * NOT_MODIFIED = 304,
   * TEMPORARY_REDIRECT = 307,
   * PERMANENT_REDIRECT = 308,
   */
  static redirect(url: string, status: 300 | 301 | 302 | 303 | 304 | 307 | 308 = 302): HttpResponse {
    return new HttpResponse(undefined, {
      status: status,
      headers: {
        Location: url,
      },
    });
  }

  /**
   * The answer a fetch `Response` gives: its status, its headers, each
   * `Set-Cookie` apart, and its body unread, so a streamed body streams as
   * it is produced. The response's body is handed over, not copied: read it
   * no more.
   *
   * The headers of its own connection and its `Content-Length` are left to
   * the server. A response `fetch()` received (its `url` is set) carries its
   * body decoded, as `fetch` decodes it by default, so its `Content-Encoding`
   * is left too: the body is answered as it is read.
   */
  static from(response: Response): HttpResponse {
    const fetched = response.url !== '';
    const headers: [string, string][] = [];
    for (const [name, value] of response.headers) {
      if (CONNECTION_HEADERS.has(name) || (fetched && name === 'content-encoding')) continue;
      headers.push([name, value]);
    }
    return new HttpResponse(response.body ?? undefined, { status: response.status, headers });
  }

  static json(data: unknown, init?: ResponseInit): HttpResponse {
    if (init?.headers == null && !init?.statusText) {
      const rh = new HttpResponse(JSON.stringify(data), statusInit(init?.status ?? 200));
      // The shared list and its prebuilt template: a header change copies the list first.
      rh.useHeaderTemplate(JSON_HEADER_ENTRIES, JSON_HEADERS);
      rh._rawData = data;
      return rh;
    }
    // The caller's headers, every one kept, but the JSON Content-Type wins.
    const headers = (init?.headers ? headerEntries(init.headers) : []).filter(
      ([k]) => !sameHeaderName(k, 'content-type'),
    );
    headers.push(['Content-Type', 'application/json']);
    const rh = new HttpResponse(JSON.stringify(data), {
      status: 200,
      ...init,
      headers,
    });
    rh._rawData = data;
    return rh;
  }

  static notFound(body?: unknown): HttpResponse {
    return HttpResponse.json(body ?? { error: 'Not Found' }, { status: 404 });
  }

  static unauthorized(body?: unknown): HttpResponse {
    return HttpResponse.json(body ?? { error: 'Unauthorized' }, { status: 401 });
  }

  static forbidden(body?: unknown): HttpResponse {
    return HttpResponse.json(body ?? { error: 'Forbidden' }, { status: 403 });
  }

  static internalServerError(body?: unknown): HttpResponse {
    return HttpResponse.json(body ?? { error: 'Internal Server Error' }, { status: 500 });
  }

  static badRequest(body?: unknown): HttpResponse {
    return HttpResponse.json(body ?? { error: 'Bad Request' }, { status: 400 });
  }

  static noContent(): HttpResponse {
    return new HttpResponse(undefined, { status: 204 });
  }
}

// ---------------------------------------------------------------------------
// Standalone factory functions
// ---------------------------------------------------------------------------

/** Create a JSON response. */
export function json(data: unknown, init?: ResponseInit): HttpResponse {
  return HttpResponse.json(data, init);
}

/** Create a 400 Bad Request response. Pass a body to include a JSON payload. */
export function badRequest(body?: unknown): HttpResponse {
  return HttpResponse.badRequest(body);
}

/** Create a 404 Not Found response. Pass a body to include a JSON payload. */
export function notFound(body?: unknown): HttpResponse {
  return HttpResponse.notFound(body);
}

/** Create a 401 Unauthorized response. Pass a body to include a JSON payload. */
export function unauthorized(body?: unknown): HttpResponse {
  return HttpResponse.unauthorized(body);
}

/** Create a 403 Forbidden response. Pass a body to include a JSON payload. */
export function forbidden(body?: unknown): HttpResponse {
  return HttpResponse.forbidden(body);
}

/** Create a 500 Internal Server Error response. Pass a body to include a JSON payload. */
export function internalServerError(body?: unknown): HttpResponse {
  return HttpResponse.internalServerError(body);
}

/** Create a 204 No Content response. */
export function noContent(): HttpResponse {
  return HttpResponse.noContent();
}
