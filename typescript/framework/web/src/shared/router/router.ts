import { createBrowserHistory, createKey, type RouterHistory } from './history';
import { deserializeErrors, type HydrationData } from './hydration';
import { createPath, joinBasename, parsePath, resolveTo } from './paths';
import { internalError, type Outcome, outcomeOf, RELOAD_DOCUMENT_HEADER, settle } from './responses';
import {
  boundaryIdOf,
  isHashChangeOnly,
  normalizeRedirect,
  notFound,
  resolveLazy,
  targetMatchOf,
} from './route-loading';
import { createRouteTable, matchRoutes, rendersPage, stripBasename } from './route-table';
import type { Location, Path, RouteMatch, RouteObject, ShouldRevalidateArgs, Submission } from './types';

/**
 * The browser router: it matches a location, runs the loaders of its routes,
 * submits to actions, runs keyed fetchers and steps through a history, with
 * the semantics `@putnami/web` reads from React Router. It holds no React:
 * the provider and the hooks subscribe to its state.
 */

export interface Navigation extends Submission {
  state: 'idle' | 'loading' | 'submitting';
  location?: Location;
}

export interface Fetcher extends Submission {
  state: 'idle' | 'loading' | 'submitting';
  data?: unknown;
}

export interface RouterState {
  historyAction: 'POP' | 'PUSH' | 'REPLACE';
  /** The current location, below the basename. */
  location: Location;
  matches: RouteMatch[];
  loaderData: Record<string, unknown>;
  actionData: Record<string, unknown> | null;
  errors: Record<string, unknown> | null;
  navigation: Navigation;
  revalidation: 'idle' | 'loading';
  fetchers: Map<string, Fetcher>;
  initialized: boolean;
  /** A saved position to restore, false to leave the scroll, null to scroll to the top or the hash. */
  restoreScrollPosition: number | false | null;
  preventScrollReset: boolean;
}

export interface NavigateOptions {
  /**
   * Called once the page a submission's action redirected to is shown, when it
   * is the page the submission left: a document submission shows a fresh one.
   */
  onReturn?: () => void;
  replace?: boolean;
  state?: unknown;
  preventScrollReset?: boolean;
  formMethod?: string;
  formData?: FormData;
  /** How the submission encoded its fields, URL-encoded by default; a route's `shouldRevalidate` reads it. */
  formEncType?: string;
  /**
   * Whether the loaders of routes that stay run again, after a submission or a
   * navigation; new routes always load, and a route's `shouldRevalidate` still
   * decides.
   */
  defaultShouldRevalidate?: boolean;
}

export interface RouterInit {
  routes: RouteObject[];
  history: RouterHistory;
  basename?: string;
  hydrationData?: HydrationData;
  /**
   * Whether the router renders the page `matches` ends on; a redirect to a
   * page it does not render loads a new document. By default, any match but a
   * bare not-found catch-all.
   */
  rendersPage?: (matches: RouteMatch[] | undefined) => boolean;
  /**
   * Loads the data of the routes a navigation or a revalidation runs, in one
   * call: the seam where the framework plugs one data request per navigation.
   * By default, each route's own loader runs on its own, in parallel.
   */
  loadMatches?: LoadMatches;
}

/**
 * Loads the data of `matches` for one navigation or revalidation. `load` runs
 * one route's own loader; the answer holds one settled result per match, in
 * order: a fulfilled value is what the loader returned, a rejected reason what
 * it threw.
 */
export type LoadMatches = (args: {
  request: Request;
  matches: RouteMatch[];
  load: (match: RouteMatch) => Promise<unknown>;
}) => Promise<PromiseSettledResult<unknown>[]>;

const loadEach: LoadMatches = ({ matches, load }) => Promise.allSettled(matches.map(load));

/** What a route's `shouldRevalidate` reads of a submission, as React Router passes it. */
type SubmissionResult = Submission & { formEncType?: string; actionResult?: unknown; actionStatus?: number };

const URL_ENCODED = 'application/x-www-form-urlencoded';
/** What a submission's action answered, kept so that a revalidation restarting its loaders does not send it again. */
type ActionResult = {
  actionData: Record<string, unknown> | null;
  actionError: Record<string, unknown> | null;
  submission: SubmissionResult;
  actionStatus: number | undefined;
};
type StepOptions = NavigateOptions & {
  force?: boolean;
  /** A revalidation the router or `revalidate()` started on the current location. */
  revalidating?: boolean;
  /** The step reloads the loaded fetchers too: it restarts behind a revalidation or a mutation. */
  refetch?: boolean;
  resume?: ActionResult;
  /** The first load of a page the hydration payload did not complete. */
  initial?: boolean;
};
type Step = { historyAction: RouterState['historyAction']; location: Location; options: StepOptions };

const IDLE: Navigation = { state: 'idle' };
const IDLE_FETCHER: Fetcher = { state: 'idle' };

/**
 * The errors of a step after a failed action, as React Router merges them: the
 * action error takes the place of the first loader error, or its own boundary.
 */
function withActionError(
  errors: Record<string, unknown> | null,
  actionError: Record<string, unknown> | null,
): Record<string, unknown> | null {
  if (!actionError) return errors;
  const first = errors && Object.keys(errors)[0];
  return first ? { ...errors, [first]: Object.values(actionError)[0] } : actionError;
}

/** The matches with a loader whose errors `boundary` renders. */
const reportingTo = (matches: RouteMatch[], boundary: string) =>
  matches.filter((m, i) => m.route.loader && boundaryIdOf(matches, i) === boundary);

const isMutation = (method: string | undefined): method is string =>
  method !== undefined && method.toUpperCase() !== 'GET';

export type Router = ReturnType<typeof createRouter>;

export function createRouter(init: RouterInit) {
  const { history, basename } = init;
  const routes = init.routes;
  const table = createRouteTable(routes);
  const renders = init.rendersPage ?? rendersPage;
  const listeners = new Set<(state: RouterState) => void>();
  /** The href each loaded fetcher reads, and the route that owns it: its errors go to that route's boundary. */
  const fetcherKeys = new Map<string, { href: string; owner: string | undefined }>();
  const fetcherControllers = new Map<string, AbortController>();
  /** Fetchers whose component unmounted while they ran: removed once they settle. */
  const deleting = new Set<string>();
  /** How many components use each fetcher key: one unmount of a key used twice keeps it. */
  const fetcherMounts = new Map<string, number>();
  /**
   * Fetcher actions completed that reload the page (`mutations`), the count
   * the page's data reflects (`freshAt`), and the count the last fetcher
   * reload that landed read behind (`landedAt`): a navigation that starts or
   * commits behind a mutation loads every loader, and an older reload never
   * overwrites a newer one.
   */
  let mutations = 0;
  let freshAt = 0;
  let landedAt = 0;
  /** The navigation in flight: a revalidation restarts it, a newer step aborts it. */
  let pending: (Step & { controller: AbortController; resume?: ActionResult }) | undefined;
  const loadMatches = init.loadMatches ?? loadEach;
  let navigationId = 0;
  const scrollPositions: Record<string, number> = {};
  let getScrollKey = (location: Location) => location.key;
  let unlisten: (() => void) | undefined;
  /** Whether the first page's load started: a second `initialize()` starts none. */
  let loadingFirstPage = false;

  /** A history location below the basename; one outside it keeps its path, which matches nothing. */
  const fromHistory = (location: Location): Location => ({
    ...location,
    pathname: stripBasename(location.pathname, basename) ?? location.pathname,
  });
  const toHistory = (location: Location): Location => ({
    ...location,
    pathname: joinBasename(basename, location.pathname),
  });
  const urlOf = (path: Path) =>
    new URL(createPath({ ...path, pathname: joinBasename(basename, path.pathname ?? '/') }), history.origin);
  /**
   * The path the routes match for a path below the basename: a rewrite renders the page of another path under
   * the URL, and the server names that path in the hydration data of the page it rendered.
   */
  const routedPaths = new Map<string, string>();
  const routed = (pathname: string) => routedPaths.get(pathname) ?? pathname;
  const matchAt = (pathname: string) => matchRoutes(table, routed(pathname));
  // A loader or an action of a rewritten page requests the client's URL: the server rewrites it as it rewrote the page.
  const requestOf = (url: URL, signal: AbortSignal, method = 'GET', body?: FormData) =>
    new Request(url, { method, signal, ...(body ? { body } : {}) });
  const outsideBasename = (pathname: string) => stripBasename(pathname, basename) === undefined;

  const initialLocation = fromHistory(history.location());
  const hydration = init.hydrationData;
  if (hydration?.routedPath !== undefined) routedPaths.set(initialLocation.pathname, hydration.routedPath);
  const initialErrors = deserializeErrors(hydration?.errors);
  const missing = notFound(table);
  const matched = outsideBasename(history.location().pathname) ? undefined : matchAt(initialLocation.pathname);
  const initialMatches = matched ?? missing.matches;
  // Routes from the first error boundary down render no data: only the routes above it need theirs.
  const firstError = initialErrors ? initialMatches.findIndex((m) => m.route.id in initialErrors) : -1;
  const hydrated =
    hydration !== undefined &&
    initialMatches.every(
      (m, i) =>
        // A route module still to load may bring a loader: the router loads the first page itself.
        (!m.route.loader && !m.route.lazy) ||
        (firstError >= 0 && i >= firstError) ||
        (hydration.loaderData !== undefined && m.route.id in hydration.loaderData),
    );

  let state: RouterState = {
    historyAction: 'POP',
    location: initialLocation,
    matches: initialMatches,
    loaderData: hydration?.loaderData ?? {},
    actionData: hydration?.actionData ?? null,
    errors: initialErrors ?? (matched ? null : missing.errors),
    navigation: IDLE,
    revalidation: 'idle',
    fetchers: new Map(),
    initialized: hydrated || !matched,
    // A hydrated page keeps the reader's scroll, as React Router starts it: every render of it reads false.
    restoreScrollPosition: hydration !== undefined ? false : null,
    preventScrollReset: false,
  };

  const update = (next: Partial<RouterState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener(state);
  };

  const setFetcher = (key: string, fetcher: Fetcher) => {
    const fetchers = new Map(state.fetchers);
    fetchers.set(key, fetcher);
    update({ fetchers });
  };

  /**
   * Follows a redirect a loader or an action answered: in the router when it
   * renders the target, as a new document otherwise, or when the response asks
   * for one or leaves the origin. The promise settles with the router's step.
   */
  const followRedirect = (
    response: Response,
    replace: boolean,
    step: { preventScrollReset?: boolean } = {},
  ): Promise<void> | undefined => {
    const target = response.headers.get('Location') as string;
    const url = new URL(target, urlOf(state.location));
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return undefined;
    const pathname = stripBasename(url.pathname, basename);
    if (
      response.headers.has(RELOAD_DOCUMENT_HEADER) ||
      url.origin !== history.origin ||
      pathname === undefined ||
      !renders(matchAt(pathname))
    ) {
      history.assign(url.origin === history.origin ? url.pathname + url.search + url.hash : url.href);
      return undefined;
    }
    const to = { pathname, search: url.search, hash: url.hash };
    return navigate(to, {
      replace: replace || createPath(to) === createPath(state.location),
      preventScrollReset: step.preventScrollReset,
    });
  };

  /** Which matched loaders run for a step from the current state to `nextUrl`. */
  const loadersToRun = (
    matches: RouteMatch[],
    nextUrl: URL,
    submission: SubmissionResult | undefined,
    defaultShouldRevalidate: boolean,
    force: boolean,
  ) => {
    const currentUrl = urlOf(state.location);
    // A step to the same path and query that is not fragment-only (`/a#top` to `/a`) reloads, as in React Router.
    const searchChanged =
      currentUrl.search !== nextUrl.search ||
      currentUrl.pathname + currentUrl.search === nextUrl.pathname + nextUrl.search;
    return matches.filter((m, i) => {
      if (!m.route.loader) return false;
      const current = state.matches[i];
      const isNew = !current || current.route.id !== m.route.id || !(m.route.id in state.loaderData);
      if (isNew) return true;
      const changed =
        current.pathname !== m.pathname || (current.route.path?.endsWith('*') && current.params['*'] !== m.params['*']);
      // The call site's `defaultShouldRevalidate` wins, as in React Router; a route's `shouldRevalidate` decides last.
      const fallback = (force || Boolean(changed) || searchChanged || Boolean(submission)) && defaultShouldRevalidate;
      return m.route.shouldRevalidate
        ? m.route.shouldRevalidate({
            currentUrl,
            currentParams: current.params,
            nextUrl,
            nextParams: m.params,
            ...submission,
            defaultShouldRevalidate: fallback,
          })
        : fallback;
    });
  };

  /** Runs loaders in parallel and returns the next data and errors, or the first redirect. */
  const runLoaders = async (
    matches: RouteMatch[],
    toRun: RouteMatch[],
    url: URL,
    signal: AbortSignal,
    failed: Map<number, unknown> = new Map(),
  ) => {
    let errors: Record<string, unknown> | null = null;
    const request = requestOf(url, signal);
    // One call per navigation or revalidation, through the framework's seam.
    let settled: PromiseSettledResult<unknown>[] = [];
    if (toRun.length)
      try {
        settled = await loadMatches({
          request,
          matches: toRun,
          load: async (m) => m.route.loader?.({ request, params: m.params }),
        });
      } catch (reason) {
        // A seam that fails fails every route it was to load, each at its boundary.
        settled = toRun.map(() => ({ status: 'rejected', reason }));
      }
    const outcomes = await Promise.all(
      toRun.map(async (m, k) =>
        normalizeRedirect(
          await outcomeOf(settled[k] ?? { status: 'rejected', reason: new Error(`No data for route "${m.route.id}"`) }),
          url,
          matches,
          matches.indexOf(m),
          basename,
        ),
      ),
    );
    // The data kept is read once the loaders answered, so a revalidation that landed meanwhile stays.
    const loaderData: Record<string, unknown> = {};
    for (const m of matches) if (m.route.id in state.loaderData) loaderData[m.route.id] = state.loaderData[m.route.id];
    // In match order, a module that failed to load in its match's place: the first error a boundary meets wins.
    for (let i = 0; i < matches.length; i++) {
      const m = matches[i] as RouteMatch;
      const k = toRun.indexOf(m);
      const outcome: Outcome | undefined = failed.has(i) ? { kind: 'error', value: failed.get(i) } : outcomes[k];
      if (!outcome) continue;
      if (outcome.kind === 'redirect') return { redirect: outcome.response };
      if (outcome.kind === 'data') loaderData[m.route.id] = outcome.value;
      else {
        delete loaderData[m.route.id];
        errors ??= {};
        errors[boundaryIdOf(matches, i)] ??= outcome.value;
      }
    }
    return { loaderData, errors };
  };

  /**
   * Reloads the loaded fetchers after a step, as React Router decides it:
   * `fallback` (a submission, a revalidation or an unread mutation) unless the
   * `shouldRevalidate` of a fetcher's route decides otherwise, with the page's
   * URLs and params of the step.
   */
  const revalidateFetchers = (
    step: Omit<ShouldRevalidateArgs, 'defaultShouldRevalidate'>,
    fallback: boolean,
    exceptKey?: string,
  ) => {
    for (const [key, { href, owner }] of fetcherKeys) {
      if (key === exceptKey || state.fetchers.get(key)?.state !== 'idle') continue;
      const path = parsePath(href);
      const matches = matchAt(path.pathname ?? '/');
      const decide = matches && targetMatchOf(matches, path.search, 'loader').route.shouldRevalidate;
      if (decide ? decide({ ...step, defaultShouldRevalidate: fallback }) : fallback) void fetch(key, owner, href);
    }
  };

  /** The URLs and the leaf params of a step from the current state to `matches` at `url`. */
  const stepArgs = (matches: RouteMatch[], url: URL, submission?: SubmissionResult) => ({
    currentUrl: urlOf(state.location),
    currentParams: state.matches[state.matches.length - 1]?.params ?? {},
    nextUrl: url,
    nextParams: matches[matches.length - 1]?.params ?? {},
    ...submission,
  });

  /** Navigates to a path below the basename, a relative one from the current location, or by a history delta. */
  async function navigate(to: string | Path | number, options: NavigateOptions = {}): Promise<void> {
    if (typeof to === 'number') {
      history.go(to);
      return;
    }
    const path = resolveTo(to, [state.location.pathname], state.location.pathname);
    if (options.formData && !isMutation(options.formMethod ?? 'GET')) {
      // A GET form puts its fields in the query, as a browser submits it.
      path.search = `?${new URLSearchParams(options.formData as unknown as Record<string, string>)}`;
      path.hash = '';
    }
    const location: Location = { ...path, state: options.state ?? null, key: createKey() };
    // A navigation to the current URL replaces its entry and, without a fragment, runs every loader again.
    const same = !isMutation(options.formMethod) && createPath(location) === createPath(state.location);
    await startNavigation({
      historyAction: (options.replace ?? same) ? 'REPLACE' : 'PUSH',
      location,
      options: { ...options, force: same && !location.hash },
    });
  }

  async function startNavigation({ historyAction, location, options }: Step): Promise<void> {
    // A step that interrupts a revalidation revalidates too: the data it would have read may be stale.
    const inheritsRevalidation = Boolean(pending?.options.force);
    // A step that interrupts a revalidation reloads the loaded fetchers in its place.
    const inheritsRefetch = Boolean(pending?.options.revalidating || pending?.options.refetch);
    pending?.controller.abort();
    const controller = new AbortController();
    pending = { historyAction, location, options, controller };
    const id = ++navigationId;
    // A mutation no committed step has read yet: this step reads every loader, and the loaded fetchers.
    const behindMutation = mutations > freshAt;
    // A submission counts as a mutation from its start: a step that interrupts it reads every loader again.
    if (isMutation(options.formMethod)) ++mutations;
    const seenMutations = mutations;
    const force = Boolean(options.force) || inheritsRevalidation || seenMutations > freshAt;
    const method = isMutation(options.formMethod) ? options.formMethod.toUpperCase() : undefined;
    const url = urlOf(location);
    const settleStep = () => {
      pending = undefined;
      if (force) freshAt = Math.max(freshAt, seenMutations);
    };
    const commitHistory = () => {
      // The entry left keeps its position, whichever way the step goes.
      if (!options.revalidating) saveScroll();
      if (historyAction === 'PUSH') history.push(toHistory(location));
      else if (historyAction === 'REPLACE') history.replace(toHistory(location));
    };
    const restoreScrollPosition = options.revalidating
      ? false
      : historyAction === 'POP'
        ? (scrollPositions[getScrollKey(location)] ?? null)
        : null;

    // A step that changes only the fragment keeps the data and the scroll of its entry, unless a route's
    // `shouldRevalidate` asks for its loader. A back or forward step that drops the fragment counts too; a link
    // that drops it reloads, as in React Router.
    const hashOnly =
      !method &&
      !force &&
      (historyAction === 'POP'
        ? state.location.pathname === location.pathname && state.location.search === location.search
        : isHashChangeOnly(state.location, location));
    // Only a back or forward step asks: a link that changes only the fragment commits at once, as in React
    // Router. A route without data has nothing to keep and is not asked either.
    const hashRun =
      hashOnly && historyAction === 'POP'
        ? state.matches.filter(
            (m) =>
              m.route.loader &&
              m.route.id in state.loaderData &&
              m.route.shouldRevalidate?.({
                currentUrl: urlOf(state.location),
                currentParams: m.params,
                nextUrl: url,
                nextParams: m.params,
                defaultShouldRevalidate: false,
              }),
          )
        : [];
    // A boundary that holds an error keeps it until every route reporting to it without data reloads: a step that
    // reloads one route there reloads those too.
    if (hashRun.length && state.errors)
      for (const boundary of Object.keys(state.errors)) {
        const reporting = reportingTo(state.matches, boundary);
        if (reporting.some((m) => hashRun.includes(m)))
          for (const m of reporting) if (!(m.route.id in state.loaderData) && !hashRun.includes(m)) hashRun.push(m);
      }
    hashRun.sort((a, b) => state.matches.indexOf(a) - state.matches.indexOf(b));
    if (hashOnly) {
      if (!hashRun.length) {
        commitHistory();
        settleStep();
        update({
          historyAction,
          location,
          actionData: null,
          navigation: IDLE,
          restoreScrollPosition,
          preventScrollReset: Boolean(options.preventScrollReset),
        });
        return;
      }
    }

    // A fragment step keeps its matches, so a fetcher's reload in flight still lands.
    const matches = hashOnly ? state.matches : outsideBasename(url.pathname) ? undefined : matchAt(location.pathname);
    // A server that rewrites requests may render a page for a path the routes do not name: it loads as a new
    // document, as the server answers it.
    if (hydration?.rewrites && !hashOnly && !method && !outsideBasename(url.pathname) && !renders(matches)) {
      settleStep();
      history.assign(url.pathname + url.search + url.hash);
      return;
    }
    if (!matches) {
      commitHistory();
      // A 404 shows no data: nothing on it predates a mutation.
      settleStep();
      freshAt = Math.max(freshAt, seenMutations);
      update({
        historyAction,
        location,
        ...notFound(table),
        loaderData: {},
        actionData: null,
        navigation: IDLE,
        revalidation: 'idle',
        initialized: true,
        restoreScrollPosition,
        preventScrollReset: Boolean(options.preventScrollReset),
      });
      return;
    }

    if (method && !options.resume)
      update({
        navigation: {
          state: 'submitting',
          location,
          formMethod: method,
          formAction: url.pathname + url.search,
          formData: options.formData,
        },
      });
    // A route module that did not load fails in its match's place, and every other matched loader still runs, as
    // in React Router; a submission to it fails as its action would.
    const failures = await resolveLazy(matches);
    if (id !== navigationId) return;

    let actionData: Record<string, unknown> | null = null;
    let actionError: Record<string, unknown> | null = null;
    let submission: SubmissionResult | undefined;
    let actionStatus: number | undefined;
    if (method && options.resume) {
      ({ actionData, actionError, submission, actionStatus } = options.resume);
      if (pending) pending.resume = options.resume;
    } else if (method) {
      const target = targetMatchOf(matches, location.search, 'action', failures);
      const t = matches.indexOf(target);
      const outcome: Outcome = failures.has(t)
        ? { kind: 'error', value: failures.get(t) }
        : target.route.action
          ? normalizeRedirect(
              await settle(() =>
                target.route.action?.({
                  request: requestOf(url, controller.signal, method, options.formData),
                  params: target.params,
                }),
              ),
              url,
              matches,
              matches.indexOf(target),
              basename,
            )
          : { kind: 'error', value: internalError(405) };
      if (id !== navigationId) return;
      if (outcome.kind === 'redirect') {
        // The submission's mutation stays unread: the redirect's page reads every loader again.
        pending = undefined;
        update({ navigation: IDLE });
        const left = state.location;
        const followed = followRedirect(outcome.response, historyAction !== 'PUSH', options);
        if (!options.onReturn || !followed) return;
        await followed;
        const { pathname, search } = state.location;
        if (pathname === left.pathname && search === left.search && !state.errors) options.onReturn();
        return;
      }
      if (outcome.kind === 'error') {
        actionError = { [boundaryIdOf(matches, matches.indexOf(target))]: outcome.value };
        // As React Router reads it: a thrown response tells its status, a thrown `data()` or error none.
        actionStatus = outcome.status;
      } else {
        actionData = { [target.route.id]: outcome.value };
        actionStatus = outcome.status;
      }
      submission = {
        formMethod: method,
        formAction: url.pathname + url.search,
        formEncType: options.formEncType ?? URL_ENCODED,
        formData: options.formData,
        actionResult: outcome.kind === 'data' ? outcome.value : undefined,
        actionStatus,
      };
      if (pending?.controller === controller) pending.resume = { actionData, actionError, submission, actionStatus };
    }

    // After an action that answered a status of 400 or more, only the routes that are new or whose
    // `shouldRevalidate` asks reload, unless the call site says otherwise; after an action error, the routes
    // above its boundary load, as in React Router.
    const revalidates = options.defaultShouldRevalidate ?? !(actionStatus !== undefined && actionStatus >= 400);
    const loadable = actionError
      ? matches.findIndex((m) => actionError !== null && m.route.id in actionError)
      : matches.length;
    const firstError = matches.findIndex((m) => state.errors && m.route.id in state.errors);
    const candidates = hashOnly
      ? hashRun
      : options.initial
        ? // The first load runs only the loaders above the first hydrated error whose data the payload lacks.
          matches
            .slice(0, firstError < 0 ? loadable : Math.min(firstError, loadable))
            .filter((m) => m.route.loader && !(m.route.id in state.loaderData))
        : loadersToRun(matches.slice(0, loadable), url, submission, revalidates, force);
    // A route whose module failed has no loader to run; its failure counts above an action's boundary only.
    const toRun = candidates.filter((m) => !failures.has(matches.indexOf(m)));
    for (const i of failures.keys()) if (i >= loadable) failures.delete(i);
    // A revalidation keeps the navigation idle: `useRevalidator().state` tells it.
    if (toRun.length && !options.revalidating)
      update({
        navigation: {
          state: 'loading',
          location,
          // The navigation shows the submission's method, address and fields, as while it submitted.
          ...(submission && {
            formMethod: submission.formMethod,
            formAction: submission.formAction,
            formData: submission.formData,
          }),
        },
      });
    const result = await runLoaders(matches, toRun, url, controller.signal, failures);
    if (id !== navigationId) return;
    if ('redirect' in result) {
      settleStep();
      update({ navigation: IDLE, revalidation: 'idle' });
      void followRedirect(result.redirect as Response, historyAction !== 'PUSH', options);
      return;
    }
    const step = stepArgs(matches, url, submission);
    // The first load and a fragment step keep the errors of the routes they do not reload.
    const kept: Record<string, unknown> | null = options.initial || hashOnly ? { ...state.errors } : null;
    // A boundary shows what its routes answered now once every route reporting to it without data reloaded.
    if (kept)
      for (const boundary of Object.keys(kept)) {
        const reporting = reportingTo(matches, boundary);
        if (
          reporting.some((m) => toRun.includes(m)) &&
          reporting.every((m) => m.route.id in state.loaderData || toRun.includes(m))
        )
          delete kept[boundary];
      }
    const errors = withActionError(result.errors, actionError);
    commitHistory();
    settleStep();
    update({
      historyAction,
      location,
      matches,
      loaderData: result.loaderData,
      actionData,
      errors: (kept && Object.keys(kept).length) || errors ? { ...kept, ...errors } : null,
      navigation: IDLE,
      revalidation: 'idle',
      initialized: true,
      restoreScrollPosition,
      // A submission that did not redirect keeps the position, as React Router keeps it after a mutation.
      preventScrollReset: Boolean(options.preventScrollReset) || method !== undefined,
    });
    // The loaded fetchers read again behind a submission, a revalidation or an unread mutation, unless their
    // route's `shouldRevalidate` decides otherwise; a fragment step leaves them, as React Router does.
    if (!hashOnly && !options.initial)
      revalidateFetchers(
        step,
        submission
          ? revalidates
          : (options.defaultShouldRevalidate ??
              Boolean(options.revalidating || options.refetch || behindMutation || inheritsRefetch)),
      );
    // A fetcher action finished while these loaders ran: what they read may predate it.
    if (mutations > seenMutations) void reloadPage();
  }

  /**
   * Runs the page's loaders again. A navigation in flight restarts with every
   * loader, so the data it commits is fresh; otherwise the current location
   * reloads. The navigation state stays idle: `revalidation` tells it.
   */
  function reloadPage(): Promise<void> {
    if (pending) {
      // A submission whose action still runs reads every loader once it answers, as React Router leaves it.
      if (isMutation(pending.options.formMethod) && !pending.resume) return Promise.resolve();
      // Otherwise the step restarts its loaders, without sending its submission again.
      return startNavigation({
        ...pending,
        options: { ...pending.options, force: true, refetch: true, resume: pending.resume },
      });
    }
    return startNavigation({
      historyAction: 'REPLACE',
      location: state.location,
      options: { force: true, revalidating: true },
    });
  }

  function revalidate(): Promise<void> {
    update({ revalidation: 'loading' });
    return reloadPage();
  }

  /**
   * Records an error a fetcher met at the nearest boundary of the route that
   * owns it (the root when that route is not on the page, the deepest boundary
   * when no route owns it), and forgets the fetcher, as React Router does.
   */
  const fetcherError = (key: string, owner: string | undefined, value: unknown) => {
    const at = owner === undefined ? state.matches.length - 1 : state.matches.findIndex((m) => m.route.id === owner);
    const boundary = at < 0 ? state.matches[0]?.route.id : boundaryIdOf(state.matches, at);
    removeFetcher(key);
    // The fetcher's error replaces the page's errors, as React Router sets it.
    update(boundary === undefined ? {} : { errors: { [boundary]: value } });
  };

  /**
   * Loads (GET) or submits to (otherwise) the route of `href` for the fetcher
   * `key`, which the route `owner` renders; a newer call on the key aborts it.
   */
  async function fetch(
    key: string,
    owner: string | undefined,
    href: string,
    options: NavigateOptions = {},
  ): Promise<void> {
    fetcherControllers.get(key)?.abort();
    const controller = new AbortController();
    fetcherControllers.set(key, controller);
    try {
      await runFetch(key, owner, href, options, controller);
    } finally {
      if (fetcherControllers.get(key) === controller) {
        fetcherControllers.delete(key);
        if (deleting.delete(key)) removeFetcher(key);
      }
    }
  }

  const removeFetcher = (key: string) => {
    fetcherKeys.delete(key);
    const fetchers = new Map(state.fetchers);
    fetchers.delete(key);
    state = { ...state, fetchers };
  };

  async function runFetch(
    key: string,
    owner: string | undefined,
    href: string,
    options: NavigateOptions,
    controller: AbortController,
  ) {
    const stale = () => controller.signal.aborted;
    const startedAt = navigationId;
    /**
     * Follows a fetcher's redirect, unless a navigation started since: the
     * user moved on, and the redirect only marks the page's data as stale.
     */
    const redirectTo = (response: Response, mutated: boolean) => {
      const follows = navigationId === startedAt;
      // A redirect dropped leaves the fetcher without data, as React Router leaves it.
      setFetcher(key, { state: 'idle', data: follows ? previous?.data : undefined });
      if (follows) void followRedirect(response, false, options);
      else if (mutated && !pending) void reloadPage();
    };
    deleting.delete(key);
    const path = resolveTo(href, [state.location.pathname], state.location.pathname);
    const url = urlOf(path);
    const matches = matchAt(path.pathname);
    const previous = state.fetchers.get(key);
    const method = (options.formMethod ?? 'GET').toUpperCase();
    if (!matches) {
      return fetcherError(key, owner, internalError(404));
    }
    const failures = await resolveLazy(matches);
    if (stale()) return;
    // Only the target's own module failing fails the fetcher: React Router runs it past an ancestor's failure.
    const target = targetMatchOf(matches, path.search, method === 'GET' ? 'loader' : 'action', failures);
    const t = matches.indexOf(target);
    if (failures.has(t)) return fetcherError(key, owner, failures.get(t));
    if (method === 'GET') {
      if (!deleting.has(key)) fetcherKeys.set(key, { href: createPath(path), owner });
      setFetcher(key, { state: 'loading', data: previous?.data });
      const outcome = normalizeRedirect(
        await settle(() =>
          target.route.loader?.({ request: requestOf(url, controller.signal), params: target.params }),
        ),
        url,
        matches,
        matches.indexOf(target),
        basename,
      );
      if (stale()) return;
      if (outcome.kind === 'redirect') return redirectTo(outcome.response, false);
      if (outcome.kind === 'error') return fetcherError(key, owner, outcome.value);
      setFetcher(key, { state: 'idle', data: outcome.value });
      return;
    }
    const submission = { formMethod: method, formAction: url.pathname + url.search, formData: options.formData };
    setFetcher(key, { state: 'submitting', data: previous?.data, ...submission });
    const outcome: Outcome = target.route.action
      ? normalizeRedirect(
          await settle(() =>
            target.route.action?.({
              request: requestOf(url, controller.signal, method, options.formData),
              params: target.params,
            }),
          ),
          url,
          matches,
          matches.indexOf(target),
          basename,
        )
      : { kind: 'error', value: internalError(405) };
    if (stale()) return;
    if (outcome.kind === 'redirect') {
      // The page a redirect reaches reads every loader again: the action may have changed what they show.
      ++mutations;
      return redirectTo(outcome.response, true);
    }
    const answer = outcome.kind === 'data' ? outcome.value : previous?.data;
    if (outcome.kind === 'error') {
      // An action that failed reloads nothing, as React Router skips the loaders after an action error.
      return fetcherError(key, owner, outcome.value);
    }
    // The page's data reads again behind the answer, unless the submission said it changed nothing the page shows.
    const matchesAt = state.matches;
    const current = urlOf(state.location);
    const revalidates = options.defaultShouldRevalidate ?? !(outcome.status !== undefined && outcome.status >= 400);
    // What a route's `shouldRevalidate` reads of this submission, for the page's loaders and the loaded fetchers.
    const asked: SubmissionResult = {
      ...submission,
      formEncType: options.formEncType ?? URL_ENCODED,
      actionResult: answer,
      actionStatus: outcome.status,
    };
    const toRun = loadersToRun(matchesAt, current, asked, revalidates, false);
    // A navigation in flight commits data it read before this action: the mutation makes it reload when it
    // commits, even when the page the action came from has nothing to reload.
    if (!toRun.length && pending && revalidates) ++mutations;
    if (toRun.length) {
      // Only a submission that reloads the page counts: one that skips its reload changes nothing the page shows.
      const mutation = ++mutations;
      setFetcher(key, { state: 'loading', data: answer, ...submission });
      // The page's revalidation belongs to the page, not to this key: a newer call on the key does not abort it.
      const result = await runLoaders(matchesAt, toRun, current, new AbortController().signal);
      if (state.matches === matchesAt) {
        // The page it read is still the one shown (a fragment step keeps it): its data lands, unless a reload
        // that read behind a later mutation landed first.
        if (mutation >= landedAt) {
          if ('redirect' in result) {
            void followRedirect(result.redirect as Response, true);
            return;
          }
          landedAt = mutation;
          freshAt = Math.max(freshAt, mutation);
          // The page's errors are those of this read: an error a loader recovered from leaves.
          update({ loaderData: result.loaderData, errors: result.errors });
          revalidateFetchers(stepArgs(matchesAt, current, asked), revalidates, key);
        }
      } else if (!pending && freshAt < mutation) {
        // A navigation moved to other matches and committed with data that may predate the action: read it again.
        // A navigation still in flight reloads when it commits.
        void reloadPage();
      }
    }
    if (stale()) return;
    setFetcher(key, { state: 'idle', data: answer });
  }

  function saveScroll() {
    scrollPositions[getScrollKey(state.location)] = history.scrollY();
  }

  return {
    get state() {
      return state;
    },
    routes,
    basename,
    /** Listens to back and forward steps and, without a complete hydration payload, loads the first page. */
    initialize() {
      unlisten ??= history.listen((location) =>
        startNavigation({ historyAction: 'POP', location: fromHistory(location), options: {} }),
      );
      if (!state.initialized && !loadingFirstPage) {
        loadingFirstPage = true;
        // Only the routes without data load: a lazy route's module may have brought a loader the payload lacks.
        void startNavigation({
          historyAction: 'REPLACE',
          location: state.location,
          options: { initial: true },
        });
      }
      return this;
    },
    dispose() {
      unlisten?.();
      unlisten = undefined;
      pending?.controller.abort();
      for (const controller of fetcherControllers.values()) controller.abort();
      listeners.clear();
    },
    subscribe(listener: (state: RouterState) => void) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    navigate,
    fetch,
    revalidate,
    /** Counts a component that uses the fetcher's key; a key remounted under the same name keeps its state. */
    retainFetcher(key: string) {
      fetcherMounts.set(key, (fetcherMounts.get(key) ?? 0) + 1);
      deleting.delete(key);
    },
    getFetcher: (key: string) => state.fetchers.get(key) ?? IDLE_FETCHER,
    /** Forgets a fetcher whose component unmounted; one still running finishes its submission first. */
    deleteFetcher(key: string) {
      const mounts = (fetcherMounts.get(key) ?? 1) - 1;
      if (mounts > 0) {
        fetcherMounts.set(key, mounts);
        return;
      }
      fetcherMounts.delete(key);
      if (fetcherControllers.has(key)) deleting.add(key);
      else removeFetcher(key);
    },
    /** The href of a path below the basename. */
    createHref: (to: Path | string) => joinBasename(basename, createPath(typeof to === 'string' ? parsePath(to) : to)),
    /** Seeds the saved positions and the key they are saved under; returns a function that reads them back. */
    enableScrollRestoration(positions: Record<string, number>, getKey?: (location: Location) => string) {
      Object.assign(scrollPositions, positions);
      if (getKey) getScrollKey = getKey;
      return () => Object.assign(positions, scrollPositions);
    },
    saveScroll,
  };
}

/** The router of a browser window, by the kept API's name. */
export function createBrowserRouter(
  routes: RouteObject[],
  opts: Omit<RouterInit, 'routes' | 'history'> & { window?: Window } = {},
): Router {
  return createRouter({ ...opts, routes, history: createBrowserHistory(opts.window ?? window) });
}
