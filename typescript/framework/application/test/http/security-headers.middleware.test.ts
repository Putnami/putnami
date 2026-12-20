import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { HttpResponse } from '../../src/http/http-response';
import { keepsNoStateOf, middlewareFormOf } from '../../src/http/middleware-form';
import {
  CSP_NONCE_CONTEXT_KEY,
  CSP_POLICY_CONTEXT_KEY,
  CSP_SCRIPT_HASHES_CONTEXT_KEY,
  SecurityHeadersMiddleware,
} from '../../src/http/security-headers.middleware';

describe('SecurityHeadersMiddleware', () => {
  // Minimal context stub; `secured()` defaults to true (HTTPS) so HSTS is emitted.
  const ctx = (overrides: Record<string, unknown> = {}) => ({ secured: () => true, ...overrides }) as never;

  it('adds all default security headers', async () => {
    const middleware = SecurityHeadersMiddleware();
    const response = await middleware(ctx(), async () => new HttpResponse('ok'));

    expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
    expect(response?.getHeader('X-Frame-Options')).toBe('DENY');
    expect(response?.getHeader('Referrer-Policy')).toBe('strict-origin-when-cross-origin');
    expect(response?.getHeader('Strict-Transport-Security')).toBe('max-age=31536000; includeSubDomains');
    expect(response?.getHeader('X-XSS-Protection')).toBe('0');
    expect(response?.getHeader('Content-Security-Policy')).toContain("default-src 'self'");
    expect(response?.getHeader('Permissions-Policy')).toContain('camera=()');
  });

  specTest(
    'omits HSTS over a plaintext (insecure) request',
    {
      feature: 'typescript/http-services',
      requirement: 'secure-by-default',
      check: 'hsts-is-sent-only-over-https',
    },
    async () => {
      const middleware = SecurityHeadersMiddleware();
      const response = await middleware(ctx({ secured: () => false }), async () => new HttpResponse('ok'));

      expect(response?.getHeader('Strict-Transport-Security')).toBeUndefined();
      // The rest of the header suite is still applied.
      expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
      expect(response?.getHeader('Content-Security-Policy')).toContain("default-src 'self'");
    },
  );

  it('allows overriding specific headers', async () => {
    const middleware = SecurityHeadersMiddleware({
      frameOptions: 'SAMEORIGIN',
    });
    const response = await middleware(ctx(), async () => new HttpResponse('ok'));

    expect(response?.getHeader('X-Frame-Options')).toBe('SAMEORIGIN');
  });

  specTest(
    'does not overwrite headers already set by inner middleware',
    {
      feature: 'typescript/http-services',
      requirement: 'secure-by-default',
      check: 'a-header-the-handler-set-wins',
    },
    async () => {
      const middleware = SecurityHeadersMiddleware();
      const response = await middleware(
        ctx(),
        async () =>
          new HttpResponse('ok', {
            headers: {
              'Content-Security-Policy': "default-src 'self'; script-src 'self' https://cdn.example.com",
              'X-Frame-Options': 'SAMEORIGIN',
            },
          }),
      );

      expect(response?.getHeader('Content-Security-Policy')).toContain('https://cdn.example.com');
      expect(response?.getHeader('X-Frame-Options')).toBe('SAMEORIGIN');
      expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
    },
  );

  it('threads the request CSP nonce into the default policy', async () => {
    const middleware = SecurityHeadersMiddleware();
    const response = await middleware(ctx({ [CSP_NONCE_CONTEXT_KEY]: 'nonce-1' }), async () => new HttpResponse('ok'));

    expect(response?.getHeader('Content-Security-Policy')).toContain("script-src 'self' 'nonce-nonce-1'");
  });

  it('merges the request CSP nonce into an explicit policy override', async () => {
    const middleware = SecurityHeadersMiddleware({
      contentSecurityPolicy: "default-src 'self'; script-src 'self' https://cdn.example.com",
    });
    const response = await middleware(
      ctx({ [CSP_NONCE_CONTEXT_KEY]: 'nonce-1' }),
      async () =>
        new HttpResponse('ok', {
          headers: {
            'Content-Security-Policy': "default-src 'self'; script-src 'self' 'nonce-nonce-1'",
          },
        }),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe(
      "default-src 'self'; script-src 'self' https://cdn.example.com 'nonce-nonce-1'",
    );
  });

  it('adds the request script hashes to script-src after the nonce', async () => {
    const middleware = SecurityHeadersMiddleware();
    const response = await middleware(
      ctx({ [CSP_NONCE_CONTEXT_KEY]: 'nonce-1', [CSP_SCRIPT_HASHES_CONTEXT_KEY]: ["'sha256-AbC+/1=='"] }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toContain(
      "script-src 'self' 'nonce-nonce-1' 'sha256-AbC+/1=='",
    );
  });

  it('creates script-src from the sources of default-src when the policy has none', async () => {
    const middleware = SecurityHeadersMiddleware({
      contentSecurityPolicy: "default-src 'self' https://cdn.example.com",
    });
    const response = await middleware(
      ctx({ [CSP_SCRIPT_HASHES_CONTEXT_KEY]: ["'sha384-xyz'"] }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe(
      "default-src 'self' https://cdn.example.com; script-src 'self' https://cdn.example.com 'sha384-xyz'",
    );
  });

  it('allows only the script hashes under default-src none', async () => {
    const middleware = SecurityHeadersMiddleware({ contentSecurityPolicy: "default-src 'none'" });
    const response = await middleware(
      ctx({ [CSP_SCRIPT_HASHES_CONTEXT_KEY]: ["'sha384-xyz'"] }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe("default-src 'none'; script-src 'sha384-xyz'");
  });

  it('leaves a policy that restricts no script as it is', async () => {
    const middleware = SecurityHeadersMiddleware({ contentSecurityPolicy: "frame-ancestors 'none'" });
    const response = await middleware(
      ctx({ [CSP_NONCE_CONTEXT_KEY]: 'nonce-1', [CSP_SCRIPT_HASHES_CONTEXT_KEY]: ["'sha256-abc='"] }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe("frame-ancestors 'none'");
  });

  it('adds no hash to a policy that runs every inline script', async () => {
    const middleware = SecurityHeadersMiddleware({ contentSecurityPolicy: "script-src 'self' 'unsafe-inline'" });
    const response = await middleware(
      ctx({ [CSP_SCRIPT_HASHES_CONTEXT_KEY]: ["'sha256-abc='"] }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe("script-src 'self' 'unsafe-inline'");
  });

  it('adds the hashes to a policy whose unsafe-inline a hash already cancels', async () => {
    const middleware = SecurityHeadersMiddleware({
      contentSecurityPolicy: "script-src 'self' 'unsafe-inline' 'sha256-old='",
    });
    const response = await middleware(
      ctx({ [CSP_SCRIPT_HASHES_CONTEXT_KEY]: ["'sha256-abc='"] }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe(
      "script-src 'self' 'unsafe-inline' 'sha256-old=' 'sha256-abc='",
    );
  });

  it('adds only well-formed hash sources, once each', async () => {
    const middleware = SecurityHeadersMiddleware({
      contentSecurityPolicy: "script-src 'self' 'sha256-kept='",
    });
    const response = await middleware(
      ctx({
        [CSP_SCRIPT_HASHES_CONTEXT_KEY]: [
          "'sha256-kept='",
          "'unsafe-inline'",
          "'sha256-a'; script-src *",
          'sha256-unquoted=',
          42,
        ],
      }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe("script-src 'self' 'sha256-kept='");
  });

  it('ignores a script hashes slot that is not a list', async () => {
    const middleware = SecurityHeadersMiddleware({ contentSecurityPolicy: "script-src 'self'" });
    const response = await middleware(
      ctx({ [CSP_SCRIPT_HASHES_CONTEXT_KEY]: "'sha256-abc='" }),
      async () => new HttpResponse('ok'),
    );

    expect(response?.getHeader('Content-Security-Policy')).toBe("script-src 'self'");
  });

  it('allows disabling specific headers with false', async () => {
    const middleware = SecurityHeadersMiddleware({
      frameOptions: false,
      xssProtection: false,
    });
    const response = await middleware(ctx(), async () => new HttpResponse('ok'));

    expect(response?.getHeader('X-Frame-Options')).toBeUndefined();
    expect(response?.getHeader('X-XSS-Protection')).toBeUndefined();
    // Other headers should still be present
    expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
  });

  it('returns undefined when next returns undefined', async () => {
    const middleware = SecurityHeadersMiddleware();
    const response = await middleware(ctx(), async () => undefined);

    expect(response).toBeUndefined();
  });

  it('appends security headers alongside an existing Content-Type', async () => {
    const middleware = SecurityHeadersMiddleware();
    const response = await middleware(
      ctx(),
      async () => new HttpResponse('{}', { headers: { 'Content-Type': 'application/json' } }),
    );

    expect(response?.getHeader('Content-Type')).toBe('application/json');
    expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
    expect(response?.getHeader('Content-Security-Policy')).toBe("frame-ancestors 'none'");
  });

  specTest(
    'a JSON response carries only nosniff, frame-ancestors and HSTS',
    {
      feature: 'typescript/http-services',
      requirement: 'secure-by-default',
      check: 'a-json-response-carries-only-nosniff-and-frame-ancestors',
    },
    async () => {
      const middleware = SecurityHeadersMiddleware();
      for (const [contentType, secured] of [
        ['application/json', true],
        ['application/json', false],
        ['application/problem+json; charset=utf-8', true],
      ] as const) {
        const response = await middleware(ctx({ secured: () => secured }), async () =>
          contentType === 'application/json'
            ? HttpResponse.json({ ok: true })
            : new HttpResponse('{}', { headers: { 'Content-Type': contentType } }),
        );
        const expected: [string, string][] = [
          ['Content-Type', contentType],
          ['X-Content-Type-Options', 'nosniff'],
          ['Content-Security-Policy', "frame-ancestors 'none'"],
        ];
        if (secured) expected.push(['Strict-Transport-Security', 'max-age=31536000; includeSubDomains']);
        expect([...(response?.getHeaderEntries() ?? [])].sort()).toEqual(expected.sort());
        // The native response carries exactly the same headers.
        const native = response?.get();
        expect([...(native?.headers.entries() ?? [])].length).toBe(expected.length);
        expect(native?.headers.get('content-security-policy')).toBe("frame-ancestors 'none'");
      }
    },
  );

  it('keeps on a JSON response every header an option sets explicitly', async () => {
    const middleware = SecurityHeadersMiddleware({
      frameOptions: 'SAMEORIGIN',
      contentSecurityPolicy: "default-src 'none'",
      referrerPolicy: false,
    });
    const response = await middleware(ctx({ secured: () => false }), async () => HttpResponse.json({ ok: true }));

    expect(response?.getHeader('X-Frame-Options')).toBe('SAMEORIGIN');
    expect(response?.getHeader('Content-Security-Policy')).toBe("default-src 'none'");
    expect(response?.getHeader('Referrer-Policy')).toBeUndefined();
    expect(response?.getHeader('Permissions-Policy')).toBeUndefined();
    expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
  });

  it('copies the shared JSON header list before a later header change', async () => {
    const middleware = SecurityHeadersMiddleware();
    const first = await middleware(ctx({ secured: () => false }), async () => HttpResponse.json({ n: 1 }));
    first?.setHeader('X-Correlation-ID', 'abc');
    first?.pushHeader('Set-Cookie', 'a=1');

    const second = await middleware(ctx({ secured: () => false }), async () => HttpResponse.json({ n: 2 }));
    expect(second?.getHeader('X-Correlation-ID')).toBeUndefined();
    expect(second?.getHeaderEntries()).toHaveLength(3);

    const native = first?.get();
    expect(native?.headers.get('x-correlation-id')).toBe('abc');
    expect(native?.headers.get('set-cookie')).toBe('a=1');
    expect(native?.headers.get('x-content-type-options')).toBe('nosniff');
    expect(second?.get().headers.get('x-correlation-id')).toBeNull();
  });

  it('applies consistently across repeated requests on a shared instance', async () => {
    // The middleware precomputes its header set once at construction; ensure the
    // shared state is not mutated or leaked between requests.
    const middleware = SecurityHeadersMiddleware();
    const responses = await Promise.all([
      middleware(ctx(), async () => new HttpResponse('ok')),
      middleware(ctx(), async () => new HttpResponse('ok')),
      middleware(ctx(), async () => new HttpResponse('ok')),
    ]);

    for (const response of responses) {
      expect(response?.getHeader('X-Content-Type-Options')).toBe('nosniff');
      expect(response?.getHeader('Content-Security-Policy')).toContain("default-src 'self'");
      // Each request must yield exactly one of each header (no accumulation).
      const csp = response?.getHeaderEntries().filter(([n]) => n === 'Content-Security-Policy');
      expect(csp?.length).toBe(1);
    }
  });
});

describe('the Content-Security-Policy published for the page renderer', () => {
  const ctx = (slots: Record<string, unknown> = {}) => ({ secured: () => true, ...slots }) as Record<string, unknown>;

  it('publishes the document policy before the handler runs, in development', async () => {
    const middleware = SecurityHeadersMiddleware({ contentSecurityPolicy: "default-src 'self'; style-src 'self'" });
    const request = ctx();
    let seen: unknown;
    await middleware(request as never, async () => {
      seen = request[CSP_POLICY_CONTEXT_KEY];
      return new HttpResponse('<html></html>', { headers: { 'content-type': 'text/html' } });
    });
    expect(seen).toEqual({ policy: "default-src 'self'; style-src 'self'", forced: true });
  });

  it('keeps the innermost policy, unless an outer middleware forces its own', async () => {
    const run = async (outer: ReturnType<typeof SecurityHeadersMiddleware>) => {
      const inner = SecurityHeadersMiddleware();
      const request = ctx();
      let seen: { policy: string } | undefined;
      await outer(request as never, async () =>
        inner(request as never, async () => {
          seen = request[CSP_POLICY_CONTEXT_KEY] as { policy: string };
          return new HttpResponse('ok');
        }),
      );
      return seen?.policy;
    };
    expect(await run(SecurityHeadersMiddleware())).toContain("default-src 'self'; script-src 'self'");
    expect(await run(SecurityHeadersMiddleware({ contentSecurityPolicy: "default-src 'none'" }))).toBe(
      "default-src 'none'",
    );
  });

  specTest(
    'publishes no policy in production, through the same step as in development',
    {
      feature: 'typescript/web-development-csp-check',
      requirement: 'refused-head-resources-warn',
      check: 'the-production-security-headers-publish-no-policy',
    },
    async () => {
      const previous = process.env.NODE_ENV;
      process.env.NODE_ENV = 'production';
      let production: ReturnType<typeof SecurityHeadersMiddleware>;
      try {
        production = SecurityHeadersMiddleware();
      } finally {
        process.env.NODE_ENV = previous;
      }
      const development = SecurityHeadersMiddleware();
      // The same hooks and marks in both modes, so a production server keeps the route shape its build
      // generated: the shape reads each form's hooks and whether it keeps a state.
      const shape = (m: ReturnType<typeof SecurityHeadersMiddleware>) => {
        const form = middlewareFormOf(m);
        if (!form) throw new Error('no form');
        const hooks = (['passes', 'answer', 'enter', 'leave', 'fail'] as const).filter((h) => form[h] !== undefined);
        return { hooks, keepsNoState: keepsNoStateOf(form, [form]) };
      };
      expect(shape(production)).toEqual(shape(development));
      expect(shape(production).keepsNoState).toBe(true);
      const productionEnter = middlewareFormOf(production)?.enter;
      expect(typeof productionEnter).toBe('function');
      expect(typeof middlewareFormOf(development)?.enter).toBe('function');
      // In production it writes nothing on the request and returns nothing.
      const request = ctx();
      const before = Object.keys(request);
      expect(productionEnter?.(request as never)).toBeUndefined();
      expect(Object.keys(request)).toEqual(before);
      await production(request as never, async () => new HttpResponse('ok'));
      expect(request[CSP_POLICY_CONTEXT_KEY]).toBeUndefined();
      // A policy switched off publishes nothing either.
      const off = ctx();
      middlewareFormOf(SecurityHeadersMiddleware({ contentSecurityPolicy: false }))?.enter?.(off as never);
      expect(off[CSP_POLICY_CONTEXT_KEY]).toBeUndefined();
    },
  );
});
