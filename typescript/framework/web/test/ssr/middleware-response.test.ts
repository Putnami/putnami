import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { application, HttpPlugin } from '@putnami/application';
import { resolve } from 'node:path';
import { layout } from '../../src/ssr/layout';
import { middleware } from '../../src/ssr/middleware';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

// The page side of typescript/native-responses#middleware-response-answers-as-returned, which the
// application tests prove for the server and endpoint middlewares.
const refusal = () => Response.json({ error: 'teapot' }, { status: 418, headers: { 'X-Refused-By': 'middleware' } });

describe('a page or layout middleware that returns a fetch Response', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  let stop: () => Promise<void>;
  let origin: string;

  beforeAll(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0 });
    const reactApp = new ReactApplication(createMockReactConfig(), new HttpPlugin());
    const guard = middleware()
      .use(async () => refusal())
      .build();
    reactApp.reactPage('/page', {
      page: {
        default: page()
          .use(async () => refusal())
          .render(() => 'page'),
      },
    });
    reactApp.reactLayout('/guarded', {
      layout: {
        default: layout()
          .use(guard.handler)
          .render(() => null),
      },
    });
    reactApp.reactPage('/guarded/page', { page: { default: () => 'guarded' } });
    root.merge(reactApp.getHttpPlugin());
    const app = application().use(root);
    await app.start();
    origin = `http://localhost:${root.getServer()?.port}`;
    stop = () => app.stop();
  });

  afterAll(async () => {
    await stop();
  });

  for (const path of ['/page', '/guarded/page']) {
    it(`answers its status, headers and body at ${path}`, async () => {
      const res = await fetch(`${origin}${path}`, { headers: { Accept: 'text/html' } });
      expect(res.status).toBe(418);
      expect(res.headers.get('x-refused-by')).toBe('middleware');
      // The security headers middleware of the server reads it as any other answer.
      expect(res.headers.get('x-content-type-options')).toBe('nosniff');
      expect(await res.json()).toEqual({ error: 'teapot' });
    });
  }
});
