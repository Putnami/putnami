/**
 * The React side of the router prototype: the provider, the outlet, links,
 * forms, fetchers and the hooks `@putnami/web` keeps. The ten hooks no
 * consumer uses are left out on purpose (see the ADR).
 */
import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
} from 'react';
import {
  createPath,
  type Fetcher,
  isRouteErrorResponse,
  type Location,
  matchPath,
  type NavigateOptions,
  type Navigation,
  type Params,
  type Path,
  parsePath,
  type RouteMatch,
  type Router,
  type RouterState,
  resolveTo,
} from './router';

interface RouteContextValue {
  match?: RouteMatch;
  matches: RouteMatch[];
  outlet: React.ReactNode;
  error?: unknown;
}

export const RouterContext = createContext<Router | null>(null);
export const RouterStateContext = createContext<RouterState | null>(null);
export const RouteContext = createContext<RouteContextValue>({ matches: [], outlet: null });

function useRouter(): Router {
  const router = useContext(RouterContext);
  if (!router) throw new Error('This hook must be used inside a <RouterProvider>.');
  return router;
}

function useRouterState(): RouterState {
  const state = useContext(RouterStateContext);
  if (!state) throw new Error('This hook must be used inside a <RouterProvider>.');
  return state;
}

/** Catches what a route's element throws while it renders and shows the route's error element. */
class RenderErrorBoundary extends React.Component<
  { location: Location; fallback: React.ReactNode; route: RouteContextValue; children: React.ReactNode },
  { error?: unknown; location: Location }
> {
  override state: { error?: unknown; location: Location } = { location: this.props.location };
  static getDerivedStateFromError(error: unknown) {
    return { error };
  }
  static getDerivedStateFromProps(props: { location: Location }, state: { error?: unknown; location: Location }) {
    return props.location !== state.location ? { error: undefined, location: props.location } : null;
  }
  override render() {
    return this.state.error === undefined ? (
      this.props.children
    ) : (
      <RouteContext.Provider value={{ ...this.props.route, error: this.state.error }}>
        {this.props.fallback}
      </RouteContext.Provider>
    );
  }
}

function elementOf(element: unknown, Component: unknown): React.ReactNode {
  if (element !== undefined) return element as React.ReactNode;
  return Component ? React.createElement(Component as React.ComponentType) : null;
}

/** Renders the matches from the deepest up, each inside its parent's outlet. */
function renderMatches(state: RouterState): React.ReactNode {
  const { matches, errors, location } = state;
  let last = matches.length - 1;
  if (errors) {
    const at = matches.findIndex((m) => m.route.id in errors);
    if (at >= 0) last = at;
  }
  let outlet: React.ReactNode = null;
  for (let i = last; i >= 0; i--) {
    const match = matches[i] as RouteMatch;
    const { route } = match;
    const error = errors?.[route.id];
    const fallback = elementOf(route.errorElement, route.ErrorBoundary);
    const value: RouteContextValue = { match, matches: matches.slice(0, i + 1), outlet, error };
    const children =
      error !== undefined ? (fallback ?? <DefaultError />) : (elementOf(route.element, route.Component) ?? <Outlet />);
    let node: React.ReactNode = <RouteContext.Provider value={value}>{children}</RouteContext.Provider>;
    if (fallback && error === undefined) {
      node = (
        <RenderErrorBoundary location={location} fallback={fallback} route={value}>
          {node}
        </RenderErrorBoundary>
      );
    }
    outlet = node;
  }
  return outlet;
}

function DefaultError() {
  const error = useRouteError();
  const message = isRouteErrorResponse(error)
    ? `${error.status} ${error.statusText}`
    : error instanceof Error
      ? error.message
      : String(error);
  return <h2>{message}</h2>;
}

export function RouterProvider({ router }: { router: Router }) {
  const state = useSyncExternalStore(
    router.subscribe,
    () => router.state,
    () => router.state,
  );
  useEffect(() => {
    router.initialize();
    return () => router.dispose();
  }, [router]);
  return (
    <RouterContext.Provider value={router}>
      <RouterStateContext.Provider value={state}>{renderMatches(state)}</RouterStateContext.Provider>
    </RouterContext.Provider>
  );
}

/** The server's provider: renders the static router of one request. */
export function StaticRouterProvider({ router }: { router: Router }) {
  return (
    <RouterContext.Provider value={router}>
      <RouterStateContext.Provider value={router.state}>{renderMatches(router.state)}</RouterStateContext.Provider>
    </RouterContext.Provider>
  );
}

export function Outlet(): React.ReactNode {
  return useContext(RouteContext).outlet;
}

// ---------------------------------------------------------------------------
// Hooks
// ---------------------------------------------------------------------------

export const useInRouterContext = () => useContext(RouterContext) !== null;
export const useLocation = (): Location => useRouterState().location;
export const useNavigation = (): Navigation => useRouterState().navigation;
export const useParams = (): Params => useContext(RouteContext).match?.params ?? {};
export const useMatches = (): RouteMatch[] => useRouterState().matches;

function useRouteId(): string {
  const id = useContext(RouteContext).match?.route.id;
  if (!id) throw new Error('This hook must be used inside a route.');
  return id;
}

export const useLoaderData = <T = unknown>(): T => useRouterState().loaderData[useRouteId()] as T;
export const useRouteLoaderData = <T = unknown>(id: string): T | undefined =>
  useRouterState().loaderData[id] as T | undefined;
export const useActionData = <T = unknown>(): T | undefined =>
  useRouterState().actionData?.[useRouteId()] as T | undefined;

export function useRouteError(): unknown {
  const route = useContext(RouteContext);
  const state = useRouterState();
  return route.error ?? (route.match ? state.errors?.[route.match.route.id] : undefined);
}

/** Whether a relative path climbs the route hierarchy (`route`) or the URL's segments (`path`). */
export type RelativeRoutingType = 'route' | 'path';

/** The path relative links resolve from. */
function useFrom(relative: RelativeRoutingType = 'route'): string {
  const base = useContext(RouteContext).match?.pathnameBase ?? '/';
  const { pathname } = useLocation();
  return relative === 'path' ? pathname : base;
}

/** A path resolved against the current route, as a link inside it reads it. */
function useResolved(to: string | Path, relative?: RelativeRoutingType): Path {
  const from = useFrom(relative);
  return useMemo(() => resolveTo(to, from), [to, from]);
}

export function useHref(to: string | Path, { relative }: { relative?: RelativeRoutingType } = {}): string {
  return useRouter().createHref(useResolved(to, relative));
}

export function useMatch(pattern: string) {
  const { pathname } = useLocation();
  return useMemo(() => matchPath(pattern, pathname), [pattern, pathname]);
}

export function useNavigate() {
  const router = useRouter();
  const base = useContext(RouteContext).match?.pathnameBase ?? '/';
  const { pathname } = useLocation();
  return useCallback(
    (to: string | Path | number, options?: NavigateOptions & { relative?: RelativeRoutingType }) =>
      typeof to === 'number'
        ? router.navigate(to)
        : router.navigate(resolveTo(to, options?.relative === 'path' ? pathname : base), options),
    [router, base, pathname],
  );
}

type SearchInit = URLSearchParams | Record<string, string | string[]> | [string, string][] | string;

function searchOf(init: SearchInit): URLSearchParams {
  if (typeof init === 'string' || init instanceof URLSearchParams || Array.isArray(init))
    return new URLSearchParams(init);
  const out = new URLSearchParams();
  for (const [key, value] of Object.entries(init))
    for (const v of Array.isArray(value) ? value : [value]) out.append(key, v);
  return out;
}

export function useSearchParams(
  defaults?: SearchInit,
): [URLSearchParams, (next: SearchInit | ((prev: URLSearchParams) => SearchInit), options?: NavigateOptions) => void] {
  const { search } = useLocation();
  const navigate = useNavigate();
  const params = useMemo(() => {
    const read = new URLSearchParams(search);
    if (defaults) for (const [key, value] of searchOf(defaults)) if (!read.has(key)) read.append(key, value);
    return read;
  }, [search, defaults]);
  const set = useCallback(
    (next: SearchInit | ((prev: URLSearchParams) => SearchInit), options?: NavigateOptions) => {
      const value = searchOf(typeof next === 'function' ? next(new URLSearchParams(params)) : next).toString();
      void navigate(`?${value}`, options);
    },
    [navigate, params],
  );
  return [params, set];
}

export function useRevalidator() {
  const router = useRouter();
  const { revalidation } = useRouterState();
  return useMemo(() => ({ revalidate: () => router.revalidate(), state: revalidation }), [router, revalidation]);
}

/** Saves and restores the window's scroll position per history entry, and scrolls to the hash or the top. */
export function useScrollRestoration({
  getKey,
  storageKey = 'putnami-scroll',
}: {
  getKey?: (location: Location) => string;
  storageKey?: string;
} = {}) {
  const router = useRouter();
  const { location, restoreScrollPosition, preventScrollReset } = useRouterState();
  useEffect(() => {
    let saved: Record<string, number> = {};
    try {
      saved = JSON.parse(sessionStorage.getItem(storageKey) ?? '{}');
    } catch {}
    const collect = router.enableScrollRestoration(saved, getKey);
    const onHide = () => {
      router.saveScroll();
      try {
        sessionStorage.setItem(storageKey, JSON.stringify(collect()));
      } catch {}
    };
    window.history.scrollRestoration = 'manual';
    window.addEventListener('pagehide', onHide);
    return () => {
      window.removeEventListener('pagehide', onHide);
      window.history.scrollRestoration = 'auto';
    };
  }, [router, getKey, storageKey]);
  useLayoutEffect(() => {
    if (restoreScrollPosition === false) return;
    if (typeof restoreScrollPosition === 'number') return window.scrollTo(0, restoreScrollPosition);
    if (location.hash) {
      const target = document.getElementById(decodeURIComponent(location.hash.slice(1)));
      if (target) return target.scrollIntoView();
    }
    if (!preventScrollReset) window.scrollTo(0, 0);
  }, [location, restoreScrollPosition, preventScrollReset]);
}

// ---------------------------------------------------------------------------
// Links and forms
// ---------------------------------------------------------------------------

export interface LinkProps extends Omit<React.AnchorHTMLAttributes<HTMLAnchorElement>, 'href'> {
  to: string | Path;
  replace?: boolean;
  state?: unknown;
  preventScrollReset?: boolean;
  reloadDocument?: boolean;
  relative?: RelativeRoutingType;
  /** Whether the loaders of routes that stay run again; new routes always load. */
  defaultShouldRevalidate?: boolean;
}

function isModifiedClick(event: React.MouseEvent) {
  return event.button !== 0 || event.metaKey || event.altKey || event.ctrlKey || event.shiftKey;
}

export const Link = React.forwardRef<HTMLAnchorElement, LinkProps>(function Link(
  {
    to,
    replace,
    state,
    preventScrollReset,
    reloadDocument,
    relative,
    defaultShouldRevalidate,
    onClick,
    target,
    ...props
  },
  ref,
) {
  const external = typeof to === 'string' && /^[a-z][a-z0-9+.-]*:|^\/\//i.test(to);
  const href = useHref(external ? '/' : to, { relative });
  const navigate = useNavigate();
  const resolved = useResolved(external ? '/' : to, relative);
  const handleClick = (event: React.MouseEvent<HTMLAnchorElement>) => {
    onClick?.(event);
    if (
      event.defaultPrevented ||
      external ||
      reloadDocument ||
      isModifiedClick(event) ||
      (target && target !== '_self')
    )
      return;
    event.preventDefault();
    void navigate(resolved, { replace, state, preventScrollReset, defaultShouldRevalidate });
  };
  return <a {...props} ref={ref} href={external ? (to as string) : href} target={target} onClick={handleClick} />;
});

export interface FormProps extends Omit<React.FormHTMLAttributes<HTMLFormElement>, 'method' | 'action' | 'onSubmit'> {
  action?: string;
  onSubmit?: (event: React.FormEvent<HTMLFormElement>) => void;
  method?: 'get' | 'post' | 'put' | 'patch' | 'delete' | 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
  replace?: boolean;
  preventScrollReset?: boolean;
  reloadDocument?: boolean;
  /** Whether the page's loaders run again after the submission; a route's `shouldRevalidate` still decides. */
  defaultShouldRevalidate?: boolean;
  fetcherKey?: string;
}

interface SubmitOptions extends NavigateOptions {
  method?: string;
  action?: string;
  fetcherKey?: string;
}

function toFormData(body: FormData | URLSearchParams | Record<string, string> | HTMLFormElement): FormData {
  if (body instanceof FormData) return body;
  if (typeof HTMLFormElement !== 'undefined' && body instanceof HTMLFormElement) return new FormData(body);
  const data = new FormData();
  const entries = body instanceof URLSearchParams ? body.entries() : Object.entries(body);
  for (const [k, v] of entries) data.append(k, v);
  return data;
}

function useSubmitImpl() {
  const router = useRouter();
  const from = useContext(RouteContext).match?.pathnameBase ?? '/';
  const { location } = useRouterState();
  return useCallback(
    (body: FormData | URLSearchParams | Record<string, string> | HTMLFormElement, options: SubmitOptions = {}) => {
      const method = (options.method ?? 'get').toUpperCase();
      const action = resolveTo(options.action ?? createPath({ pathname: from, search: location.search }), from);
      const formData = toFormData(body);
      if (method === 'GET') {
        const search = new URLSearchParams(formData as unknown as Record<string, string>).toString();
        const target = { ...action, search: search ? `?${search}` : '' };
        return options.fetcherKey
          ? router.fetch(options.fetcherKey, createPath(target))
          : router.navigate(target, options);
      }
      return options.fetcherKey
        ? router.fetch(options.fetcherKey, createPath(action), { ...options, formMethod: method, formData })
        : router.navigate(action, { ...options, formMethod: method, formData });
    },
    [router, from, location.search],
  );
}

export const Form = React.forwardRef<HTMLFormElement, FormProps>(function Form(
  {
    method = 'get',
    action,
    replace,
    preventScrollReset,
    reloadDocument,
    defaultShouldRevalidate,
    fetcherKey,
    onSubmit,
    ...props
  },
  ref,
) {
  const submit = useSubmitImpl();
  const resolvedAction = useHref(action ?? '.');
  const handleSubmit = (event: React.FormEvent<HTMLFormElement>) => {
    onSubmit?.(event);
    if (event.defaultPrevented || reloadDocument) return;
    event.preventDefault();
    const submitter = (event.nativeEvent as unknown as SubmitEvent).submitter as HTMLButtonElement | null;
    const formData = new FormData(event.currentTarget);
    if (submitter?.name) formData.append(submitter.name, submitter.value);
    void submit(formData, {
      method: submitter?.getAttribute('formmethod') ?? method,
      action: submitter?.getAttribute('formaction') ?? action,
      replace,
      preventScrollReset,
      defaultShouldRevalidate,
      fetcherKey,
    });
  };
  return (
    <form
      ref={ref}
      method={method.toLowerCase() === 'get' ? 'get' : 'post'}
      action={resolvedAction}
      onSubmit={handleSubmit}
      {...props}
    />
  );
});

let fetcherSeed = 0;

export interface FetcherWithComponents<T> extends Fetcher {
  data: T | undefined;
  key: string;
  load(href: string): Promise<void>;
  submit(
    body: FormData | URLSearchParams | Record<string, string> | HTMLFormElement,
    options?: SubmitOptions,
  ): Promise<void>;
  Form: React.ForwardRefExoticComponent<Omit<FormProps, 'fetcherKey'> & React.RefAttributes<HTMLFormElement>>;
}

export function useFetcher<T = unknown>({ key: given }: { key?: string } = {}): FetcherWithComponents<T> {
  const router = useRouter();
  const generated = useRef<string>(undefined);
  generated.current ??= `fetcher-${++fetcherSeed}`;
  const key = given ?? generated.current;
  const fetcher = useRouterState().fetchers.get(key) ?? router.getFetcher(key);
  const submitImpl = useSubmitImpl();
  useEffect(() => {
    router.retainFetcher(key);
    return () => router.deleteFetcher(key);
  }, [router, key]);
  const FetcherForm = useMemo(
    () =>
      React.forwardRef<HTMLFormElement, Omit<FormProps, 'fetcherKey'>>(function FetcherForm(props, ref) {
        return <Form {...props} ref={ref} fetcherKey={key} />;
      }),
    [key],
  );
  return useMemo(
    () => ({
      ...fetcher,
      data: fetcher.data as T | undefined,
      key,
      load: (href: string) => router.fetch(key, href),
      submit: (body, options = {}) => submitImpl(body, { ...options, fetcherKey: key }),
      Form: FetcherForm,
    }),
    [fetcher, key, router, submitImpl, FetcherForm],
  );
}

export { parsePath };
