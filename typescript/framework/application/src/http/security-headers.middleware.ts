import { shouldExposeErrorStack } from '@putnami/runtime';
import { requestSecured } from './http-context.builder';
import type { HttpRequestContext } from './http-context.type';
import type { HttpMiddleware } from './http-middleware.type';
import type { HttpResponse } from './http-response';
import { skipsSecurityHeaders, skipsSecurityHeadersAt } from './minimal.util';
import { markEnterKeepsNothing, markFixedJsonAnswer, markPassesAtRoute, middlewareFromForm } from './middleware-form';
import { actsOnRoutes } from './route-scope';
import { markBodilessSecurityHeaders } from './security-headers-bodiless';

export const CSP_NONCE_CONTEXT_KEY = 'cspNonce';

/**
 * Request-context key of the `'sha256-<base64>'` sources of the inline
 * scripts a response carries without a nonce, such as a page served from its
 * prerender. The CSP header adds each well-formed one to `script-src`.
 */
export const CSP_SCRIPT_HASHES_CONTEXT_KEY = 'cspScriptHashes';

/**
 * Request-context key of the Content-Security-Policy the security headers
 * apply to a document response, published before the handler runs, in
 * development only, so a page renderer can warn of a head resource the policy
 * refuses. Its value is a {@link PublishedCspPolicy}.
 */
export const CSP_POLICY_CONTEXT_KEY = 'cspPolicy';

/** The policy the security headers publish on a request in development. */
export interface PublishedCspPolicy {
  /** The policy, without the script sources the response adds, such as its nonce. */
  policy: string;
  /** Whether the option was set explicitly: the policy then replaces one an inner handler set. */
  forced: boolean;
}

/** The enter step of a server that publishes no policy: production, or a policy switched off. */
const publishesNothing = (_ctx: HttpRequestContext): void => undefined;

/**
 * Publishes `published` on the request, unless an outer middleware published
 * a forced policy, which replaces whatever the inner chain sets. Otherwise the
 * innermost policy is the one the response keeps.
 */
function publishCspPolicy(ctx: HttpRequestContext, published: PublishedCspPolicy): void {
  const slots = ctx as unknown as Record<string, unknown>;
  const current = slots[CSP_POLICY_CONTEXT_KEY] as PublishedCspPolicy | undefined;
  if (current?.forced) return;
  slots[CSP_POLICY_CONTEXT_KEY] = published;
}

/** A CSP hash source of a script, the only form the script hashes slot admits. */
const SCRIPT_HASH_SOURCE = /^'sha(256|384|512)-[A-Za-z0-9+/]+={0,2}'$/;

export interface SecurityHeadersOptions {
  /** Content-Security-Policy directive. Set to `false` to omit. */
  contentSecurityPolicy?: string | false;
  /** X-Content-Type-Options value. Default: `'nosniff'`. Set to `false` to omit. */
  contentTypeOptions?: string | false;
  /** X-Frame-Options value. Default: `'DENY'`. Set to `false` to omit. */
  frameOptions?: string | false;
  /** Referrer-Policy value. Default: `'strict-origin-when-cross-origin'`. Set to `false` to omit. */
  referrerPolicy?: string | false;
  /** Permissions-Policy value. Default: restrictive policy. Set to `false` to omit. */
  permissionsPolicy?: string | false;
  /** Strict-Transport-Security value. Default: `'max-age=31536000; includeSubDomains'`. Set to `false` to omit. */
  strictTransportSecurity?: string | false;
  /** X-XSS-Protection value. Default: `'0'` (disabled in favor of CSP). Set to `false` to omit. */
  xssProtection?: string | false;
}

const defaults: Required<SecurityHeadersOptions> = {
  contentSecurityPolicy:
    "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'",
  contentTypeOptions: 'nosniff',
  frameOptions: 'DENY',
  referrerPolicy: 'strict-origin-when-cross-origin',
  permissionsPolicy: 'camera=(), microphone=(), geolocation=(), payment=()',
  strictTransportSecurity: 'max-age=31536000; includeSubDomains',
  xssProtection: '0',
};

const headerMap: Record<keyof SecurityHeadersOptions, string> = {
  contentSecurityPolicy: 'Content-Security-Policy',
  contentTypeOptions: 'X-Content-Type-Options',
  frameOptions: 'X-Frame-Options',
  referrerPolicy: 'Referrer-Policy',
  permissionsPolicy: 'Permissions-Policy',
  strictTransportSecurity: 'Strict-Transport-Security',
  xssProtection: 'X-XSS-Protection',
};

/**
 * The script sources a response adds to its CSP: the per-request nonce, and
 * the hashes of the inline scripts it carries without one.
 */
function cspScriptSources(ctx: HttpRequestContext): string[] {
  const slots = ctx as unknown as Record<string, unknown>;
  const sources: string[] = [];
  const nonce = slots[CSP_NONCE_CONTEXT_KEY];
  if (typeof nonce === 'string' && nonce.length > 0) sources.push(`'nonce-${nonce}'`);
  const hashes = slots[CSP_SCRIPT_HASHES_CONTEXT_KEY];
  if (Array.isArray(hashes)) {
    for (const hash of hashes) {
      if (typeof hash === 'string' && SCRIPT_HASH_SOURCE.test(hash)) sources.push(hash);
    }
  }
  return sources;
}

/** The name of a policy directive, lowercased. */
const directiveName = (directive: string) => directive.toLowerCase().split(/\s+/, 1)[0];

/** The sources a policy directive lists after its name. */
const directiveSources = (directive: string) => directive.split(/\s+/).slice(1);

/**
 * Whether a script source list runs every inline script: it holds
 * `'unsafe-inline'`, and no nonce, hash or `'strict-dynamic'` cancels it.
 */
function runsEveryInlineScript(sources: readonly string[]): boolean {
  const lower = sources.map((source) => source.toLowerCase());
  return (
    lower.includes("'unsafe-inline'") &&
    !lower.some(
      (source) => source.startsWith("'nonce-") || SCRIPT_HASH_SOURCE.test(source) || source === "'strict-dynamic'",
    )
  );
}

/**
 * Adds each source the policy lacks to the directive that governs its
 * scripts. A policy with no `script-src` governs them by `default-src`: the
 * new `script-src` starts from its sources, so it allows what `default-src`
 * allowed and nothing more. A policy with neither restricts no script, and a
 * policy that runs every inline script gets no hash, which would cancel its
 * `'unsafe-inline'`.
 */
function withScriptSources(value: string, sources: readonly string[]): string {
  const directives = value
    .split(';')
    .map((directive) => directive.trim())
    .filter(Boolean);
  const scriptSrcIndex = directives.findIndex((directive) => directiveName(directive) === 'script-src');
  const defaultSrc = directives.find((directive) => directiveName(directive) === 'default-src');
  if (scriptSrcIndex < 0 && defaultSrc === undefined) return value;

  const current =
    scriptSrcIndex >= 0
      ? directiveSources(directives[scriptSrcIndex] as string)
      : directiveSources(defaultSrc as string).filter((source) => source.toLowerCase() !== "'none'");
  const keepsInline = runsEveryInlineScript(current);
  const missing = sources.filter(
    (source) => !current.includes(source) && !(keepsInline && SCRIPT_HASH_SOURCE.test(source)),
  );
  if (missing.length === 0) return value;

  if (scriptSrcIndex >= 0) {
    directives[scriptSrcIndex] = `${directives[scriptSrcIndex]} ${missing.join(' ')}`;
  } else {
    directives.push(['script-src', ...current, ...missing].join(' '));
  }
  return directives.join('; ');
}

/** A security header resolved once at middleware construction. */
interface PrecomputedHeader {
  /** Canonical header name (e.g. `X-Frame-Options`). */
  name: string;
  /** Lowercased name used to detect headers already set by inner middleware. */
  lowerName: string;
  /** Static header value (for CSP, the policy *without* the per-request script sources). */
  value: string;
  /** When `true`, the option was set explicitly and always overrides an inner header. */
  forced: boolean;
  /** Only the CSP header weaves the per-request script sources into its value. */
  isCsp: boolean;
  /** Only emit over HTTPS (HSTS is ignored over plaintext per RFC 6797). */
  httpsOnly: boolean;
}

/**
 * The policy a JSON response carries in place of the document one: a JSON body
 * is never rendered as a document, so only framing needs forbidding.
 */
const JSON_CONTENT_SECURITY_POLICY = "frame-ancestors 'none'";

/**
 * Whether a Content-Type names JSON: `application/json` or a `+json` suffix
 * type such as `application/problem+json`, with any parameters.
 */
export function isJsonContentType(contentType: string | undefined): boolean {
  if (!contentType) return false;
  const semi = contentType.indexOf(';');
  const mediaType = (semi >= 0 ? contentType.slice(0, semi) : contentType).trim().toLowerCase();
  return mediaType === 'application/json' || mediaType.endsWith('+json');
}

/**
 * The header set of a JSON response: nosniff, CSP reduced to frame-ancestors
 * 'none', HSTS, and every header an option set explicitly. The document-only
 * defaults (X-Frame-Options, Referrer-Policy, Permissions-Policy, X-XSS-Protection)
 * add nothing to a body no browser renders.
 */
function jsonHeaderSet(precomputed: readonly PrecomputedHeader[]): PrecomputedHeader[] {
  const set: PrecomputedHeader[] = [];
  for (const h of precomputed) {
    if (h.forced || h.httpsOnly || h.lowerName === 'x-content-type-options') {
      set.push(h);
    } else if (h.isCsp) {
      set.push({ ...h, value: JSON_CONTENT_SECURITY_POLICY, isCsp: false });
    }
  }
  return set;
}

/** A prebuilt response header list for the commonest response: JSON with no other header. */
interface HeaderTemplate {
  entries: readonly [string, string][];
  headers: Headers;
}

function headerTemplate(contentType: string, set: readonly PrecomputedHeader[], secured: boolean): HeaderTemplate {
  const entries: [string, string][] = [['Content-Type', contentType]];
  for (const h of set) {
    if (h.httpsOnly && !secured) continue;
    entries.push([h.name, h.value]);
  }
  return { entries, headers: new Headers(entries) };
}

export const SecurityHeadersMiddleware = (options: SecurityHeadersOptions = {}): HttpMiddleware => {
  // Resolve the full header set once, at construction. The merged config never
  // changes between requests, so the only per-request work left is an optional
  // CSP-nonce weave plus the "don't clobber inner headers" check.
  const merged = { ...defaults, ...options };
  const precomputed: PrecomputedHeader[] = [];
  for (const key of Object.keys(headerMap) as (keyof SecurityHeadersOptions)[]) {
    const value = merged[key];
    if (value === false || value === undefined) continue;
    const name = headerMap[key];
    precomputed.push({
      name,
      lowerName: name.toLowerCase(),
      value: value as string,
      forced: Object.hasOwn(options, key),
      isCsp: key === 'contentSecurityPolicy',
      httpsOnly: key === 'strictTransportSecurity',
    });
  }

  const jsonSet = jsonHeaderSet(precomputed);
  // A forced CSP may weave per-request script sources, so only a set without one gets a template.
  const templated = !jsonSet.some((h) => h.isCsp);
  // Without an https-only header (HSTS off), both templates hold the same
  // headers, so no response reads the request scheme or the request headers.
  const schemeDependent = jsonSet.some((h) => h.httpsOnly);
  const plainTemplate = templated ? headerTemplate('application/json', jsonSet, false) : undefined;
  const jsonTemplates = plainTemplate
    ? {
        plain: plainTemplate,
        secured: schemeDependent ? headerTemplate('application/json', jsonSet, true) : plainTemplate,
      }
    : undefined;

  /** Applies the header set to the response the inner chain produced. */
  const secure = (ctx: HttpRequestContext, response: HttpResponse | undefined): HttpResponse | undefined => {
    if (!response) return response;
    let res = response;

    const raw = res.rawHeaderEntries();
    // The commonest response — JSON whose only header is its Content-Type —
    // takes a header list built once, at construction.
    if (jsonTemplates && raw.length === 1 && raw[0][0] === 'Content-Type' && raw[0][1] === 'application/json') {
      const template = schemeDependent && requestSecured(ctx) ? jsonTemplates.secured : jsonTemplates.plain;
      return res.useHeaderTemplate(template.entries, template.headers);
    }

    // Map lowercased existing header name -> original casing, built only when
    // the inner response actually carries headers (the common JSON case has
    // just Content-Type). Lets us both detect conflicts and replace using the
    // existing casing without per-header array copies + toLowerCase scans.
    let existing: Map<string, string> | undefined;
    let contentType: string | undefined;
    if (raw.length > 0) {
      existing = new Map();
      for (const [n, v] of raw) {
        const lower = n.toLowerCase();
        existing.set(lower, n);
        if (lower === 'content-type') contentType = v;
      }
    }

    const scriptSources = cspScriptSources(ctx);

    for (const h of isJsonContentType(contentType) ? jsonSet : precomputed) {
      // HSTS is ignored by browsers over plaintext and is surprising in local /
      // HTTP-terminated setups — only emit it when the request is secure.
      if (h.httpsOnly && !requestSecured(ctx)) continue;
      const presentName = existing?.get(h.lowerName);
      // Preserve a header an inner middleware set, unless this one was set explicitly.
      if (presentName !== undefined && !h.forced) continue;
      const value = h.isCsp && scriptSources.length > 0 ? withScriptSources(h.value, scriptSources) : h.value;
      res = res.setHeader(presentName ?? h.name, value);
    }

    return res;
  };

  // In development, the document policy is published before the handler runs, so a page renderer can
  // warn of a head resource it refuses. The step exists in every mode, so a server keeps the route shape
  // its build generated routes for (the build runs in development); in production it does nothing.
  const csp = precomputed.find((h) => h.isCsp);
  const published: PublishedCspPolicy | undefined =
    csp && shouldExposeErrorStack() ? { policy: csp.value, forced: csp.forced } : undefined;
  const enter = published ? (ctx: HttpRequestContext) => publishCspPolicy(ctx, published) : publishesNothing;

  // The headers apply after the inner chain answered, unless every matched
  // candidate opted out.
  const form = {
    option: 'http({ securityHeaders })',
    passes: skipsSecurityHeaders,
    enter,
    leave: secure,
  };
  // A JSON answer whose only header is its Content-Type takes a template: its
  // headers are known at start, by the request's scheme. Such a route skips
  // `enter` too, which only publishes the document policy for a page renderer.
  if (jsonTemplates !== undefined) {
    const fixed = { headers: { plain: jsonTemplates.plain.headers, secured: jsonTemplates.secured.headers } };
    markFixedJsonAnswer(form, (matched) => (skipsSecurityHeadersAt(matched) ? null : fixed));
  }
  // Whether a route skips the headers is known at start, from its matched handlers.
  markPassesAtRoute(form, skipsSecurityHeadersAt);
  // `leave` reads no state: the published policy lives on the request.
  markEnterKeepsNothing(form);
  const middleware = middlewareFromForm(form);
  // The headers of an answer with no body and no header of its own, known at
  // start: a native OPTIONS answer carries them without running the middleware.
  markBodilessSecurityHeaders(middleware, {
    schemeDependent: precomputed.some((h) => h.httpsOnly),
    headers: (secured) => precomputed.filter((h) => secured || !h.httpsOnly).map((h) => [h.name, h.value] as const),
  });
  // A route that opted out of the headers, or a minimal one, never runs it.
  return actsOnRoutes(middleware, (route) => !route.minimal && route.securityHeaders);
};
