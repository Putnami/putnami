import React, { useCallback, useContext, useEffect, useId, useMemo } from 'react';
import { createPath } from '../../shared/router/paths';
import type { NavigateOptions as CoreNavigateOptions } from '../../shared/router/router';
import { stripBasename } from '../../shared/router/route-table';
import type { Path, RouteMatch } from '../../shared/router/types';
import type {
  FetcherFormProps,
  FetcherWithComponents,
  FormProps,
  RelativeRoutingType,
  SubmitOptions,
  SubmitTarget,
} from '../../shared/router.types';
import { type BindingRouter, RouteContext, useRouter, useRouterState } from './contexts';
import { matchesTo, resolveFrom } from './resolve';

/**
 * Forms and fetchers on the Putnami router. A submission goes through the
 * route's action, which the framework's generated routes post with the CSRF
 * token in its header; a `get` form navigates with the form's query.
 */

interface SubmitRequest extends SubmitOptions {
  navigate?: boolean;
  fetcherKey?: string;
  replace?: boolean;
  state?: unknown;
}

/**
 * The address a form posts to, as React Router writes it: the current route
 * with the location's query when the form names none, `?index` added for an
 * index route, under the basename.
 */
function formActionOf(
  router: BindingRouter,
  matches: RouteMatch[],
  location: { pathname: string; search: string },
  action: string | undefined,
  relative?: RelativeRoutingType,
): string {
  const path: Path = { ...resolveFrom(action ?? '.', matches, location.pathname, relative) };
  if (action === undefined) {
    const params = new URLSearchParams(location.search);
    const index = params.getAll('index');
    if (index.includes('')) {
      params.delete('index');
      for (const value of index) if (value) params.append('index', value);
    }
    const search = params.toString();
    path.search = search ? `?${search}` : '';
  }
  if ((!action || action === '.') && matches[matches.length - 1]?.route.index) {
    path.search = path.search ? path.search.replace(/^\?/, '?index&') : '?index';
  }
  return router.createHref(path);
}

function useFormAction(action: string | undefined, relative?: RelativeRoutingType): string {
  const { matches } = useContext(RouteContext);
  return formActionOf(useRouter(), matches, useRouterState().location, action, relative);
}

/** Whether a query carries a naked `index`: the address of an index route, not its layout. */
const hasIndex = (href: string) =>
  new URLSearchParams(href.replace(/#.*$/, '').split('?')[1] ?? '').getAll('index').includes('');

const ENC_TYPES = ['application/x-www-form-urlencoded', 'multipart/form-data', 'application/json', 'text/plain'];

/** An encoding attribute's value, when it names one a form knows. */
const validEncType = (value: string | null | undefined) => (value && ENC_TYPES.includes(value) ? value : undefined);

/** The form a target submits: itself, or the form of its button or input. */
const formOf = (target: SubmitTarget): HTMLFormElement | undefined =>
  target && typeof target === 'object' && 'tagName' in target
    ? ((target as HTMLButtonElement).form ?? (target as unknown as HTMLFormElement))
    : undefined;

/** What a submission sends and where, as React Router reads a target: a form, its submitter, data or a record. */
export function submissionOf(
  target: SubmitTarget,
  options: SubmitRequest,
  basename: string | undefined,
): { action: string | undefined; method: string; formData: FormData; encType: string } {
  let { action, method, encType } = options;
  let formData: FormData;
  if (target && typeof target === 'object' && 'tagName' in target) {
    // A form, or the button or input that submits one.
    const form = formOf(target) as HTMLFormElement;
    const submitter = target === form ? undefined : (target as HTMLButtonElement);
    const written = submitter?.getAttribute('formaction') ?? form.getAttribute('action');
    action ??= written === null ? undefined : (stripBasename(written, basename) ?? written);
    method ??= (submitter?.getAttribute('formmethod') ?? form.getAttribute('method') ?? undefined) as typeof method;
    // A submitter's encoding the browser does not know falls back to its form's, as React Router reads them.
    encType ??= (validEncType(submitter?.getAttribute('formenctype')) ??
      validEncType(form.getAttribute('enctype'))) as typeof encType;
    if (/json|plain/.test(encType ?? '')) throw new Error(`Unsupported encType ${encType}`);
    try {
      formData = new FormData(form, submitter);
    } catch {
      formData = new FormData(form);
      if (submitter?.name) formData.append(submitter.name, submitter.value);
    }
  } else if (/json|plain/.test(encType ?? '')) throw new Error(`Unsupported encType ${encType}`);
  else if (target instanceof FormData) formData = target;
  else {
    formData = new FormData();
    for (const [key, value] of new URLSearchParams((target ?? {}) as Record<string, string>))
      formData.append(key, value);
  }
  // An encoding the router does not know is URL-encoded, as React Router reads it.
  const known = encType === 'multipart/form-data' ? encType : 'application/x-www-form-urlencoded';
  return { action, method: method ?? 'get', formData, encType: known };
}

/** Submits a target through the router: a navigation, or the fetcher `fetcherKey` when it does not navigate. */
function useSubmitter(): (target: SubmitTarget, options?: SubmitRequest) => Promise<void> {
  const router = useRouter();
  const { matches } = useContext(RouteContext);
  const owner = matches[matches.length - 1]?.route.id;
  // Stable for the route: the address and the location are read when it submits.
  return useCallback(
    (target, options = {}) => {
      const { location } = router.state;
      const from = matchesTo(router, owner);
      const address = (action: string | undefined) => {
        const href = formActionOf(router, from, location, action, options.relative);
        return stripBasename(href, router.basename) ?? href;
      };
      // An action the call names resolves from the route, as a form's does; a form's own is already resolved.
      const named = options.action === undefined ? options : { ...options, action: address(options.action) };
      const { action, method, formData, encType } = submissionOf(target, named, router.basename);
      const href = action ?? address(undefined);
      const formMethod = method.toUpperCase();
      const mutation = formMethod !== 'GET';
      const shared: CoreNavigateOptions = {
        formMethod,
        formData,
        formEncType: encType,
        preventScrollReset: options.preventScrollReset,
        defaultShouldRevalidate: options.defaultShouldRevalidate,
      };
      if (options.navigate === false || options.fetcherKey !== undefined) {
        const key = options.fetcherKey ?? `fetcher-${++fetcherSeed}`;
        if (mutation) return router.fetch(key, owner, href, shared);
        // A `get` loads the route with the form's fields as its query, an index route's `index` kept.
        const params = new URLSearchParams(formData as unknown as Record<string, string>);
        if (hasIndex(href)) params.append('index', '');
        const search = params.toString();
        return router.fetch(key, owner, href.replace(/[?#].*$/, '') + (search ? `?${search}` : ''));
      }
      // A mutation that posts to the current URL replaces its entry, as React Router decides it.
      const replace = options.replace ?? (mutation && href === location.pathname + location.search ? true : undefined);
      // The page a document submission comes back to has fresh fields: reset the ones that stayed mounted.
      const form = formOf(target);
      const onReturn = mutation && form ? () => form.reset() : undefined;
      return router.navigate(href, { ...shared, replace, state: options.state, onReturn });
    },
    [router, owner],
  );
}

let fetcherSeed = 0;

/**
 * A form the router submits: a `get` navigates with the form's query, any
 * other method posts to the route's action and runs the page's loaders again
 * unless it says `defaultShouldRevalidate={false}`. With `navigate={false}`,
 * or a `fetcherKey`, it submits through a fetcher.
 */
export const Form = /* @__PURE__ */ React.forwardRef<HTMLFormElement, FormProps>(function Form(
  {
    method = 'get',
    action,
    relative,
    replace,
    state,
    preventScrollReset,
    reloadDocument,
    navigate,
    fetcherKey,
    defaultShouldRevalidate,
    onSubmit,
    ...props
  },
  ref,
) {
  const submitTarget = useSubmitter();
  const formAction = useFormAction(action, relative);
  const handleSubmit = (event: Parameters<NonNullable<FormProps['onSubmit']>>[0]) => {
    onSubmit?.(event);
    if (event.defaultPrevented) return;
    event.preventDefault();
    const submitter = (event.nativeEvent as unknown as SubmitEvent).submitter as
      | HTMLButtonElement
      | HTMLInputElement
      | null;
    void submitTarget(submitter ?? event.currentTarget, {
      method: (submitter?.getAttribute('formmethod') as FormProps['method'] | null) ?? method,
      navigate,
      fetcherKey,
      replace,
      state,
      relative,
      preventScrollReset,
      defaultShouldRevalidate,
    });
  };
  return (
    <form
      ref={ref}
      method={method.toLowerCase() === 'get' ? 'get' : 'post'}
      action={formAction}
      onSubmit={reloadDocument ? onSubmit : handleSubmit}
      {...props}
    />
  );
});

const IDLE = { state: 'idle' as const, data: undefined };

/**
 * Returns a fetcher: it loads a route's data or submits to an action without
 * navigating, with a `Form` bound to it. A submission runs the page's loaders
 * again after its action unless it says `defaultShouldRevalidate: false`. The
 * fetcher's errors go to the boundary of the route that renders it.
 */
// biome-ignore lint/suspicious/noExplicitAny: the data is what the route answered, typed by the reader
export function useFetcher<TData = any>({ key: given }: { key?: string } = {}): FetcherWithComponents<TData> {
  const router = useRouter();
  const generated = useId();
  const key = given ?? generated;
  const { matches } = useContext(RouteContext);
  const { fetchers } = useRouterState();
  const owner = matches[matches.length - 1]?.route.id;
  const submitTarget = useSubmitter();
  const fetcher = fetchers.get(key) ?? IDLE;
  // Stable for the key and the route: an effect that depends on them runs once.
  const load = useCallback(
    (href: string) => {
      const from = matchesTo(router, owner);
      const path = resolveFrom(href, from, router.state.location.pathname);
      // `.` from an index route loads the index route, not its layout, as React Router reads it.
      if ((href === '.' || href === '') && from[from.length - 1]?.route.index)
        path.search = path.search ? path.search.replace(/^\?/, '?index&') : '?index';
      return router.fetch(key, owner, createPath(path));
    },
    [router, key, owner],
  );
  const submit = useCallback(
    (target: SubmitTarget, options: SubmitOptions = {}) =>
      submitTarget(target, { ...options, navigate: false, fetcherKey: key }),
    [submitTarget, key],
  );
  useEffect(() => {
    router.retainFetcher(key);
    return () => router.deleteFetcher(key);
  }, [router, key]);
  const FetcherForm = useMemo(
    () =>
      React.forwardRef<HTMLFormElement, FetcherFormProps>(function FetcherForm(props, ref) {
        return <Form {...props} ref={ref} navigate={false} fetcherKey={key} />;
      }),
    [key],
  );
  return useMemo(
    () => ({
      ...fetcher,
      data: fetcher.data as TData | undefined,
      load,
      submit,
      Form: FetcherForm,
    }),
    [fetcher, load, submit, FetcherForm],
  ) as FetcherWithComponents<TData>;
}
