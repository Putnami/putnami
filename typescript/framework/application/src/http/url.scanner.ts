/**
 * Whether a request reached the service over TLS: an `https` URL, or a
 * plaintext one whose `x-forwarded-proto` says https. Behind a
 * TLS-terminating proxy Bun receives the request over plain HTTP and rewrites
 * the URL to `http://...`, so the direct scheme is not authoritative: the hop
 * header carries the proxy's view of the client leg. This only upgrades the
 * perceived scheme (e.g. adds the cookie `Secure` flag), so a spoofed header
 * fails safe rather than open.
 */
export function securedRequest(url: string, headers: Headers | HeadersSource | undefined): boolean {
  return url.startsWith('https') || headersOf(headers)?.get('x-forwarded-proto') === 'https';
}

/**
 * What holds a request's headers, and builds them on their first read: a
 * request context. Bun builds every header of a request on the first read of
 * `req.headers`, so a reader that may not need them takes their holder.
 */
export interface HeadersSource {
  readonly headers: Headers;
}

function headersOf(headers: Headers | HeadersSource | undefined): Headers | undefined {
  return headers === undefined || headers instanceof Headers ? headers : headers.headers;
}

/**
 * Reads the parts of a request URL. It reads the request's headers only for
 * what the URL does not say, the forwarded scheme and the host of a relative
 * URL: given their holder, a request whose path or query alone is read never
 * builds them.
 */
export class UrlScanner {
  constructor(
    private url: string,
    private headers?: Headers | HeadersSource,
  ) {
    //
  }

  private _secured?: boolean;
  get secured() {
    if (this._secured !== undefined) {
      return this._secured;
    }

    this._secured = securedRequest(this.url, this.headers);
    return this._secured;
  }

  private _host?: string;
  get host() {
    if (this._host) {
      return this._host;
    }

    if (this.url.startsWith('http')) {
      const doubleSlashIndex = this.url.indexOf('//');
      if (doubleSlashIndex !== -1) {
        const pathStartIndex = this.url.indexOf('/', doubleSlashIndex + 2);
        if (pathStartIndex !== -1) {
          this._host = this.url.slice(doubleSlashIndex + 2, pathStartIndex);
        } else {
          // http://example.com (no trailing slash)
          const queryStartIndex = this.url.indexOf('?');
          if (queryStartIndex !== -1) {
            this._host = this.url.slice(doubleSlashIndex + 2, queryStartIndex);
          } else {
            this._host = this.url.slice(doubleSlashIndex + 2);
          }
        }
      }
    }

    if (!this._host) {
      const headers = headersOf(this.headers);
      this._host = headers?.get('host') || headers?.get('x-forwarded-host') || '';
    }

    return this._host;
  }

  private _domain?: string;
  get domain() {
    if (this._domain) {
      return this._domain;
    }

    this._domain = `http${this.secured ? 's' : ''}://${this.host}`;
    return this._domain;
  }

  private _pathname?: string;
  /**
   * The URL's path with its leading slash and without its query: the form
   * the router matches, read without slicing the URL again.
   */
  get pathname(): string {
    if (this._pathname === undefined) this._pathname = pathnameOf(this.url);
    return this._pathname;
  }

  private _path?: string;
  get path() {
    if (this._path !== undefined) {
      return this._path;
    }

    // Strip leading slash — callers expect bare path segments (e.g. 'test' not '/test')
    const pathname = this.pathname;
    this._path = pathname.startsWith('/') ? pathname.slice(1) : pathname;
    return this._path;
  }

  private _query?: string;
  get query() {
    if (this._query) {
      return this._query;
    }

    const queryIndex = this.url.indexOf('?');
    if (queryIndex !== -1) {
      this._query = this.url.slice(queryIndex);
    } else {
      this._query = '';
    }

    return this._query;
  }
}

/**
 * The path of a request URL with its leading slash and without its query,
 * as the router matches it: `/` for an absolute URL with no path.
 */
export function pathnameOf(url: string): string {
  let start = 0;
  // If absolute, skip scheme and host
  if (url.startsWith('http')) {
    const doubleSlashIndex = url.indexOf('//');
    if (doubleSlashIndex !== -1) {
      const nextSlash = url.indexOf('/', doubleSlashIndex + 2);
      // http://example.com and http://example.com?foo have the path /
      if (nextSlash === -1) return '/';
      start = nextSlash;
    }
  }
  const queryIndex = url.indexOf('?', start);
  const end = queryIndex === -1 ? url.length : queryIndex;
  return start === 0 && end === url.length ? url : url.slice(start, end);
}
