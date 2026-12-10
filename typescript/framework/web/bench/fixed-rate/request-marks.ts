/**
 * Preload for the served process: writes one line `R` to stderr, synchronously,
 * when a request reaches `Bun.serve`'s `fetch`, and one line `E` when its
 * handler's response is ready. React renders a page's shell before that
 * response exists, so what is left after `E` is writing the stream. With `BUN_JSC_logGC=1`, JSC
 * writes its collections to the same descriptor, so the two interleave in the
 * order they happened and `gc-overlap.ts` can tell which requests arrived
 * during a collection.
 *
 * Run:  BUN_JSC_logGC=1 bun --preload <this file> src/serve.ts 2> server.log
 */

import { writeSync } from 'node:fs';

type ServeOptions = { fetch?: (this: unknown, request: Request, server: unknown) => unknown };

const serve = Bun.serve;
(Bun as unknown as { serve: (options: ServeOptions) => unknown }).serve = (options: ServeOptions) => {
  const fetch = options.fetch;
  if (typeof fetch === 'function') {
    options.fetch = function (this: unknown, request: Request, server: unknown) {
      writeSync(2, 'R\n');
      const response = fetch.call(this, request, server);
      if (response instanceof Promise) {
        return response.then((value) => {
          writeSync(2, 'E\n');
          return value;
        });
      }
      writeSync(2, 'E\n');
      return response;
    };
  }
  return (serve as unknown as (options: ServeOptions) => unknown)(options);
};
