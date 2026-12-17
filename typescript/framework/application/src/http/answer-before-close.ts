/**
 * The answer of a request that closes its connection, kept from a reset.
 *
 * With `Connection: close`, Bun closes the socket as soon as it sent the
 * answer. When the server answered before it read the request's body (a
 * 403, a 413, a 400), the rest of the body is still unread: the kernel then
 * resets the connection, and a client that has not read the answer yet
 * loses it (macOS drops it). On a kept-alive connection, Bun reads the rest
 * of the body itself, to reach the next request. Go's `net/http` ends its
 * side of the connection and waits 500 ms before it closes.
 *
 * So, before Bun sends the answer of a request that closes its connection,
 * the server reads and drops the rest of its unread body, for
 * {@link CLOSE_LINGER_MS} at most: a body nothing read, and one the body
 * bound (`request-body-bound.ts`), a declared binary body's validation or a
 * gRPC message bound stopped reading ({@link stopReading}). A GET or a HEAD, and an
 * answer that carries the request's own body, are left as they are.
 */

/** How long the server reads the rest of an unread body before it closes: as long as Go's `net/http` waits. */
export const CLOSE_LINGER_MS = 500;

const nativeBody = Object.getOwnPropertyDescriptor(Request.prototype, 'body')?.get as
  | ((this: Request) => ReadableStream<Uint8Array> | null)
  | undefined;

/** Whether `connection`, a `Connection` field value, names the `close` option (RFC 9112 §9.6). */
export function namesClose(connection: string | null): boolean {
  if (connection === null) return false;
  for (const option of connection.split(',')) {
    if (option.trim().toLowerCase() === 'close') return true;
  }
  return false;
}

/**
 * The requests whose native body no reader of the request reaches any more:
 * the server refused it from its `Content-Length`, or its bound stopped
 * reading it on a request that closes its connection.
 */
const spareBodies = new WeakSet<Request>();

/** Marks the native body of `req` as one no reader of the request reaches any more. */
export function spareBody(req: Request): void {
  spareBodies.add(req);
}

/** The stream the readers of a request read in place of its body, when one stands for it. */
const shownBodies = new WeakMap<Request, ReadableStream<Uint8Array>>();

/**
 * Names `stream` as the body the readers of `req` read, such as a declared
 * binary body's bounded stream: an answer that carries it is an echo, and the
 * native body is left alone once a reader holds it.
 */
export function showBody(req: Request, stream: ReadableStream<Uint8Array>): void {
  shownBodies.set(req, stream);
}

/**
 * The native body of `req` the server may still read, and the bodies `req`
 * shows its readers: `req.body`, and the stream {@link showBody} named for
 * it. `null` when it has none, when something holds the native body, or when
 * a reader read or holds a body it shows.
 */
function unreadBody(
  req: Request,
): { shown: readonly ReadableStream<Uint8Array>[]; native: ReadableStream<Uint8Array> } | null {
  const native = nativeBody !== undefined ? nativeBody.call(req) : req.body;
  if (native === null || native.locked) return null;
  if (spareBodies.has(req)) return { shown: [], native };
  const body = req.body;
  if (body === null || body.locked || req.bodyUsed) return null;
  const named = shownBodies.get(req);
  if (named === undefined) return { shown: [body], native };
  if (named.locked) return null;
  return { shown: [body, named], native };
}

/**
 * Stops reading `body`, the body of `req`, through `reader` when one holds it.
 *
 * On a request that closes its connection, `body` the native body itself, the
 * reader is released and the rest of the body left to the server, which reads
 * it before it answers: a cancelled native body cannot be read again, and its
 * close would send a reset. Otherwise `reader`, else `body`, is cancelled: a
 * kept-alive connection reads the rest itself, and a stream that wraps the
 * native body, such as the body bound's, spares it from its own `cancel`.
 */
export function stopReading(
  req: Request,
  body: ReadableStream<Uint8Array>,
  reader?: ReadableStreamDefaultReader<Uint8Array>,
  reason?: unknown,
): Promise<void> {
  const native = nativeBody !== undefined ? nativeBody.call(req) : req.body;
  if (body === native && namesClose(req.headers.get('connection'))) {
    reader?.releaseLock();
    spareBody(req);
    return Promise.resolve();
  }
  return (reader ?? body).cancel(reason);
}

/** Reads `body` to its end and drops it, for {@link CLOSE_LINGER_MS} at most. */
async function drop(body: ReadableStream<Uint8Array>): Promise<void> {
  const reader = body.getReader();
  const timer = setTimeout(() => {
    reader.cancel().catch(() => {});
  }, CLOSE_LINGER_MS);
  try {
    // biome-ignore lint/performance/noAwaitInLoops: a stream reads one chunk after the other
    while (!(await reader.read()).done) {
      // The bytes are dropped: only the end of the body counts.
    }
  } catch {
    // A body the client stopped sending ends here: the answer goes as it is.
  } finally {
    clearTimeout(timer);
  }
}

/**
 * `response`, once the unread body of `req` was read, when it has one. An
 * answer that carries the request's own body (an echo) keeps it.
 */
function afterBody(req: Request, response: Response): Response | Promise<Response> {
  const body = unreadBody(req);
  if (body === null) return response;
  const answered = response.body;
  // An answer with no body carries no echo, even when the body it leaves was spared (`shown` is empty).
  if (answered !== null && (answered === body.native || body.shown.includes(answered))) return response;
  return drop(body.native).then(() => response);
}

/**
 * Whether the answer to `req` waits for its unread body: it closes its
 * connection, and its method carries a body. A GET or a HEAD, whose body has
 * no meaning (RFC 9110 §9.3.1), reads nothing here: the hot paths pay for no
 * header read and no promise step.
 */
function closesWithBody(req: Request): boolean {
  const method = req.method;
  return method !== 'GET' && method !== 'HEAD' && namesClose(req.headers.get('connection'));
}

/**
 * `handler`, whose answer to a request that closes its connection waits
 * until the rest of that request's unread body was read, for
 * {@link CLOSE_LINGER_MS} at most.
 */
export function answerBeforeClose<S>(
  handler: (req: Request, server: S) => Response | Promise<Response>,
): (req: Request, server: S) => Response | Promise<Response> {
  return (req, server) => {
    if (!closesWithBody(req)) return handler(req, server);
    const answer = handler(req, server);
    return answer instanceof Promise ? answer.then((response) => afterBody(req, response)) : afterBody(req, answer);
  };
}

/**
 * Wraps each handler of Bun's route `table` in place with
 * {@link answerBeforeClose}: a static `Response` stays as it is. The method
 * maps keep their identity, so a later edit of one reaches Bun.
 */
export function answerTableBeforeClose<S>(
  table: Record<
    string,
    | Response
    | ((req: Request, server: S) => Response | Promise<Response>)
    | Record<string, Response | ((req: Request, server: S) => Response | Promise<Response>)>
  >,
): void {
  for (const path of Object.keys(table)) {
    const value = table[path];
    if (typeof value === 'function') {
      table[path] = answerBeforeClose(value);
      continue;
    }
    if (value instanceof Response) continue;
    for (const method of Object.keys(value)) {
      const handler = value[method];
      if (typeof handler === 'function') value[method] = answerBeforeClose(handler);
    }
  }
}
