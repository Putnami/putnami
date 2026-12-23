import { CSP_POLICY_CONTEXT_KEY, type HttpRequestContext, type PublishedCspPolicy } from '@putnami/application';
import type { LinkHTMLAttributes, ScriptHTMLAttributes } from 'react';

/** A resource the head of a page loads, as the renderer writes it. */
export interface HeadResource {
  /** `link` or `script`. */
  element: 'link' | 'script';
  /** The URL as the page names it, absolute or relative to the page. */
  url: string;
  /** The fetch directive of its kind, such as `style-src`: the policy may govern it by a more specific one or by `default-src`. */
  directive: string;
}

/** A head resource the page's policy refuses, with the origin it names. */
export interface BlockedHeadResource extends HeadResource {
  /** The origin of the resource, such as `https://fonts.googleapis.com`. */
  origin: string;
  /** The directive of the policy that refuses it: `style-src-elem`, `style-src` or `default-src`, say. */
  governing: string;
}

/**
 * The directives a browser reads for a resource of each kind, the first the
 * policy has winning: an element's own directive, its kind's, then `default-src`.
 */
const FALLBACKS: Readonly<Record<string, readonly string[]>> = {
  'style-src': ['style-src-elem', 'style-src', 'default-src'],
  'script-src': ['script-src-elem', 'script-src', 'default-src'],
  'img-src': ['img-src', 'default-src'],
  'font-src': ['font-src', 'default-src'],
  'connect-src': ['connect-src', 'default-src'],
  'manifest-src': ['manifest-src', 'default-src'],
};

/** The directive that governs a link by its `rel` and `as`, or `undefined` when no fetch directive does. */
function linkDirective(link: LinkHTMLAttributes<HTMLLinkElement>): string | undefined {
  const rels = String(link.rel ?? '')
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean);
  if (rels.includes('stylesheet')) return 'style-src';
  if (rels.includes('modulepreload')) return 'script-src';
  if (rels.includes('icon') || rels.includes('apple-touch-icon')) return 'img-src';
  if (rels.includes('manifest')) return 'manifest-src';
  if (rels.includes('preload')) {
    switch (String(link.as ?? '').toLowerCase()) {
      case 'style':
        return 'style-src';
      case 'script':
        return 'script-src';
      case 'font':
        return 'font-src';
      case 'image':
        return 'img-src';
      case 'fetch':
        return 'connect-src';
      default:
        return undefined;
    }
  }
  return undefined;
}

/**
 * The resources a head loads that a fetch directive governs: each link whose
 * `rel` names one, and each script with a `src` the page writes without the
 * request's nonce. A script that carries the nonce runs whatever its origin:
 * the security headers add the nonce to `script-src`.
 */
export function headResources(
  links: readonly LinkHTMLAttributes<HTMLLinkElement>[],
  scripts: readonly ScriptHTMLAttributes<HTMLScriptElement>[],
  nonce: string | undefined,
): HeadResource[] {
  const resources: HeadResource[] = [];
  for (const link of links) {
    const directive = link.href ? linkDirective(link) : undefined;
    if (directive && link.href) resources.push({ element: 'link', url: link.href, directive });
  }
  for (const script of scripts) {
    if (!script.src || (nonce !== undefined && nonce !== '')) continue;
    resources.push({ element: 'script', url: script.src, directive: 'script-src' });
  }
  return resources;
}

/** The directive of `policy` that governs a resource of kind `directive`, with its sources, or `undefined` when none restricts it. */
function governingDirective(policy: string, directive: string): { name: string; sources: string[] } | undefined {
  const directives = new Map<string, string[]>();
  for (const part of policy.split(';')) {
    const [name, ...sources] = part.trim().split(/\s+/);
    if (name && !directives.has(name.toLowerCase())) directives.set(name.toLowerCase(), sources);
  }
  for (const name of FALLBACKS[directive] ?? [directive, 'default-src']) {
    const sources = directives.get(name);
    if (sources) return { name, sources };
  }
  return undefined;
}

/** Whether one host source expression, such as `*.example.com:443/assets/`, matches `url`. */
function matchesHostSource(source: string, url: URL, page: URL): boolean {
  const parsed = /^(?:([a-z][a-z0-9+.-]*):\/\/)?(\*|(?:\*\.)?[^:/]+)(?::(\*|\d+))?(\/.*)?$/i.exec(source);
  if (!parsed) return false;
  const [, scheme, host = '', port, path] = parsed;
  if (scheme) {
    const wanted = scheme.toLowerCase();
    const actual = url.protocol.slice(0, -1);
    if (actual !== wanted && !(wanted === 'http' && actual === 'https') && !(wanted === 'ws' && actual === 'wss'))
      return false;
  } else if (url.protocol !== page.protocol && !(page.protocol === 'http:' && url.protocol === 'https:')) {
    return false;
  }
  const hostname = url.hostname.toLowerCase();
  const wantedHost = host.toLowerCase();
  if (wantedHost !== '*') {
    if (wantedHost.startsWith('*.')) {
      if (!hostname.endsWith(wantedHost.slice(1))) return false;
    } else if (hostname !== wantedHost) {
      return false;
    }
  }
  if (port !== '*') {
    const defaultPort = url.protocol === 'https:' || url.protocol === 'wss:' ? '443' : '80';
    if ((url.port || defaultPort) !== (port ?? defaultPort)) return false;
  }
  if (path && path !== '/') {
    return path.endsWith('/') ? url.pathname.startsWith(path) : url.pathname === path;
  }
  return true;
}

/** Whether the source list `sources` lets the page at `page` load `url`. */
export function sourcesAllow(sources: readonly string[], url: URL, page: URL): boolean {
  for (const raw of sources) {
    const source = raw.toLowerCase();
    if (source === "'none'") continue;
    if (source === '*') {
      if (!['data:', 'blob:', 'filesystem:'].includes(url.protocol)) return true;
      continue;
    }
    if (source === "'self'") {
      // The page's origin, or its secure upgrade: an http page allows https on the same host.
      if (url.origin === page.origin) return true;
      if (page.protocol === 'http:' && url.protocol === 'https:' && url.hostname === page.hostname) {
        if ((page.port || '80') === '80' ? url.port === '' : url.port === page.port) return true;
      }
      continue;
    }
    if (source.startsWith("'")) continue;
    if (/^[a-z][a-z0-9+.-]*:$/.test(source)) {
      if (url.protocol === source || (source === 'http:' && url.protocol === 'https:')) return true;
      continue;
    }
    if (matchesHostSource(raw, url, page)) return true;
  }
  return false;
}

/** The resources of `resources` that `policy` refuses to the page at `pageUrl`. */
export function blockedHeadResources(
  policy: string,
  resources: readonly HeadResource[],
  pageUrl: string,
): BlockedHeadResource[] {
  const page = new URL(pageUrl);
  const blocked: BlockedHeadResource[] = [];
  for (const resource of resources) {
    const governing = governingDirective(policy, resource.directive);
    if (governing === undefined) continue;
    let url: URL;
    try {
      url = new URL(resource.url, page);
    } catch {
      continue;
    }
    if (!sourcesAllow(governing.sources, url, page)) {
      blocked.push({ ...resource, origin: url.origin, governing: governing.name });
    }
  }
  return blocked;
}

/** What a page checks its head against: the policy its security headers publish in development. */
export interface CspHeadCheck {
  /** The policy, without the script sources the response adds. */
  policy: string;
  /** The page's absolute URL, which `'self'` and relative URLs resolve against. */
  pageUrl: string;
  /** The route the page answers, which a warning names. */
  route: string;
}

/** The refusals already logged, by route and set of refusals: each is logged once per process. */
const warned = new Set<string>();

/**
 * Logs the resources a page's head loads that its policy refuses, as one
 * warning per route and set of refusals: a block with a line per origin,
 * which `putnami serve` sets apart from the request lines.
 */
export function warnRefusedHeadResources(
  check: CspHeadCheck,
  resources: readonly HeadResource[],
  logger: { warn: (message: string) => void },
): void {
  const refusals = new Map<string, string>();
  for (const blocked of blockedHeadResources(check.policy, resources, check.pageUrl)) {
    const key = `${blocked.directive}\0${blocked.governing}\0${blocked.origin}`;
    if (refusals.has(key)) continue;
    // A policy that governs the resource by default-src alone is extended by a directive of its kind,
    // which starts from default-src's sources so it allows what default-src allowed.
    const fix =
      blocked.governing === 'default-src'
        ? `add a ${blocked.directive} directive that lists the sources of default-src and ${blocked.origin}`
        : `add ${blocked.origin} to ${blocked.governing}`;
    refusals.set(key, `  ${blocked.element} ${blocked.url}: ${fix}`);
  }
  if (refusals.size === 0) return;
  const key = [check.route, ...[...refusals.keys()].sort()].join('\0\0');
  if (warned.has(key)) return;
  warned.add(key);
  logger.warn(
    [
      `Content-Security-Policy: the browser will not load what ${check.route} names in its head`,
      ...refusals.values(),
      '  The policy is set in react({ securityHeaders: { contentSecurityPolicy } }) or http({ securityHeaders });',
      "  the fonts and images of a refused stylesheet need font-src and img-src too: see @putnami/web's doc/configuration.md",
    ].join('\n'),
  );
}

/**
 * What the head of a page is checked against: the policy the security headers
 * published on the request, which they do in development only.
 */
export function cspHeadCheck(ctx: HttpRequestContext): CspHeadCheck | undefined {
  const published = (ctx as unknown as Record<string, unknown>)[CSP_POLICY_CONTEXT_KEY] as
    | PublishedCspPolicy
    | undefined;
  if (!published?.policy) return undefined;
  return { policy: published.policy, pageUrl: ctx.req.url, route: ctx.route ?? new URL(ctx.req.url).pathname };
}
