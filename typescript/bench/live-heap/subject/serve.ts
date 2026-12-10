/**
 * The plain Bun server of the bench: one `GET /health` route answered by a
 * handler per request, as plain Bun answers it in the `api` bench.
 *
 * With `LIVE_HEAP_BALLAST=1`, it first imports `@putnami/application` and
 * `@putnami/database` and starts neither: the framework's modules sit in the
 * heap, nothing of them runs on the request path. That is the ballast.
 */
if (process.env['LIVE_HEAP_BALLAST'] === '1') {
  // Imported for their module graph only: nothing is called.
  const application = await import('@putnami/application');
  const database = await import('@putnami/database');
  (globalThis as Record<string, unknown>)['__liveHeapBallast'] = [application, database];
}

const server = Bun.serve({
  port: Number(process.env['PORT'] ?? 0),
  routes: {
    '/health': () => Response.json({ status: 'ok' }),
  },
  fetch: () => new Response('Not Found', { status: 404 }),
});

process.stdout.write(`listening ${server.port}\n`);

export {};
