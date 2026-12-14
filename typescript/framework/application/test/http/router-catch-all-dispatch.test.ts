import { afterEach, describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { application } from '../../src/application';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { http } from '../../src/http/http.plugin';
import { servedByFetch } from '../../src/http/native-endpoints';

describe('A catch-all route served through the JS router', () => {
  const stops: (() => Promise<void> | void)[] = [];
  afterEach(async () => {
    while (stops.length > 0) await stops.pop()?.();
  });

  specTest(
    'reads the rest of the path on every call, the calls a fallthrough makes included',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-catch-all-route-answers-with-the-rest-of-the-path-before-its-plain-match',
    },
    async () => {
      const calls: string[] = [];
      const plugin = http({ port: 0 });
      plugin.get(
        '/docs/*',
        servedByFetch((ctx: HttpRequestContext) => {
          const rest = ctx.params?.['*'];
          calls.push(`catch-all ${rest}`);
          return rest === 'missing' ? undefined : { from: 'catch-all', rest };
        }),
      );
      plugin.get(
        '/docs/[slug]',
        servedByFetch((ctx: HttpRequestContext) => {
          const slug = ctx.params?.['slug'];
          calls.push(`slug ${slug}`);
          return slug === 'x' || slug === 'missing' ? undefined : { from: 'slug' };
        }),
      );
      const app = application().use(plugin);
      await app.start();
      stops.push(() => app.stop());
      const port = plugin.getServer()?.port as number;

      expect(await (await fetch(`http://127.0.0.1:${port}/docs/x`)).json()).toEqual({ from: 'catch-all', rest: 'x' });
      expect(calls).toEqual(['slug x', 'catch-all x']);

      // When the catch-all falls through, its plain match runs it again, with the same rest.
      calls.length = 0;
      await fetch(`http://127.0.0.1:${port}/docs/missing`);
      expect(calls).toEqual(['slug missing', 'catch-all missing', 'catch-all missing']);
    },
  );
});
