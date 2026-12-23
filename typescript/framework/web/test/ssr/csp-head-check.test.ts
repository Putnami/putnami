import { describe, expect, it, mock } from 'bun:test';
import { CSP_POLICY_CONTEXT_KEY, type HttpRequestContext } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import type { StaticContext } from '../../src/shared/router/static-handler';
import { SsrDocumentHelper } from '../../src/client/document/document-ssr.helper';
import {
  blockedHeadResources,
  cspHeadCheck,
  headResources,
  warnRefusedHeadResources,
} from '../../src/ssr/csp-head-check';
import { wrapInHtmlDocument } from '../../src/ssr/page.renderer';

const DEFAULT_POLICY =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'";
const PAGE = 'https://app.example.com/docs';

const routerContext = (): StaticContext => ({
  basename: '/',
  location: { pathname: '/docs', search: '', hash: '', state: null, key: 'default' },
  matches: [],
  loaderData: {},
  actionData: null,
  errors: null,
  statusCode: 200,
  loaderHeaders: {},
  actionHeaders: {},
});

/** A React server stream with nothing to read, already ready. */
const emptyStream = () =>
  ({
    allReady: Promise.resolve(),
    getReader: () => ({ read: async () => ({ done: true, value: undefined }), cancel: async () => undefined }),
    cancel: async () => undefined,
  }) as never;

const origins = (policy: string, links: Parameters<typeof headResources>[0], page = PAGE) =>
  blockedHeadResources(policy, headResources(links, [], 'nonce'), page).map((b) => `${b.governing} ${b.origin}`);

describe('head resources against a Content-Security-Policy', () => {
  it('refuses a third-party stylesheet, font and icon under the default policy, and allows the page origin', () => {
    expect(
      origins(DEFAULT_POLICY, [
        { rel: 'stylesheet', href: 'https://fonts.googleapis.com/css2?family=Inter' },
        { rel: 'preload', as: 'font', href: 'https://fonts.gstatic.com/inter.woff2' },
        { rel: 'icon', href: 'https://cdn.example.net/favicon.png' },
        { rel: 'stylesheet', href: '/assets/app.css' },
        { rel: 'icon', href: 'data:image/png;base64,AAAA' },
        { rel: 'preconnect', href: 'https://fonts.gstatic.com' },
        { rel: 'canonical', href: 'https://elsewhere.example.org/docs' },
      ]),
    ).toEqual([
      'style-src https://fonts.googleapis.com',
      'font-src https://fonts.gstatic.com',
      'img-src https://cdn.example.net',
    ]);
  });

  it('reads host, wildcard, scheme and path sources, and default-src when the directive is absent', () => {
    const links = [
      { rel: 'stylesheet', href: 'https://a.cdn.example.com/x.css' },
      { rel: 'stylesheet', href: 'https://static.example.org/css/site.css' },
      { rel: 'stylesheet', href: 'https://static.example.org/other.css' },
      { rel: 'stylesheet', href: 'http://insecure.example.org/x.css' },
    ];
    expect(origins("style-src 'self' *.cdn.example.com https://static.example.org/css/", links)).toEqual([
      'style-src https://static.example.org',
      'style-src http://insecure.example.org',
    ]);
    expect(origins("default-src 'self' https:", links)).toEqual(['default-src http://insecure.example.org']);
    expect(origins("default-src *; style-src 'none'", links.slice(0, 1))).toEqual([
      'style-src https://a.cdn.example.com',
    ]);
    expect(origins("frame-ancestors 'none'", links)).toEqual([]);
  });

  it('reads the element directive first, then the kind directive, then default-src', () => {
    const font = [{ rel: 'stylesheet', href: 'https://fonts.googleapis.com/css2?family=Inter' }];
    expect(origins("style-src 'self'; style-src-elem 'self' https://fonts.googleapis.com", font)).toEqual([]);
    expect(origins("style-src 'self' https://fonts.googleapis.com; style-src-elem 'self'", font)).toEqual([
      'style-src-elem https://fonts.googleapis.com',
    ]);
    expect(origins("default-src 'self'", font)).toEqual(['default-src https://fonts.googleapis.com']);
  });

  it("lets 'self' take the secure upgrade of an http page", () => {
    const links = [
      { rel: 'stylesheet', href: 'https://localhost/a.css' },
      { rel: 'stylesheet', href: 'https://localhost:8443/b.css' },
    ];
    expect(origins("style-src 'self'", links, 'http://localhost/docs')).toEqual(['style-src https://localhost:8443']);
  });

  it('checks a script by its origin only when the page writes it without the nonce', () => {
    const scripts = [{ src: 'https://cdn.example.net/widget.js' }];
    expect(headResources([], scripts, 'nonce')).toEqual([]);
    expect(blockedHeadResources(DEFAULT_POLICY, headResources([], scripts, undefined), PAGE)).toEqual([
      {
        element: 'script',
        url: 'https://cdn.example.net/widget.js',
        directive: 'script-src',
        origin: 'https://cdn.example.net',
        governing: 'script-src',
      },
    ]);
  });

  it('reads the policy the security headers published on the request, and nothing without one', () => {
    const ctx = { req: new Request(PAGE), route: '/docs' } as unknown as HttpRequestContext;
    expect(cspHeadCheck(ctx)).toBeUndefined();
    (ctx as unknown as Record<string, unknown>)[CSP_POLICY_CONTEXT_KEY] = { policy: DEFAULT_POLICY, forced: false };
    expect(cspHeadCheck(ctx)).toEqual({ policy: DEFAULT_POLICY, pageUrl: PAGE, route: '/docs' });
  });
});

describe('the page renderer in development', () => {
  specTest(
    'warns once per route and origin of a head stylesheet the page policy refuses',
    {
      feature: 'typescript/web-development-csp-check',
      requirement: 'refused-head-resources-warn',
      check: 'a-head-resource-the-policy-refuses-warns-once-in-development',
    },
    async () => {
      const logger = { warn: mock((_message: string) => undefined), error: mock(() => undefined) };
      const render = async (route: string, policy = DEFAULT_POLICY) => {
        const docHelper = new SsrDocumentHelper({}, 'nonce');
        docHelper.addStyle({ href: 'https://fonts.googleapis.com/css2?family=Inter' });
        docHelper.addLink({ rel: 'stylesheet', href: '/assets/app.css' });
        const readable = await wrapInHtmlDocument(emptyStream(), docHelper, {
          release: () => {},
          context: routerContext(),
          hydrateScript: 'hydrate.js',
          nonce: 'nonce',
          logger,
          cspCheck: { policy, pageUrl: `https://app.example.com${route}`, route },
        });
        return new Response(readable).text();
      };

      const html = await render('/csp-check-a');
      await render('/csp-check-a');
      await render('/csp-check-b');
      await render('/csp-check-c', "default-src 'self'");

      // The page still links the stylesheet: the warning only says the browser will refuse it.
      expect(html).toContain('https://fonts.googleapis.com/css2?family=Inter');
      const font = 'https://fonts.googleapis.com/css2?family=Inter';
      const block = (route: string, fix: string) =>
        [
          `Content-Security-Policy: the browser will not load what ${route} names in its head`,
          `  link ${font}: ${fix}`,
          '  The policy is set in react({ securityHeaders: { contentSecurityPolicy } }) or http({ securityHeaders });',
          "  the fonts and images of a refused stylesheet need font-src and img-src too: see @putnami/web's doc/configuration.md",
        ].join('\n');
      expect(logger.warn.mock.calls.map(([message]) => message)).toEqual([
        block('/csp-check-a', 'add https://fonts.googleapis.com to style-src'),
        block('/csp-check-b', 'add https://fonts.googleapis.com to style-src'),
        block(
          '/csp-check-c',
          'add a style-src directive that lists the sources of default-src and https://fonts.googleapis.com',
        ),
      ]);
    },
  );

  specTest(
    'logs the refusals of one page as one block with a line per origin',
    {
      feature: 'typescript/web-development-csp-check',
      requirement: 'refused-head-resources-warn',
      check: 'the-refusals-of-a-page-are-one-block-set-apart',
    },
    () => {
      const warn = mock((_message: string) => undefined);
      const check = { policy: DEFAULT_POLICY, pageUrl: PAGE, route: '/csp-check-block' };
      const resources = headResources(
        [
          { rel: 'stylesheet', href: 'https://cdnjs.cloudflare.com/icons.css' },
          { rel: 'stylesheet', href: 'https://cdnjs.cloudflare.com/theme.css' },
          { rel: 'icon', href: 'https://static.example.org/icon.png' },
        ],
        [],
        'nonce',
      );
      warnRefusedHeadResources(check, resources, { warn });
      warnRefusedHeadResources(check, resources, { warn });
      expect(warn).toHaveBeenCalledTimes(1);
      expect(warn.mock.calls[0]?.[0].split('\n').slice(1, 3)).toEqual([
        '  link https://cdnjs.cloudflare.com/icons.css: add https://cdnjs.cloudflare.com to style-src',
        '  link https://static.example.org/icon.png: add https://static.example.org to img-src',
      ]);
    },
  );

  it('checks nothing without a published policy', async () => {
    const logger = { warn: mock((_message: string) => undefined), error: mock(() => undefined) };
    const docHelper = new SsrDocumentHelper({}, 'nonce');
    docHelper.addStyle({ href: 'https://fonts.googleapis.com/css2?family=Roboto' });
    const readable = await wrapInHtmlDocument(emptyStream(), docHelper, {
      release: () => {},
      context: routerContext(),
      hydrateScript: 'hydrate.js',
      nonce: 'nonce',
      logger,
    });
    await new Response(readable).text();
    expect(logger.warn).not.toHaveBeenCalled();
  });
});
