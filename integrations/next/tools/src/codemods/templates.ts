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
  'lib/navigation.ts': `// The hooks of next/navigation the app uses, over the router of
// @putnami/web.
import { useLocation, useNavigate, useParams as useRouteParams, useRevalidator } from "@putnami/web";
import { useMemo } from "react";

export type AppRouter = {
  push(href: string, options?: { scroll?: boolean }): void;
  replace(href: string, options?: { scroll?: boolean }): void;
  back(): void;
  forward(): void;
  refresh(): void;
  prefetch(href: string): void;
};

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
      void navigate(href, { replace, preventScrollReset: !scroll });
    };
    return {
      push: (href, options) => go(href, false, options?.scroll),
      replace: (href, options) => go(href, true, options?.scroll),
      back: () => {
        void navigate(-1);
      },
      forward: () => {
        void navigate(1);
      },
      refresh: () => {
        void revalidator.revalidate();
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
