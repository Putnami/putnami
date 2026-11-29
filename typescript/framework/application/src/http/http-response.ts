import { getHttpStatusText } from './http-status.type';

/** Shared empty header list returned by {@link HttpResponse.rawHeaderEntries} to avoid per-call allocation. */
const EMPTY_HEADERS: readonly [string, string][] = [];

/** The init of a JSON response built with none: read by the constructor, never changed. */
const JSON_OK_INIT: ResponseInit = Object.freeze({ status: 200, statusText: undefined });

/** The header list of a JSON response built without headers: shared, never mutated (see `sharedHeaders`). */
const JSON_HEADERS: readonly [string, string][] = Object.freeze([
  Object.freeze(['Content-Type', 'application/json']) as unknown as [string, string],
]);

type XMLHttpRequestBodyInit = Blob | BufferSource | FormData | URLSearchParams | string;
type BodyInit = ReadableStream | XMLHttpRequestBodyInit;

type HeadersInit = Record<string, string> | [string, string][];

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

  /**
   * Whether {@link headers} is a list shared between responses, which a
   * header change copies first, as it copies a template's entries.
   */
  private sharedHeaders = false;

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
    if (Array.isArray(resInit?.headers)) {
      this.headers = resInit.headers.map(([k, v]) => [k, v]);
    } else if (typeof resInit?.headers === 'object') {
      this.headers = Object.entries(resInit?.headers || {}).map(([k, v]) => [k, v]);
    }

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
    return this.headers?.find(([n]) => n === name)?.[1];
  }

  getHeaders(name: string): string[] {
    return this.headers?.filter(([n]) => n === name).map(([_, v]) => v) || [];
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
      return new Response(this.bodyInit, {
        headers: this.headerTemplate,
        status,
        statusText: this.statusText || getHttpStatusText(status),
      });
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
      if (this.headers[i][0] !== name) {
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
    this.sharedHeaders = false;
    this.headerTemplate = template;
    return this;
  }

  /** Before a header change: copy shared template entries, or a shared list, and stop using the template. */
  private detachHeaderTemplate(): void {
    if (this.headerTemplate || this.sharedHeaders) {
      this.headerTemplate = undefined;
      this.sharedHeaders = false;
      this.headers = this.headers ? [...this.headers] : undefined;
    }
  }

  withStatus(status: number, statusText?: string): HttpResponse {
    const rh = new HttpResponse(this.bodyInit, {
      headers: this.headers,
      status,
      statusText: statusText || this.statusText,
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

  static json(data: unknown, init?: ResponseInit): HttpResponse {
    if (init?.headers === undefined) {
      const rh = new HttpResponse(
        JSON.stringify(data),
        init === undefined ? JSON_OK_INIT : { status: init.status ?? 200, statusText: init.statusText },
      );
      // The shared list, set directly: a header change copies it first.
      rh.headers = JSON_HEADERS as [string, string][];
      rh.sharedHeaders = true;
      rh._rawData = data;
      return rh;
    }
    const initHeaders = init?.headers;
    const merged: Record<string, string> = {};
    if (Array.isArray(initHeaders)) {
      for (const [k, v] of initHeaders) merged[k] = v;
    } else if (initHeaders) {
      Object.assign(merged, initHeaders);
    }
    merged['Content-Type'] = 'application/json';
    const rh = new HttpResponse(JSON.stringify(data), {
      status: 200,
      ...init,
      headers: merged,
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
