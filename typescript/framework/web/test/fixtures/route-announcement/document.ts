import type { HttpRequestContext, HttpResponse } from '@putnami/application';
// putnami:allow-import white-box: reads the source module, not the package entry
import { buildHttpContext } from '../../../../application/src/http/http-context.builder';
// putnami:allow-import white-box: reads the source module, not the package entry
import { runInContext } from '../../../../runtime/src/context/context.utils';
import RootHtml from '../../../src/ssr/default.html';
import { pageRenderer } from '../../../src/ssr/page.renderer';
import { announcedRoutes } from './app';

/** The document the page renderer sends for `/a`, with `/app.js` as its hydration script. */
export async function serverDocument(): Promise<string> {
  const handler = pageRenderer(
    () => announcedRoutes() as never,
    () => RootHtml,
    () => 'app.js',
    5000,
  );
  const ctx = Object.assign(buildHttpContext<HttpRequestContext>({ req: new Request('http://localhost/a') }), {
    params: {},
    statusCode: 0,
  }) as never;
  const response = (await runInContext(ctx, async () => await handler(ctx))) as HttpResponse;
  return await response.get().text();
}
