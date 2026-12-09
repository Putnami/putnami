import { describe, expect, it } from 'bun:test';
import { HttpResponse } from '@putnami/application';
import { HttpException, NotFoundException } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import React from 'react';
import { useRouteError } from '../../src/client/bindings/route-data';
import type { RouteObject } from '../../src/shared/router.types';
import { Style } from '../../src/client/document/style';
import { CsrfInput } from '../../src/client/form/csrf-input';
import { NotFoundErrorBoundary } from '../../src/ssr/error-boundaries';
import { loaderHandler } from '../../src/ssr/handlers';
import { loaderErrorData } from '../../src/ssr/loader-exceptions';
import { renderToReadableStream } from 'react-dom/server';
import {
  DeferredBoundaryError,
  inlineDeferredBoundaries,
  renderStaticDocument,
  STATIC_STREAM_OPTIONS,
} from '../../src/ssr/static-render';
import { isStaticRenderViolation } from '../../src/ssr/static';

function Page() {
  return React.createElement('main', null, 'hello static');
}

describe('renderStaticDocument', () => {
  specTest(
    'renders a route to a complete zero-JS HTML document',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'island-hydration',
      check: 'a-static-route-renders-a-zero-javascript-document',
    },
    async () => {
      const routes: RouteObject[] = [{ path: '/', element: React.createElement(Page) }];
      const result = await renderStaticDocument({ routes, route: '/', pathname: '/' });

      expect(result.status).toBe(200);
      expect(result.html).toContain('<!DOCTYPE html>');
      expect(result.html).toContain('hello static');
      expect(result.html).toContain('<div id="root">');
      // Zero JS: no hydration bootstrap, no hydration data script.
      expect(result.html).not.toContain('hydrate.main');
      expect(result.html).not.toContain('__staticRouterHydrationData');
      expect(result.html).not.toContain('<script type="module"');
    },
  );

  specTest(
    'renders no CSRF token: one prerendered document serves every visitor',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'cache-isolation',
      check: 'a-static-page-carries-no-csrf-token',
    },
    async () => {
      function FormPage() {
        return React.createElement('form', { method: 'post' }, React.createElement(CsrfInput));
      }
      const routes: RouteObject[] = [{ path: '/', element: React.createElement(FormPage) }];

      const result = await renderStaticDocument({ routes, route: '/', pathname: '/' });

      expect(result.html).toContain('<form method="post">');
      expect(result.html).not.toContain('_csrf');
    },
  );

  it('bakes static loader data into the HTML', async () => {
    function DataPage() {
      // Read loader data via the static router context.
      return React.createElement('p', null, 'data page');
    }
    const routes: RouteObject[] = [
      {
        path: '/',
        id: 'root',
        element: React.createElement(DataPage),
        loader: loaderHandler(() => ({ value: 42 })),
      },
    ];
    const result = await renderStaticDocument({ routes, route: '/', pathname: '/' });
    expect(result.html).toContain('data page');
    expect(result.status).toBe(200);
  });

  specTest(
    'throws StaticRenderViolation when a loader reads request data',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'explicit-render-mode',
      check: 'a-static-render-that-reads-request-data-raises-a-violation',
    },
    async () => {
      const routes: RouteObject[] = [
        {
          path: '/',
          id: 'root',
          element: React.createElement(Page),
          loader: loaderHandler((ctx) => ({ u: (ctx as unknown as { user: unknown }).user })),
        },
      ];

      let caught: unknown;
      try {
        await renderStaticDocument({ routes, route: '/dash', pathname: '/' });
      } catch (e) {
        caught = e;
      }
      expect(isStaticRenderViolation(caught)).toBe(true);
    },
  );

  specTest(
    'renders the not-found page with 404 when a static loader throws NotFoundException',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'static-loader-status',
      check: 'a-static-loader-http-exception-renders-its-own-status',
    },
    async () => {
      const routes: RouteObject[] = [
        {
          path: '/',
          id: 'root',
          element: React.createElement(Page),
          errorElement: React.createElement(NotFoundErrorBoundary, {
            notFoundElement: React.createElement('p', null, 'Page not found'),
          }),
          children: [
            {
              path: 'posts/:slug',
              loader: loaderHandler(() => {
                throw new NotFoundException('no such post');
              }),
              element: React.createElement('article', null, 'Post'),
            },
          ],
        },
      ];
      const result = await renderStaticDocument({ routes, route: '/posts/:slug', pathname: '/posts/gone' });

      expect(result.status).toBe(404);
      expect(result.html).toContain('Page not found');
      expect(result.html).not.toContain('Post');
    },
  );

  for (const status of [400, 500]) {
    it(`gives the boundary the loader error projection for a ${status} built on an Error`, async () => {
      const exception = () => new HttpException(new Error('relation secret_x does not exist'), status);
      function ErrorData() {
        const error = useRouteError() as { data?: unknown };
        return React.createElement('pre', { id: 'error-data' }, JSON.stringify(error.data));
      }
      const routes: RouteObject[] = [
        {
          path: '/',
          loader: loaderHandler(() => {
            throw exception();
          }),
          element: React.createElement(Page),
          errorElement: React.createElement(ErrorData),
        },
      ];
      const result = await renderStaticDocument({ routes, route: '/', pathname: '/' });
      const html = result.html;

      expect(result.status).toBe(status);
      const rendered = /<pre id="error-data">([^<]*)<\/pre>/.exec(html)?.[1] ?? '';

      expect(JSON.parse(rendered.replaceAll('&quot;', '"'))).toEqual(loaderErrorData(exception()));
      expect(html).not.toContain('secret_x');
    });
  }

  const thrown: [string, () => unknown, number, unknown][] = [
    [
      'an unexpected Error, whatever the build mode',
      () => new Error('db secret'),
      500,
      { statusCode: 500, error: 'Internal Server Error', message: 'Internal Server Error' },
    ],
    ['a thrown HttpResponse', () => HttpResponse.json({ reason: 'gone' }, { status: 410 }), 410, { reason: 'gone' }],
    ['a thrown web Response', () => Response.json({ reason: 'gone' }, { status: 410 }), 410, { reason: 'gone' }],
  ];
  for (const [shape, build, status, data] of thrown) {
    it(`prebuilds ${shape} as its loader endpoint answers it`, async () => {
      function ErrorData() {
        const error = useRouteError() as { data?: unknown };
        return React.createElement('pre', { id: 'error-data' }, JSON.stringify(error.data));
      }
      const routes: RouteObject[] = [
        {
          path: '/',
          loader: () => {
            throw build();
          },
          element: React.createElement(Page),
          errorElement: React.createElement(ErrorData),
        },
      ];
      const result = await renderStaticDocument({ routes, route: '/', pathname: '/' });
      const rendered = /<pre id="error-data">([^<]*)<\/pre>/.exec(result.html)?.[1] ?? '';

      expect(result.status).toBe(status);
      expect(JSON.parse(rendered.replaceAll('&quot;', '"'))).toEqual(data);
      expect(result.html).not.toContain('db secret');
      expect(result.html).not.toContain('bodyInit');
    });
  }

  specTest(
    'captures AsyncLocalStorage document-helper head contributions (Style) in the static head',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'ssr-response',
      check: 'a-lazy-head-contribution-reaches-the-rendered-head',
    },
    async () => {
      function HeadPage() {
        // The Style helper registers via documentHelper() (AsyncLocalStorage), so
        // it only reaches the head when the render runs inside the request context.
        Style({ children: '.docs-island{display:block}' });
        return React.createElement('main', null, 'with head');
      }
      const routes: RouteObject[] = [{ path: '/', element: React.createElement(HeadPage) }];
      const result = await renderStaticDocument({ routes, route: '/', pathname: '/' });

      expect(result.html).toContain('with head');
      expect(result.html).toMatch(/<style[^>]*>\.docs-island\{display:block\}<\/style>/);
      // It lands in the <head>, not the body.
      expect(result.html.split('</head>')[0]).toContain('.docs-island{display:block}');
    },
  );

  it('renders a large boundary that resolves after the shell in order, with no reveal script', async () => {
    // Past React's progressive chunk size (12,800 bytes), a completed boundary is
    // outlined behind a template placeholder unless the render keeps it in order.
    // The fallback is not empty: the splice of an outlined boundary missed such a
    // placeholder and left the fallback in the page.
    const rows = Array.from({ length: 1000 }, (_, i) => React.createElement('li', { key: i }, `Item ${i}`));
    const Rows = React.lazy(async () => ({ default: () => React.createElement('ul', null, rows) }));
    function LazyPage() {
      return React.createElement(
        'main',
        null,
        React.createElement(React.Suspense, { fallback: 'loading' }, React.createElement(Rows)),
        React.createElement('footer', null, 'end'),
      );
    }
    const routes: RouteObject[] = [{ path: '/', element: React.createElement(LazyPage) }];

    const result = await renderStaticDocument({ routes, route: '/', pathname: '/' });

    expect(result.html).toContain('Item 999');
    expect(result.html.indexOf('Item 999')).toBeLessThan(result.html.indexOf('<footer>'));
    expect(result.html).not.toContain('<template id="B:');
    expect(result.html).not.toContain('hidden id="S:');
    expect(result.html).not.toContain('$RC');
    expect(result.html).not.toContain('loading');
  });

  it('streams a large boundary that resolves after the shell in order, before any splice', async () => {
    // With an empty fallback the splice alone would restore the order: read React's own output.
    const rows = Array.from({ length: 1000 }, (_, i) => React.createElement('li', { key: i }, `Item ${i}`));
    const Rows = React.lazy(async () => ({ default: () => React.createElement('ul', null, rows) }));
    const tree = React.createElement(
      'main',
      null,
      React.createElement(React.Suspense, { fallback: null }, React.createElement(Rows)),
      React.createElement('footer', null, 'end'),
    );

    const stream = await renderToReadableStream(tree, STATIC_STREAM_OPTIONS);
    await stream.allReady;
    const html = await new Response(stream).text();

    expect(html).not.toContain('<template id="B:');
    expect(html.indexOf('Item 999')).toBeLessThan(html.indexOf('<footer>'));
  });

  it('injects head and body extras', async () => {
    const routes: RouteObject[] = [{ path: '/', element: React.createElement(Page) }];
    const result = await renderStaticDocument({
      routes,
      route: '/',
      pathname: '/',
      headExtra: '<link rel="stylesheet" href="/x.css">',
      bodyExtra: '<script src="/island.js"></script>',
    });
    expect(result.html).toContain('<link rel="stylesheet" href="/x.css"></head>');
    expect(result.html).toContain('<script src="/island.js"></script></body>');
  });
});

describe('inlineDeferredBoundaries', () => {
  it('inlines an out-of-order Suspense boundary into its placeholder', () => {
    // React streams a boundary that resolves after the shell as a template
    // placeholder plus a trailing hidden block, spliced by an inline script.
    const html =
      '<div id="shell">' +
      '<div class="c"><!--$--><!--$?--><template id="B:0"></template><!--/$--><!--/$--></div>' +
      '<footer>F</footer>' +
      '</div>' +
      '<div hidden id="S:0"><main><h1>Hi</h1></main></div>' +
      '<script>$RB=[];$RV=function(a){};</script>' +
      '<script>$RC("B:0","S:0")</script>';

    const out = inlineDeferredBoundaries(html);

    // No streaming artifacts remain.
    expect(out).not.toContain('hidden id="S:0"');
    expect(out).not.toContain('<template id="B:0"');
    expect(out).not.toContain('$RC');
    expect(out).not.toContain('$RB');
    // The content is spliced in-order (before the footer) and appears once.
    expect(out).toContain('<main><h1>Hi</h1></main>');
    expect(out.indexOf('<main>')).toBeLessThan(out.indexOf('<footer>'));
    expect(out.match(/<main>/g)?.length).toBe(1);
  });

  it('handles nested boundaries and nested divs within the content', () => {
    const html =
      '<section><!--$?--><template id="B:0"></template><!--/$--></section>' +
      '<div hidden id="S:0"><div class="wrap"><!--$?--><template id="B:1"></template><!--/$--></div></div>' +
      '<div hidden id="S:1"><p>deep</p></div>' +
      '<script>$RC("B:0","S:0")</script><script>$RC("B:1","S:1")</script>';

    const out = inlineDeferredBoundaries(html);

    expect(out).toContain('<div class="wrap">');
    expect(out).toContain('<p>deep</p>');
    expect(out).not.toContain('<template id="B:');
    expect(out).not.toContain('hidden id="S:');
    expect(out).not.toContain('$RC');
    expect(out.match(/<p>deep<\/p>/g)?.length).toBe(1);
  });

  it('replaces a placeholder and its fallback with the content', () => {
    const html =
      '<main><!--$?--><template id="B:0"></template><p>loading</p><!--/$--><footer>F</footer></main>' +
      '<div hidden id="S:0"><img src="/a.png"></div>' +
      '<script>$RC("B:0","S:0")</script>';

    const out = inlineDeferredBoundaries(html);

    expect(out).toBe('<main><!--$--><img src="/a.png"><!--/$--><footer>F</footer></main>');
  });

  it('fails when a placeholder is left after the splice', () => {
    // No hidden segment holds the content of B:0: the page would show its fallback.
    const html = '<main><!--$?--><template id="B:0"></template>loading<!--/$--></main>';

    expect(() => inlineDeferredBoundaries(html)).toThrow(DeferredBoundaryError);
  });

  it('leaves a template id written as raw HTML alone', () => {
    const html = '<main><template id="B:7"></template>text</main>';
    expect(inlineDeferredBoundaries(html)).toBe(html);
  });

  /** React's output for `children`, read once every boundary resolved. */
  async function reactOutput(children: React.ReactNode): Promise<string> {
    const stream = await renderToReadableStream(React.createElement('main', null, children), STATIC_STREAM_OPTIONS);
    await stream.allReady;
    return new Response(stream).text();
  }

  /** A boundary React outlines whatever the chunk size: an eager image inside a view transition. */
  function suspenseyBoundary(fallback: React.ReactNode, content: (img: React.ReactNode) => React.ReactNode) {
    const Lazy = React.lazy(async () => ({
      default: () => content(React.createElement('img', { src: '/a.png', alt: '' })),
    }));
    // The React 19.3 runtime exports ViewTransition; its types do not declare it yet.
    const { ViewTransition } = React as unknown as { ViewTransition: React.ComponentType<React.PropsWithChildren> };
    return React.createElement(
      ViewTransition,
      null,
      React.createElement(React.Suspense, { fallback }, React.createElement(Lazy)),
    );
  }

  it('inlines an outlined boundary whose fallback holds a boundary of its own', async () => {
    const fallback = React.createElement(React.Suspense, { fallback: 'inner' }, React.createElement('p', null, 'wait'));
    const html = await reactOutput(suspenseyBoundary(fallback, (img) => img));
    expect(html).toContain('<template id="B:');

    const out = inlineDeferredBoundaries(html);

    expect(out).toContain('<img src="/a.png"');
    expect(out).not.toContain('wait');
    expect(out).not.toContain('<template id="B:');
    expect(out).not.toContain('id="S:');
    expect(out).not.toContain('$RC');
  });

  it('reads no markup inside a script of an outlined boundary', async () => {
    const jsonLd = React.createElement('script', { type: 'application/ld+json' }, '{"name":"</div><!--/$-->"}');
    const html = await reactOutput(suspenseyBoundary('wait', (img) => React.createElement('div', null, jsonLd, img)));
    expect(html).toContain('<template id="B:');

    const out = inlineDeferredBoundaries(html);

    expect(out).toContain('{"name":"</div><!--/$-->"}</script><img src="/a.png"');
    expect(out).not.toContain('wait');
    expect(out).not.toContain('id="S:');
  });

  it('leaves an in-order page whose script holds the pending marker as it is', async () => {
    const script = React.createElement('script', null, 'const marker = \'<!--$?--><template id="B:0"></template>\';');
    const html = await reactOutput(React.createElement('div', null, script, 'text'));

    expect(inlineDeferredBoundaries(html)).toBe(html);
  });

  it('fails on a boundary whose content contains the boundary itself', () => {
    const html =
      '<main><!--$?--><template id="B:0"></template><!--/$--></main>' +
      '<div hidden id="S:0"><p><!--$?--><template id="B:0"></template><!--/$--></p></div>';

    expect(() => inlineDeferredBoundaries(html)).toThrow(DeferredBoundaryError);
  });

  it('reads an element whose name starts with script as an element', async () => {
    const runner = React.createElement('script-runner', null, 'run');
    const before = await reactOutput(
      React.createElement(
        'div',
        null,
        runner,
        suspenseyBoundary(runner, (img) => React.createElement('p', null, img)),
      ),
    );
    expect(before).toContain('<template id="B:');

    const out = inlineDeferredBoundaries(before);

    expect(out).toMatch(/<p[^>]*><img src="\/a.png"/);
    expect(out).not.toMatch(/<script[\s>]/);
    expect(out).not.toContain('id="S:');

    // Between two outlined boundaries, the second keeps its content.
    const two = await reactOutput(
      React.createElement(
        'div',
        null,
        suspenseyBoundary('first', (img) => React.createElement('p', { className: 'one' }, img)),
        runner,
        suspenseyBoundary('second', (img) => React.createElement('p', { className: 'two' }, img)),
      ),
    );
    const both = inlineDeferredBoundaries(two);
    expect(both).toMatch(/<p class="one"[^>]*><img/);
    expect(both).toMatch(/<p class="two"[^>]*><img/);
    expect(both).not.toMatch(/<script[\s>]/);
    expect(both).not.toContain('id="S:');
  });

  it('skips raw text in any letter case, a script closed with attributes and a CDATA section', () => {
    const html =
      '<main><!--$?--><template id="B:0"></template>wait<!--/$--></main>' +
      '<div hidden id="S:0"><div><SCRIPT>"</div>"</SCRIPT><script>"</div>"</script/x>' +
      '<svg><![CDATA[ </div> ]]></svg>done</div></div>' +
      '<script>$RC("B:0","S:0")</script>';

    const out = inlineDeferredBoundaries(html);

    expect(out).toBe(
      '<main><!--$--><div><SCRIPT>"</div>"</SCRIPT><script>"</div>"</script/x><svg><![CDATA[ </div> ]]></svg>done</div><!--/$--></main>',
    );
  });

  it('skips a noscript holding markup inside an outlined boundary', async () => {
    const noscript = React.createElement('noscript', {
      // biome-ignore lint/security/noDangerouslySetInnerHtml: the raw markup a page can put in a noscript
      dangerouslySetInnerHTML: { __html: '<img src="/n.png"></div>' },
    });
    const html = await reactOutput(
      React.createElement(
        'div',
        null,
        suspenseyBoundary('wait', (img) => React.createElement('article', null, img, noscript)),
        React.createElement('footer', null, 'foot'),
      ),
    );
    expect(html).toContain('<template id="B:');

    const out = inlineDeferredBoundaries(html);

    expect(out).toMatch(
      /<article[^>]*><img src="\/a.png"[^>]*><noscript><img src="\/n.png"><\/div><\/noscript><\/article><!--\/\$--><footer>foot<\/footer>/,
    );
    expect(out).not.toContain('id="S:');
  });

  it('ends a segment at its own tag name only, in any letter case', () => {
    const html =
      '<table><tbody><!--$?--><template id="B:0"></template><!--/$--></tbody></table>' +
      '<main><!--$?--><template id="B:1"></template><!--/$--></main>' +
      '<table hidden><tbody id="S:0"><tr><td><video><track src="t"/></video></td></tr></tbody></table>' +
      '<div hidden id="S:1"><divx>a</divx><DIV>x</DIV ></div>';

    expect(inlineDeferredBoundaries(html)).toBe(
      '<table><tbody><!--$--><tr><td><video><track src="t"/></video></td></tr><!--/$--></tbody></table>' +
        '<main><!--$--><divx>a</divx><DIV>x</DIV ><!--/$--></main>',
    );
  });

  it('fails on a pending boundary whose markers do not balance', () => {
    // A fallback that holds a raw opening marker cannot be told from the page.
    const html =
      '<main><!--$?--><template id="B:0"></template><!--$-->wait<!--/$--></main>' +
      '<div hidden id="S:0"><p>content</p></div>';

    expect(() => inlineDeferredBoundaries(html)).toThrow(DeferredBoundaryError);
  });

  it('inlines an outlined boundary written in a table body', async () => {
    const row = (img: React.ReactNode) => React.createElement('tr', null, React.createElement('td', null, img));
    const table = React.createElement(
      'table',
      null,
      React.createElement(
        'tbody',
        null,
        suspenseyBoundary(React.createElement('tr', null, React.createElement('td', null, 'wait')), row),
      ),
    );
    const html = await reactOutput(table);
    expect(html).toContain('<table hidden><tbody id="S:');

    const out = inlineDeferredBoundaries(html);

    expect(out).toMatch(/<tbody><!--\$--><tr[^>]*><td><img src="\/a.png"[^>]*><\/td><\/tr><!--\/\$--><\/tbody>/);
    expect(out).not.toContain('wait');
    expect(out).not.toContain('hidden');
    expect(out).not.toContain('$RC');
  });

  it('leaves shell-only HTML (no deferred boundaries) untouched', () => {
    const html = '<main>hello world</main>';
    expect(inlineDeferredBoundaries(html)).toBe(html);
  });
});
