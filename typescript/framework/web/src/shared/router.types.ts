import type * as React from 'react';

/**
 * The router API of `@putnami/web`, in its own types. The router behind it may
 * change; an application that names these types does not.
 */

/** The param names a path pattern declares: `/posts/:id/*` gives `id` and `*`. */
export type PathParam<Path extends string> = Path extends `${infer Head}/${infer Tail}`
  ? PathParam<Head> | PathParam<Tail>
  : Path extends `:${infer Name}`
    ? Name extends `${infer Optional}?`
      ? Optional
      : Name
    : Path extends '*' | `${string}*`
      ? '*'
      : never;

/** The param names of a pattern, or any name when the pattern is not a literal. */
export type PathParamKey<Path extends string> = [PathParam<Path>] extends [never] ? string : PathParam<Path>;

/** The params a route path matched, by name: `:id` gives `id`, a splat gives `*`. */
export type Params<Key extends string = string> = { readonly [K in Key]?: string };

/** A URL's path, query and fragment, each optional. */
export interface Path {
  /** The path, starting with `/`. */
  pathname?: string;
  /** The query, starting with `?`, or empty. */
  search?: string;
  /** The fragment, starting with `#`, or empty. */
  hash?: string;
}

/** Where a link or a navigation goes: a URL relative to the current route, or its parts. */
export type To = string | Path;

/** Whether a relative path climbs the route hierarchy (`route`) or the URL's segments (`path`). */
export type RelativeRoutingType = 'route' | 'path';

/**
 * A history entry the router renders. Its state is untyped by default: name
 * the type the navigation passed.
 */
// biome-ignore lint/suspicious/noExplicitAny: state is what a navigation passed, typed by the reader
export interface Location<State = any> {
  pathname: string;
  search: string;
  hash: string;
  /** The state the navigation that made the entry passed, `null` when it passed none. */
  state: State;
  /** A key unique to the history entry. */
  key: string;
}

/** The HTTP methods a form or a submission can use. */
export type FormMethod = 'get' | 'post' | 'put' | 'patch' | 'delete' | 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';

/** The navigation in flight, or `idle` when none is. */
export interface Navigation {
  state: 'idle' | 'loading' | 'submitting';
  /** Where the navigation goes, while it runs. */
  location?: Location;
  formMethod?: FormMethod;
  formAction?: string;
  formData?: FormData;
}

/** The options of a navigation. */
export interface NavigateOptions {
  /** Replaces the current history entry instead of pushing a new one. */
  replace?: boolean;
  /** The state of the new history entry, read back with `useLocation().state`. */
  state?: unknown;
  /** Keeps the scroll position instead of scrolling to the top or the fragment. */
  preventScrollReset?: boolean;
  /** Whether a relative `to` resolves from the route hierarchy or the URL's segments. */
  relative?: RelativeRoutingType;
  /**
   * Whether the loaders of the routes that stay run again; new routes always
   * load, and a route's `shouldRevalidate` still decides.
   */
  defaultShouldRevalidate?: boolean;
}

/** Navigates to a location, or steps through the history by a number of entries. */
export interface NavigateFunction {
  (to: To, options?: NavigateOptions): void | Promise<void>;
  (delta: number): void | Promise<void>;
}

/**
 * What a submission sends, always as form fields: a form, a button or input of
 * a form, its data, or a record of field names to values. A JSON or text body
 * is not sent: post a `FormData` instead.
 */
export type SubmitTarget =
  | HTMLFormElement
  | HTMLButtonElement
  | HTMLInputElement
  | FormData
  | URLSearchParams
  | Record<string, string>
  | null;

/** The options of a fetcher's submission. */
export interface SubmitOptions {
  /** The method, `get` by default. */
  method?: FormMethod;
  /** The address the submission posts to, the current route's by default. */
  action?: string;
  /** How the form fields are encoded; a JSON or text body is not sent. */
  encType?: 'application/x-www-form-urlencoded' | 'multipart/form-data';
  /** Keeps the scroll position after the submission. */
  preventScrollReset?: boolean;
  /** Whether a relative `action` resolves from the route hierarchy or the URL's segments. */
  relative?: RelativeRoutingType;
  /**
   * Whether the page's loaders run again after the action, `true` by default;
   * a route's `shouldRevalidate` still decides and receives this value.
   */
  defaultShouldRevalidate?: boolean;
}

/** A fetcher's state, outside any navigation. */
// biome-ignore lint/suspicious/noExplicitAny: the data is what the route answered, typed by the reader
export interface Fetcher<TData = any> {
  state: 'idle' | 'loading' | 'submitting';
  /** What the last load or submission returned. */
  data: TData | undefined;
  formMethod?: FormMethod;
  formAction?: string;
  formData?: FormData;
}

/** The props of a fetcher's form. */
export type FetcherFormProps = Omit<FormProps, 'navigate' | 'fetcherKey' | 'replace' | 'state'>;

/** A fetcher: loads or submits without navigating, with a form bound to it. */
// biome-ignore lint/suspicious/noExplicitAny: the data is what the route answered, typed by the reader
export interface FetcherWithComponents<TData = any> extends Fetcher<TData> {
  /** Loads a route's data at `href`. */
  load(href: string): Promise<void>;
  /** Submits `target` to an action. */
  submit(target: SubmitTarget, options?: SubmitOptions): Promise<void>;
  /** A form that submits through this fetcher. */
  Form: React.ForwardRefExoticComponent<FetcherFormProps & React.RefAttributes<HTMLFormElement>>;
}

/** The props of a router form. */
export interface FormProps extends Omit<React.FormHTMLAttributes<HTMLFormElement>, 'method' | 'action' | 'encType'> {
  /** The method, `get` by default. */
  method?: FormMethod;
  /** How the form fields are encoded; a JSON or text body is not sent. */
  encType?: SubmitOptions['encType'];
  /** The address the form posts to, the current route's by default. */
  action?: string;
  /** Whether a relative `action` resolves from the route hierarchy or the URL's segments. */
  relative?: RelativeRoutingType;
  /** Replaces the current history entry instead of pushing a new one. */
  replace?: boolean;
  /** The state of the new history entry. */
  state?: unknown;
  /** Keeps the scroll position after the submission. */
  preventScrollReset?: boolean;
  /** Submits as a document request instead of through the router. */
  reloadDocument?: boolean;
  /** `false` submits through a fetcher instead of navigating. */
  navigate?: boolean;
  /** The key of the fetcher a form that does not navigate submits through. */
  fetcherKey?: string;
  /**
   * Whether the page's loaders run again after the action, `true` by default;
   * a route's `shouldRevalidate` still decides and receives this value.
   */
  defaultShouldRevalidate?: boolean;
}

/** The props of the router link, without the framework's own. */
export interface RouterLinkProps extends Omit<React.AnchorHTMLAttributes<HTMLAnchorElement>, 'href'> {
  /** Where the link goes. */
  to: To;
  /** Replaces the current history entry instead of pushing a new one. */
  replace?: boolean;
  /** The state of the new history entry. */
  state?: unknown;
  /** Keeps the scroll position instead of scrolling to the top or the fragment. */
  preventScrollReset?: boolean;
  /** Loads the target as a new document instead of navigating in the router. */
  reloadDocument?: boolean;
  /** Whether a relative `to` resolves from the route hierarchy or the URL's segments. */
  relative?: RelativeRoutingType;
  /** Whether the loaders of the routes that stay run again; new routes always load. */
  defaultShouldRevalidate?: boolean;
}

/** Sets the query of the current location, from a value or from the current params. */
export type SetURLSearchParams = (
  next?: URLSearchParamsInit | ((previous: URLSearchParams) => URLSearchParamsInit),
  options?: NavigateOptions,
) => void;

/** What a query can be built from. */
export type URLSearchParamsInit = string | [string, string][] | Record<string, string | string[]> | URLSearchParams;

/** A path pattern a location matched. */
export interface PathMatch<ParamKey extends string = string> {
  params: Params<ParamKey>;
  pathname: string;
  pathnameBase: string;
  pattern: { path: string; caseSensitive?: boolean; end?: boolean };
}

/** Runs the page's loaders again, outside a navigation. */
export interface Revalidator {
  revalidate(): Promise<void>;
  state: 'idle' | 'loading';
}

/**
 * A response a loader, an action or the router raised, as an error boundary
 * receives it: a 4xx or a 5xx, with its body as `data`. Narrow an unknown
 * error to it with `isRouteErrorResponse`.
 */
export interface ErrorResponse {
  status: number;
  statusText: string;
  /** The response's body: its JSON, its text, or the error data of an `HttpException`. */
  // biome-ignore lint/suspicious/noExplicitAny: the body is whatever the loader or the action threw
  data: any;
}

/** What a route's loader or action receives. */
export interface LoaderFunctionArgs {
  request: Request;
  params: Params;
  context?: unknown;
}

/** What a route's action receives. */
export type ActionFunctionArgs = LoaderFunctionArgs;

/** A route's loader: the data its components read. */
export type LoaderFunction = (args: LoaderFunctionArgs) => unknown;

/** A route's action: what a submission to it answers. */
export type ActionFunction = (args: ActionFunctionArgs) => unknown;

/** What a route's `shouldRevalidate` receives. */
export interface ShouldRevalidateFunctionArgs {
  currentUrl: URL;
  currentParams: Params;
  nextUrl: URL;
  nextParams: Params;
  formMethod?: string;
  formAction?: string;
  formEncType?: string;
  formData?: FormData;
  actionStatus?: number;
  actionResult?: unknown;
  /** What the router would do without the route's answer. */
  defaultShouldRevalidate: boolean;
}

/** Whether a route's loader runs again after a navigation or a submission. */
export type ShouldRevalidateFunction = (args: ShouldRevalidateFunctionArgs) => boolean;

/** A route of the route table. */
export interface RouteObject {
  id?: string;
  path?: string;
  index?: boolean;
  caseSensitive?: boolean;
  children?: RouteObject[];
  /** The route's loader: the data its components read. */
  loader?(args: LoaderFunctionArgs): unknown;
  /** The route's action: what a submission to it answers. */
  action?(args: ActionFunctionArgs): unknown;
  /** Whether the route's loader runs again after a navigation or a submission. */
  shouldRevalidate?(args: ShouldRevalidateFunctionArgs): boolean;
  /** Loads the rest of the route's fields once, the first time it matches. */
  lazy?(): Promise<Partial<Omit<RouteObject, 'id' | 'path' | 'index' | 'caseSensitive' | 'children' | 'lazy'>>>;
  /**
   * The fields `lazy` loads, from the route's module once it is evaluated: hydration reads the
   * module the page imported before the entry ran, without waiting on an `import()`.
   */
  fromModule?(
    module: unknown,
  ): Partial<Omit<RouteObject, 'id' | 'path' | 'index' | 'caseSensitive' | 'children' | 'lazy'>>;
  element?: React.ReactNode | null;
  errorElement?: React.ReactNode | null;
  Component?: React.ComponentType | null;
  ErrorBoundary?: React.ComponentType | null;
  handle?: unknown;
}

/** A route a location matched, with its params. */
export interface RouteMatch {
  route: RouteObject;
  params: Params;
  pathname: string;
  pathnameBase: string;
}

/** The router's state a navigation subscriber reads. */
export interface RouterState {
  location: Location;
  matches: RouteMatch[];
  navigation: Navigation;
}
