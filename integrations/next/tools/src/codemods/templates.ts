// The modules a codemod writes once into the project. Each passes the
// recommended rules of common lint presets: no callback of an iteration
// returns a value, every statement is braced.
export const TEMPLATES = {
  'lib/fetch-cache.ts': `// An in-memory cache of successful GET answers, in place of Next.js's
// fetch(url, { next: { revalidate } }).
const cache = new Map<string, { expires: number; body: ArrayBuffer; init: ResponseInit }>();

export async function fetchWithRevalidate(input: string | URL, seconds: number, init?: RequestInit): Promise<Response> {
  const key = String(input);
  const now = Date.now();
  const hit = (init?.method ?? "GET") === "GET" ? cache.get(key) : undefined;
  if (hit && hit.expires > now) {
    return new Response(hit.body.slice(0), hit.init);
  }
  const res = await fetch(input, init);
  if (res.ok && (init?.method ?? "GET") === "GET") {
    const body = await res.arrayBuffer();
    const headers: [string, string][] = [];
    res.headers.forEach((value, name) => {
      headers.push([name, value]);
    });
    cache.set(key, { expires: now + seconds * 1000, body, init: { status: res.status, headers } });
    return new Response(body.slice(0), { status: res.status, headers });
  }
  return res;
}
`,
  'lib/page-title.tsx': `// The document title of a page or layout, in place of the title of
// Next.js's metadata export, composed with the title templates of its
// layouts.
import { Title } from "@putnami/web";
import type { ComponentType } from "react";

export function withTitle<P extends object>(title: string, Component: ComponentType<P>) {
  return function Titled(props: P) {
    return (
      <>
        <Title>{title}</Title>
        <Component {...props} />
      </>
    );
  };
}
`,
  'lib/history.ts': `// Next.js followed the history.pushState and replaceState calls the app makes
// itself; the router of @putnami/web follows popstate events, as those of a
// back or forward step. A call of the app that changes the URL emits one, with
// the state it passed under a key of its own, as the router keys its entries.
if (typeof window !== "undefined") {
  const patched = window as Window & { __appHistoryFollowed?: boolean };
  if (!patched.__appHistoryFollowed) {
    patched.__appHistoryFollowed = true;
    const keyOf = (state: unknown) =>
      typeof state === "object" && state !== null && "key" in state ? state.key : undefined;
    for (const method of ["pushState", "replaceState"] as const) {
      const original = window.history[method].bind(window.history);
      window.history[method] = (state: unknown, unused: string, url?: string | URL | null) => {
        const key = keyOf(state);
        const before = window.location.href;
        // the router gives each entry a new key; a copy of history.state holds the current one
        if ((key !== undefined && key !== keyOf(window.history.state)) || url === undefined || url === null) {
          original(state, unused, url);
          return;
        }
        if (new URL(url, before).href === before) {
          original(state, unused, url);
          return;
        }
        const entry = { ...(typeof state === "object" ? state : {}), key: Math.random().toString(36).slice(2, 10) };
        original(entry, unused, url);
        window.dispatchEvent(new PopStateEvent("popstate", { state: entry }));
      };
    }
  }
}

export {};
`,
  'lib/link.tsx': `// Link of next/link, with its props, over Link of @putnami/web, for the
// code that passes them on, such as a component that wraps it.
import { Link as RouterLink } from "@putnami/web";
import { type AnchorHTMLAttributes, forwardRef } from "react";

type Query = Record<string, string | number | boolean | null | undefined | readonly (string | number | boolean)[]>;

export type UrlObject = {
  pathname?: string | null;
  query?: string | Query | null;
  search?: string | null;
  hash?: string | null;
};

export type LinkProps = Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "href"> & {
  href: string | URL | UrlObject;
  prefetch?: boolean | "auto" | null;
  replace?: boolean;
  scroll?: boolean;
  /** Not used: Link always renders the anchor. */
  passHref?: boolean;
  /** Not used, as in the App Router. */
  shallow?: boolean;
};

function path(href: string | URL | UrlObject): string {
  if (typeof href === "string" || href instanceof URL) {
    return String(href);
  }
  let search = href.search ?? "";
  if (!search && href.query) {
    const params = new URLSearchParams(typeof href.query === "string" ? href.query : undefined);
    if (typeof href.query === "object") {
      for (const [name, value] of Object.entries(href.query)) {
        for (const item of Array.isArray(value) ? value : [value]) {
          params.append(name, String(item ?? ""));
        }
      }
    }
    search = params.toString();
  }
  const query = search && !search.startsWith("?") ? \`?\${search}\` : search;
  const hash = href.hash && !href.hash.startsWith("#") ? \`#\${href.hash}\` : (href.hash ?? "");
  return \`\${href.pathname ?? ""}\${query}\${hash}\`;
}

const Link = forwardRef<HTMLAnchorElement, LinkProps>(function Link(
  { href, prefetch, scroll, passHref: _passHref, shallow: _shallow, ...props },
  ref,
) {
  return (
    <RouterLink
      ref={ref}
      to={path(href)}
      prefetch={prefetch === false ? "none" : prefetch === true ? "intent" : undefined}
      preventScrollReset={scroll === false}
      {...props}
    />
  );
});

export default Link;
`,
  'lib/navigation.ts': `// The hooks of next/navigation the app uses, over the router of
// @putnami/web.
import { useLocation, useNavigate, useParams as useRouteParams, useRevalidator } from "@putnami/web";
import { useMemo } from "react";

export type AppRouter = {
  push: (href: string, options?: { scroll?: boolean }) => void;
  replace: (href: string, options?: { scroll?: boolean }) => void;
  back: () => void;
  forward: () => void;
  refresh: () => void;
  prefetch: (href: string) => void;
};

/** Leaves a navigation to run, as Next.js's router does, and reports its failure. */
function start(navigation: unknown): void {
  Promise.resolve(navigation).catch((error: unknown) => {
    reportError(error);
  });
}

function isExternal(href: string): boolean {
  return /^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith("//");
}

export function useRouter(): AppRouter {
  const navigate = useNavigate();
  const revalidator = useRevalidator();
  return useMemo(() => {
    const go = (href: string, replace: boolean, scroll = true) => {
      if (isExternal(href)) {
        if (replace) {
          window.location.replace(href);
        } else {
          window.location.assign(href);
        }
        return;
      }
      start(navigate(href, { replace, preventScrollReset: !scroll }));
    };
    return {
      push: (href, options) => go(href, false, options?.scroll),
      replace: (href, options) => go(href, true, options?.scroll),
      back: () => {
        start(navigate(-1));
      },
      forward: () => {
        start(navigate(1));
      },
      refresh: () => {
        start(revalidator.revalidate());
      },
      prefetch: () => undefined,
    };
  }, [navigate, revalidator]);
}

export function usePathname(): string {
  return useLocation().pathname;
}

export function useSearchParams(): URLSearchParams {
  const { search } = useLocation();
  return useMemo(() => new URLSearchParams(search), [search]);
}

export function useParams<T extends Record<string, string | undefined>>(): T {
  return useRouteParams() as T;
}
`,
} as const;
