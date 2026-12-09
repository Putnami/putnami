import { createMemoryHistory, type MemoryHistory } from '../../../src/shared/router/history';
import type { HydrationData } from '../../../src/shared/router/hydration';
import { createRouter, type Router } from '../../../src/shared/router/router';
import type { LoaderArgs, RouteObject } from '../../../src/shared/router/types';

/** A promise resolved or rejected from outside. */
export interface Deferred<T = unknown> {
  promise: Promise<T>;
  resolve(value: T): void;
  reject(error: unknown): void;
}

export function deferred<T = unknown>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

/** Lets every pending promise callback run. */
export const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

/** A loader that records its calls and answers `value(args)`. */
export function recorded(value: (args: LoaderArgs) => unknown = ({ request }) => new URL(request.url).pathname) {
  const calls: LoaderArgs[] = [];
  const loader = (args: LoaderArgs) => {
    calls.push(args);
    return value(args);
  };
  return { loader, calls };
}

export interface Harness {
  router: Router;
  history: MemoryHistory;
}

export function start(
  routes: RouteObject[],
  url = '/',
  opts: { basename?: string; hydrationData?: HydrationData; entries?: string[]; initialIndex?: number } = {},
): Harness {
  const history = createMemoryHistory(opts.entries ?? [url], {
    origin: 'https://app.test',
    initialIndex: opts.initialIndex,
  });
  const router = createRouter({ routes, history, basename: opts.basename, hydrationData: opts.hydrationData });
  router.initialize();
  return { router, history };
}

export const ids = (router: Router) => router.state.matches.map((m) => m.route.id);
export const paths = (history: MemoryHistory) => history.entries.map((e) => e.pathname + e.search + e.hash);

/** An error boundary the core only needs to find on a route: it never renders here. */
export const boundary = (): null => null;
