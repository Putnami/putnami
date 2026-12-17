/**
 * The front of the dev server: the one port the browser opens when a project
 * has a development client.
 *
 * It serves the development client through Bun's own dev server (an HTML
 * import with hot updates), puts that client in place of the production
 * hydrate script in every page, proxies every other request and WebSocket
 * upgrade to the served child, and keeps an events channel open to each page.
 * It runs at dev time only: a production request never reaches this module.
 */
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import type { Server, ServerWebSocket } from 'bun';
import { DEV_PAGE_SCRIPT, DEV_PAGE_SCRIPT_PATH } from './dev-page-script';

/** Where a generate hook describes the development client, relative to the project. */
export const DEV_CLIENT_MANIFEST = join('.gen', 'putnami-dev', 'client.json');
/** The path of the events channel. */
export const DEV_EVENTS_PATH = '/_putnami/dev/events';
/** The path the development client's HTML import is served on. */
export const DEV_CLIENT_PATH = '/_putnami/dev/client';
/** How often an open events channel says it is still there. */
const KEEPALIVE_MS = 15_000;

/** What a generate hook writes to `.gen/putnami-dev/client.json`. */
export interface DevClientManifest {
  /** The HTML file whose module script is the development client, relative to the manifest. */
  html: string;
  /** The `src` of the module script each page loads in production, which the development client replaces. */
  replaces: string;
}

/** Where a generate hook lists the stylesheets it built, by a key that outlives their hashed names. */
export const DEV_STYLESHEETS = join('.gen', 'putnami-dev', 'stylesheets.json');

/** The stylesheets a project's generation listed, by key; none when it lists none. */
export function readDevStylesheets(projectRoot: string): Record<string, string> {
  const file = join(projectRoot, DEV_STYLESHEETS);
  if (!existsSync(file)) return {};
  try {
    const parsed = JSON.parse(readFileSync(file, 'utf8')) as unknown;
    if (!parsed || typeof parsed !== 'object') return {};
    return Object.fromEntries(
      Object.entries(parsed as Record<string, unknown>).filter(
        (entry): entry is [string, string] => typeof entry[1] === 'string',
      ),
    );
  } catch {
    return {};
  }
}

/** The development client a project's generation wrote, or none. */
export function readDevClient(projectRoot: string): { html: string; replaces: string } | undefined {
  const manifest = join(projectRoot, DEV_CLIENT_MANIFEST);
  if (!existsSync(manifest)) return undefined;
  const parsed = JSON.parse(readFileSync(manifest, 'utf8')) as Partial<DevClientManifest>;
  if (typeof parsed.html !== 'string' || typeof parsed.replaces !== 'string') {
    throw new Error(`${manifest} must name the client's html and the script it replaces`);
  }
  return { html: resolve(dirname(manifest), parsed.html), replaces: parsed.replaces };
}

/**
 * A message the events channel carries to the open page.
 *
 * - `server`: the restarted server answers; the page revalidates its loaders.
 * - `error`: a cycle failed or the server stopped; the page shows the error.
 * - `recovered`: the error is gone; the page clears it.
 * - `stylesheet`: the stylesheet served at `href` changed, or replaces the one
 *   served at `previous` (a hashed name); the page swaps that stylesheet alone. Sent by whatever bundles stylesheets, through
 *   {@link DevFront.broadcast}.
 * - `reload`: nothing can be applied in place; the page reloads.
 */
export type DevEvent =
  | { type: 'server' }
  | { type: 'error'; error: DevError }
  | { type: 'recovered' }
  | { type: 'stylesheet'; href: string; previous?: string }
  | { type: 'reload' };

/**
 * An error the page shows: what failed, where, and how to fix it when known.
 * It carries the members of a framework mistake (code, message, fix, docs,
 * file, line) when the error reports one.
 */
export interface DevError {
  /** Stable identifier, `<area>.<mistake>`, when known. */
  code?: string;
  message: string;
  /** The file, relative to the project, when the error names one. */
  file?: string;
  line?: number;
  column?: number;
  /** What to do about it, when known. */
  fix?: string;
  /** The URL of a page that explains it. */
  docs?: string;
  /** Text the failing step printed, for context. */
  detail?: string;
  /** The other mistakes the same check found, each with its own file and fix. */
  also?: readonly DevError[];
}

export interface DevFrontOptions {
  port: number;
  /** The development client's HTML file. */
  html: string;
  /** The `src` of the page script the development client replaces. */
  replaces: string;
  /**
   * Resolves to the port the child claimed it listens on once no cycle runs;
   * undefined when no child serves. The front forwards to no other port.
   */
  target: () => Promise<number | undefined>;
  /**
   * Given the port that refused a request, resolves once the child claimed a
   * port again, as it does after Bun's watch restarted it; false when it will not.
   */
  listening?: (refused: number) => Promise<boolean>;
  /** Answers a request no child can take. */
  unavailable: () => Response;
  /** The event a page that opens the events channel receives first, when there is one. */
  current?: () => DevEvent | undefined;
}

interface SocketData {
  /** The connection to the child, open before the browser's upgrade is answered. */
  upstream: WebSocket;
  /** What the child sent before the browser's socket opened. */
  early: Array<string | Uint8Array<ArrayBuffer>>;
  open: boolean;
}

/** Request headers the front does not forward: Bun sets its own, and the child answers identity bytes. */
const HOP_HEADERS = ['connection', 'keep-alive', 'upgrade', 'accept-encoding', 'transfer-encoding'];
/** How long a WebSocket upgrade waits for the child to accept it. */
const UPSTREAM_OPEN_MS = 10_000;

/**
 * `policy` with what Bun's dev client needs: it loads each hot update as a
 * `blob:` module script. Only a page the front serves in development gets it.
 */
export function allowHotUpdates(policy: string): string {
  const directives = policy.split(';').map((directive) => directive.trim());
  const names = directives.map((directive) => directive.split(/\s+/)[0]?.toLowerCase());
  const targets = ['script-src-elem', 'script-src'].filter((name) => names.includes(name));
  if (targets.length === 0 && names.includes('default-src')) targets.push('default-src');
  return directives
    .map((directive, index) =>
      targets.includes(names[index] ?? '') && !/\sblob:(\s|$)/.test(directive) ? `${directive} blob:` : directive,
    )
    .filter(Boolean)
    .join('; ');
}

export class DevFront {
  private server: Server<SocketData> | undefined;
  private readonly channels = new Set<ReadableStreamDefaultController<Uint8Array>>();
  private keepalive: ReturnType<typeof setInterval> | undefined;
  private readonly encoder = new TextEncoder();

  constructor(private readonly options: DevFrontOptions) {}

  get port(): number {
    return this.server?.port ?? this.options.port;
  }

  async start(): Promise<void> {
    const client = (await import(this.options.html)).default;
    this.server = Bun.serve<SocketData>({
      port: this.options.port,
      // An events channel stays open as long as the page.
      idleTimeout: 0,
      development: { hmr: true, console: false },
      routes: { [DEV_CLIENT_PATH]: client },
      fetch: (request, server) => this.fetch(request, server),
      websocket: {
        open: (ws) => this.relay(ws),
        message: (ws, message) => {
          ws.data.upstream.send(typeof message === 'string' ? message : new Uint8Array(message));
        },
        close: (ws) => ws.data.upstream.close(),
      },
    });
    this.keepalive = setInterval(() => this.write(': keepalive\n\n'), KEEPALIVE_MS);
  }

  async stop(): Promise<void> {
    if (this.keepalive) clearInterval(this.keepalive);
    for (const channel of this.channels) {
      try {
        channel.close();
      } catch {
        // Already closed by the page.
      }
    }
    this.channels.clear();
    await this.server?.stop(true);
    this.server = undefined;
  }

  /** Sends `event` to every open page. */
  broadcast(event: DevEvent): void {
    this.write(`data: ${JSON.stringify(event)}\n\n`);
  }

  private write(text: string): void {
    const bytes = this.encoder.encode(text);
    for (const channel of this.channels) {
      try {
        channel.enqueue(bytes);
      } catch {
        this.channels.delete(channel);
      }
    }
  }

  private async fetch(request: Request, server: Server<SocketData>): Promise<Response | undefined> {
    const url = new URL(request.url);
    if (url.pathname === DEV_EVENTS_PATH) return this.events();
    if (url.pathname === DEV_PAGE_SCRIPT_PATH) {
      return new Response(DEV_PAGE_SCRIPT, {
        headers: { 'content-type': 'text/javascript; charset=utf-8', 'cache-control': 'no-store' },
      });
    }
    if (request.headers.get('upgrade')?.toLowerCase() === 'websocket') return this.upgrade(request, url, server);
    return this.proxy(request, url, server);
  }

  /**
   * Opens the connection to the child first, then answers the browser's
   * upgrade with the subprotocol the child chose.
   */
  private async upgrade(request: Request, url: URL, server: Server<SocketData>): Promise<Response | undefined> {
    const port = await this.options.target();
    if (port === undefined) return this.options.unavailable();
    const headers: Record<string, string> = {};
    for (const [name, value] of request.headers) {
      if (!name.startsWith('sec-websocket-') && !HOP_HEADERS.includes(name)) headers[name] = value;
    }
    Object.assign(headers, forwarded(request, url, server));
    const protocols = (request.headers.get('sec-websocket-protocol') ?? '')
      .split(',')
      .map((protocol) => protocol.trim())
      .filter(Boolean);
    const data: SocketData = {
      upstream: new WebSocket(`ws://127.0.0.1:${port}${url.pathname}${url.search}`, {
        headers,
        protocols,
      } as unknown as string[]),
      early: [],
      open: false,
    };
    const { upstream } = data;
    upstream.binaryType = 'arraybuffer';
    const opened = await new Promise<boolean>((done) => {
      const timer = setTimeout(() => done(false), UPSTREAM_OPEN_MS);
      upstream.onopen = () => {
        clearTimeout(timer);
        done(true);
      };
      upstream.onerror = () => {
        clearTimeout(timer);
        done(false);
      };
    });
    if (!opened) {
      upstream.close();
      return new Response('the server refused the WebSocket upgrade', { status: 502 });
    }
    upstream.onmessage = (event) => {
      const message = typeof event.data === 'string' ? event.data : new Uint8Array(event.data as ArrayBuffer);
      if (!data.open) data.early.push(message);
    };
    const upgraded = server.upgrade(request, {
      data,
      headers: upstream.protocol ? { 'Sec-WebSocket-Protocol': upstream.protocol } : undefined,
    });
    if (upgraded) return undefined;
    upstream.close();
    return new Response('WebSocket upgrade failed', { status: 400 });
  }

  private events(): Response {
    let opened: ReadableStreamDefaultController<Uint8Array> | undefined;
    const stream = new ReadableStream<Uint8Array>({
      start: (controller) => {
        opened = controller;
        this.channels.add(controller);
        controller.enqueue(this.encoder.encode('retry: 500\n\n'));
        const current = this.options.current?.();
        if (current) controller.enqueue(this.encoder.encode(`data: ${JSON.stringify(current)}\n\n`));
      },
      cancel: () => {
        if (opened) this.channels.delete(opened);
      },
    });
    return new Response(stream, {
      headers: { 'content-type': 'text/event-stream', 'cache-control': 'no-store', connection: 'keep-alive' },
    });
  }

  private async proxy(request: Request, url: URL, server: Server<SocketData>): Promise<Response> {
    const port = await this.options.target();
    if (port === undefined) return this.options.unavailable();
    const headers = new Headers(request.headers);
    for (const name of HOP_HEADERS) headers.delete(name);
    // The child sees the host the browser asked for: origin checks and absolute links hold.
    headers.set('host', url.host);
    for (const [name, value] of Object.entries(forwarded(request, url, server))) headers.set(name, value);
    const body = request.method === 'GET' || request.method === 'HEAD' ? undefined : await request.arrayBuffer();
    const forward = (to: number): Promise<Response> =>
      fetch(`http://127.0.0.1:${to}${url.pathname}${url.search}`, {
        method: request.method,
        headers,
        body,
        redirect: 'manual',
        decompress: false,
      } as RequestInit);
    let response: Response;
    try {
      response = await forward(port);
    } catch {
      // Bun's watch restarts the child in place: its port is closed until the
      // reload claims one again, which can be another.
      if (!(await this.options.listening?.(port))) return this.options.unavailable();
      const claimed = await this.options.target();
      if (claimed === undefined) return this.options.unavailable();
      try {
        response = await forward(claimed);
      } catch {
        return this.options.unavailable();
      }
    }
    if (!response.headers.get('content-type')?.includes('text/html')) return response;
    return this.withClient(response, request.method === 'HEAD');
  }

  /**
   * The page with the development client in place of the production hydrate
   * script. A page that loads no client, such as a static page, gets the
   * events channel script instead, so an edit reloads it and an error shows.
   */
  private async withClient(response: Response, head: boolean): Promise<Response> {
    const headers = new Headers(response.headers);
    const policy = headers.get('content-security-policy');
    if (policy) headers.set('content-security-policy', allowHotUpdates(policy));
    // The client's URL changes with the dev server: a cached page would load a stale one.
    headers.set('cache-control', 'no-store');
    if (head) return new Response(null, { status: response.status, statusText: response.statusText, headers });
    const client = await this.client();
    if (client && !client.src) {
      // The client does not build: Bun's error page shows why, and reloads
      // the page once the file is fixed. The page itself would hydrate nothing.
      await response.body?.cancel();
      return new Response(client.page, {
        status: 500,
        headers: { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' },
      });
    }
    const src = client?.src;
    const replaces = this.options.replaces;
    let replaced = false;
    // A strict policy permits a script by its nonce: the page's own, else the policy's.
    let nonce: string | null = policyNonce(policy);
    const rewritten = new HTMLRewriter()
      .on('script', {
        element(element) {
          nonce ??= element.getAttribute('nonce');
          if (!src || element.getAttribute('src') !== replaces) return;
          replaced = true;
          element.setAttribute('src', src);
          element.setAttribute('data-bun-dev-server-script', '');
        },
      })
      // Only a whole document gets the script: a fragment has no body.
      .on('body', {
        element(element) {
          element.onEndTag((end) => {
            if (replaced) return;
            const attribute = nonce ? ` nonce="${nonce.replace(/[^A-Za-z0-9+/=_-]/g, '')}"` : '';
            end.before(`<script type="module"${attribute} src="${DEV_PAGE_SCRIPT_PATH}"></script>`, { html: true });
          });
        },
      })
      .transform(new Response(response.body, { status: response.status, headers: response.headers }));
    headers.delete('content-length');
    return new Response(rewritten.body, { status: response.status, statusText: response.statusText, headers });
  }

  /**
   * The URL Bun's dev server serves the development client at, or the page it
   * answers when the client does not build. The URL changes with each update
   * the dev server applies, so each page asks for it.
   */
  private async client(): Promise<{ src?: string; page: string } | undefined> {
    if (!this.server) return undefined;
    try {
      const res = await fetch(`http://127.0.0.1:${this.server.port}${DEV_CLIENT_PATH}`);
      const page = await res.text();
      if (!res.ok) return { page };
      const src = /<script[^>]*\ssrc="([^"]+)"/.exec(page)?.[1];
      return src ? { src, page } : undefined;
    } catch {
      return undefined;
    }
  }

  /** Relays the child's side of an upgraded socket to the browser. */
  private relay(ws: ServerWebSocket<SocketData>): void {
    const { upstream } = ws.data;
    ws.data.open = true;
    for (const message of ws.data.early.splice(0)) ws.send(message);
    upstream.onmessage = (event) => {
      ws.send(typeof event.data === 'string' ? event.data : new Uint8Array(event.data as ArrayBuffer));
    };
    // 1005 and 1006 say no code was sent: they cannot be sent on.
    upstream.onclose = (event) =>
      ws.close(event.code === 1005 || event.code === 1006 ? 1000 : event.code, event.reason);
    upstream.onerror = () => ws.close(1011, 'the server closed the connection');
    if (upstream.readyState !== WebSocket.OPEN) ws.close(1011, 'the server closed the connection');
  }
}

/** The headers that tell the child who asked: the browser's address, scheme and host. */
function forwarded(request: Request, url: URL, server: Server<SocketData>): Record<string, string> {
  const headers: Record<string, string> = {
    'x-forwarded-proto': url.protocol.replace(/:$/, ''),
    'x-forwarded-host': url.host,
  };
  // The browser's own address: what a client wrote in the header is not trusted.
  const address = server.requestIP(request)?.address;
  if (address) headers['x-forwarded-for'] = forwardedAddress(address);
  return headers;
}

/**
 * The address a proxy forwards for a peer: an IPv4-mapped IPv6 address
 * (`::ffff:a.b.c.d`, what a dual-stack socket reports for an IPv4 peer) as its
 * IPv4 form, any other address as it is.
 */
export function forwardedAddress(address: string): string {
  const mapped = /^::ffff:(\d{1,3}(?:\.\d{1,3}){3})$/i.exec(address);
  return mapped?.[1] ?? address;
}

/** The nonce a policy permits scripts with, if it names one. */
function policyNonce(policy: string | null): string | null {
  return policy ? (/'nonce-([^']+)'/.exec(policy)?.[1] ?? null) : null;
}
