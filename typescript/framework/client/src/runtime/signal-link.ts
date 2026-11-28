import type { ClientResponse } from './transport.type';

/**
 * One plain signal that aborts with the first of its sources to abort, with
 * that source's reason, until {@link release} detaches it from them.
 *
 * It stands in for `AbortSignal.any` on a call made while a request is
 * served. Bun keeps a signal `AbortSignal.any` builds, listeners included,
 * alive while one of its sources is alive and not aborted, and the served
 * request's signal, or a call's `AbortSignal.timeout`, outlives a call that
 * settles without aborting it: a listener on the combined signal that reaches
 * the served request then keeps the request alive. This link follows each
 * source through one listener (the link itself, as an event listener object)
 * that {@link release} removes once the call settles, so no source refers to
 * the call's signal afterwards.
 *
 * Keep it in step with its twin in `@putnami/application` (`src/http/signal-link.ts`), with
 * `LinkedAbortController` in `@putnami/application`
 * (`src/http/request-deadlines.ts`) and with `RenderLifetime` in
 * `@putnami/web` (`src/ssr/page.renderer.ts`): CONTRIBUTING.md, "Abort
 * signals on the request path", states the pattern they share.
 */
export class SignalLink {
  private readonly controller = new AbortController();
  private readonly sources: AbortSignal[];

  constructor(sources: ReadonlyArray<AbortSignal | undefined>) {
    this.sources = sources.filter((source): source is AbortSignal => source !== undefined);
    const aborted = this.sources.find((source) => source.aborted);
    if (aborted) {
      this.controller.abort(aborted.reason);
      this.sources = [];
      return;
    }
    for (const source of this.sources) source.addEventListener('abort', this, { once: true });
  }

  get signal(): AbortSignal {
    return this.controller.signal;
  }

  /** A source aborted: the link aborts with its reason and leaves the others. */
  handleEvent(event: Event): void {
    this.controller.abort((event.target as AbortSignal).reason);
    this.release();
  }

  /** The call settled: the link leaves its sources, unaborted. */
  release(): void {
    for (const source of this.sources) source.removeEventListener('abort', this);
    this.sources.length = 0;
  }
}

/**
 * Releases `link` once `response` is read: at once for a response whose body
 * the transport already read, and at the end of the body, its error or its
 * cancel for a streamed one, which still reads through the link's signal.
 */
export function releaseOnceRead<T>(response: ClientResponse<T>, link: SignalLink): ClientResponse<T> {
  const body = response.data;
  if (!(body instanceof ReadableStream)) {
    link.release();
    return response;
  }
  const reader = (body as ReadableStream<Uint8Array>).getReader();
  const data = new ReadableStream<Uint8Array>(
    {
      async pull(controller) {
        try {
          const item = await reader.read();
          if (item.done) {
            link.release();
            controller.close();
          } else {
            controller.enqueue(item.value);
          }
        } catch (error) {
          link.release();
          controller.error(error);
        }
      },
      async cancel(reason) {
        link.release();
        await reader.cancel(reason);
      },
    },
    { highWaterMark: 0 },
  );
  return { ...response, data: data as T };
}
