/**
 * The client update runtime of `putnami-dev`: development only.
 *
 * The development entry that generation writes under `putnami-dev` imports
 * this module; the production entry never does, and the production bundle
 * check refuses any `*.dev.*` module. It
 *
 * - registers the component of each page, layout, error and not-found module
 *   with React Fast Refresh, and applies the new one when Bun's dev server
 *   hands the entry an updated module, so the open page keeps its state;
 * - listens to the dev server's events channel: it revalidates the page's
 *   loaders once a restarted server answers, shows an error with its file and
 *   line until it is fixed, reloads one stylesheet, or reloads the page.
 */
import { createElement, type ComponentType, useEffect } from 'react';
import { useRevalidator } from '../bindings/hooks';
import { Outlet } from '../bindings/provider';
import type { RouteObject } from '../../shared/router.types';

/** The events channel the dev server serves. */
export const DEV_EVENTS_PATH = '/_putnami/dev/events';
/** The id of the element that shows an error. */
export const DEV_OVERLAY_ID = 'putnami-dev-error';
/** How long the page waits to see whether Bun's overlay shows the same error. */
const BUN_OVERLAY_WAIT_MS = 300;

/** The part of `react-refresh/runtime` the runtime uses. */
export interface RefreshRuntime {
  register(type: unknown, id: string): void;
  performReactRefresh(): unknown;
}

/** An error the dev server reports, as its events channel carries it. */
export interface DevError {
  code?: string;
  message: string;
  file?: string;
  line?: number;
  column?: number;
  fix?: string;
  docs?: string;
  detail?: string;
  /** The other mistakes the same check found, each with its own file and fix. */
  also?: readonly DevError[];
}

/** A message of the events channel. */
export type DevEvent =
  | { type: 'server' }
  | { type: 'error'; error: DevError }
  | { type: 'recovered' }
  | { type: 'stylesheet'; href: string; previous?: string }
  | { type: 'reload' };

export interface HotRuntime {
  /** Registers the component `module` exports under `id`, the module's specifier in the entry. */
  register(id: string, module: unknown): void;
  /** Applies the new version of the module `id`; reloads the page when it holds no component. */
  update(id: string, module: unknown): void;
  /** The routes with the dev channel at their root, for `hydratePage`. */
  routes(routes: RouteObject[]): RouteObject[];
}

/** The component a route module exports: its default, or the `component` of a page or layout builder. */
export function componentOf(module: unknown): ComponentType | undefined {
  const exported = (module as { default?: unknown } | null | undefined)?.default;
  const component = (exported as { component?: unknown } | null | undefined)?.component ?? exported;
  return typeof component === 'function' ? (component as ComponentType) : undefined;
}

/** What the page does with each event; replaced in tests. */
export interface DevChannelActions {
  revalidate(): void;
  showError(error: DevError): void;
  clearError(): void;
  /** Swaps the stylesheet linked at `previous`, else at `href`, for a fresh copy of `href`. */
  reloadStylesheet(href: string, previous?: string): void;
  reload(): void;
}

let revalidate: (() => void) | undefined;

/** The actions of the page this runtime runs in. */
export function pageActions(doc: Document = document): DevChannelActions {
  return {
    revalidate: () => revalidate?.(),
    showError: (error) => showError(doc, error),
    clearError: () => doc.getElementById(DEV_OVERLAY_ID)?.remove(),
    reloadStylesheet: (href, previous) => reloadStylesheet(doc, href, previous),
    reload: () => doc.defaultView?.location.reload(),
  };
}

/** Applies one event of the channel. */
export function applyDevEvent(event: DevEvent, actions: DevChannelActions): void {
  switch (event.type) {
    case 'server':
      actions.revalidate();
      break;
    case 'error':
      actions.showError(event.error);
      break;
    case 'recovered':
      actions.clearError();
      break;
    case 'stylesheet':
      actions.reloadStylesheet(event.href, event.previous);
      break;
    case 'reload':
      actions.reload();
      break;
  }
}

/**
 * The hot update runtime of the development entry.
 *
 * `refresh` is the React Fast Refresh runtime Bun's dev server registers
 * components with: the project's `react-refresh`, which the entry imports from
 * the project as the dev server does. Without it, Bun uses a copy of its own
 * that no module can reach: an edited component module still updates in place,
 * and an edited page or layout reloads the page.
 */
export function createHotRuntime(
  refresh: RefreshRuntime | undefined,
  actions: DevChannelActions = pageActions(),
): HotRuntime {
  const familyId = (id: string): string => `putnami-route:${id}`;
  const register = (id: string, module: unknown): void => {
    const component = componentOf(module);
    if (component) refresh?.register(component, familyId(id));
  };
  return {
    register,
    update(id, module) {
      // Bun hands no module when the edit does not build: its overlay shows
      // the error, and the next good edit arrives here.
      if (!module) return;
      if (!refresh || !componentOf(module)) {
        actions.reload();
        return;
      }
      register(id, module);
      refresh.performReactRefresh();
    },
    routes(routes) {
      const root = routes[0];
      if (!root) return routes;
      const wrap = (inner: ComponentType | null | undefined): ComponentType => {
        function PutnamiDevRoot(props: object) {
          useDevChannel(actions);
          return inner ? createElement(inner, props) : createElement(Outlet);
        }
        return PutnamiDevRoot;
      };
      if (root.lazy) {
        const lazy = root.lazy as () => Promise<Partial<RouteObject>>;
        root.lazy = (() =>
          lazy().then((resolved) =>
            resolved.element ? resolved : { ...resolved, Component: wrap(resolved.Component) },
          )) as RouteObject['lazy'];
      } else if (!root.element) {
        root.Component = wrap(root.Component);
      }
      return routes;
    },
  };
}

let channel: EventSource | undefined;

/**
 * Opens the dev server's events channel once for the page, and applies each
 * event with `actions`. Returns the channel, or undefined where there is no
 * `EventSource`.
 */
export function openDevChannel(actions: DevChannelActions): EventSource | undefined {
  if (channel || typeof EventSource === 'undefined') return channel;
  channel = new EventSource(DEV_EVENTS_PATH);
  channel.onmessage = (message) => {
    try {
      applyDevEvent(JSON.parse(message.data) as DevEvent, actions);
    } catch {
      // A message this runtime does not read changes nothing.
    }
  };
  return channel;
}

/** Closes the events channel, so the next {@link openDevChannel} opens a new one. */
export function closeDevChannel(): void {
  channel?.close();
  channel = undefined;
}

/** Keeps the page connected to the events channel and lets it revalidate the loaders. */
function useDevChannel(actions: DevChannelActions): void {
  const revalidator = useRevalidator();
  revalidate = () => void revalidator.revalidate();
  useEffect(() => {
    openDevChannel(actions);
  }, [actions]);
}

function showError(doc: Document, error: DevError): void {
  doc.getElementById(DEV_OVERLAY_ID)?.remove();
  const overlay = doc.createElement('div');
  overlay.id = DEV_OVERLAY_ID;
  overlay.setAttribute('role', 'alert');
  overlay.style.cssText =
    'position:fixed;inset:auto 1rem 1rem 1rem;z-index:2147483647;max-height:60vh;overflow:auto;' +
    'padding:1rem 1.25rem;border-radius:.5rem;background:#1f1f23;color:#f4f4f5;border-left:4px solid #ef4444;' +
    'font:13px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;box-shadow:0 8px 30px rgba(0,0,0,.35)';
  const line = (text: string, style = ''): void => {
    const element = doc.createElement('div');
    element.textContent = text;
    if (style) element.style.cssText = style;
    overlay.append(element);
  };
  if (error.code) line(error.code, 'color:#a1a1aa;font-size:11px;text-transform:uppercase;letter-spacing:.05em');
  line(error.message, 'font-weight:600;white-space:pre-wrap');
  if (error.file) {
    const at = [error.file, error.line, error.column].filter((part) => part !== undefined).join(':');
    line(at, 'color:#fca5a5;margin-top:.25rem');
  }
  if (error.fix) line(`Fix: ${error.fix}`, 'margin-top:.5rem;white-space:pre-wrap');
  if (error.docs) line(`See ${error.docs}`, 'margin-top:.25rem;color:#93c5fd');
  if (error.detail) line(error.detail, 'margin-top:.5rem;color:#a1a1aa;white-space:pre-wrap');
  for (const other of error.also ?? []) {
    const at = other.file ? ` (${[other.file, other.line].filter((part) => part !== undefined).join(':')})` : '';
    line(`Also: ${other.message}${at}`, 'margin-top:.5rem;font-weight:600;white-space:pre-wrap');
    if (other.fix) line(`Fix: ${other.fix}`, 'white-space:pre-wrap');
  }
  doc.body.append(overlay);
  // A client module that does not build already shows in Bun's own overlay:
  // the page keeps one.
  doc.defaultView?.setTimeout(() => {
    if (bunOverlayVisible(doc)) overlay.remove();
  }, BUN_OVERLAY_WAIT_MS);
}

/**
 * Whether Bun's own overlay shows now. Bun hides it once the build is fixed
 * but keeps its text, so its text alone does not say it shows.
 */
export function bunOverlayVisible(doc: Document): boolean {
  const root = doc.querySelector('bun-hmr')?.shadowRoot;
  if (!root) return false;
  const view = doc.defaultView;
  for (const element of Array.from(root.querySelectorAll('*'))) {
    if (element.tagName === 'STYLE') continue;
    const style = view?.getComputedStyle(element);
    if (style && (style.display === 'none' || style.visibility === 'hidden')) continue;
    const box = element.getBoundingClientRect();
    if (box.width > 0 && box.height > 0) return true;
  }
  return false;
}

/**
 * Swaps the stylesheet the page links at `previous` (a hashed name the update
 * replaced), else at `href`, for a fresh copy of `href`, keeping the page.
 */
function reloadStylesheet(doc: Document, href: string, previous?: string): void {
  const base = doc.location?.href ?? 'http://localhost/';
  const path = new URL(previous ?? href, base).pathname;
  const fresh = new URL(href, base);
  fresh.searchParams.set('putnami-dev', String(Date.now()));
  for (const link of Array.from(doc.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]'))) {
    const current = new URL(link.getAttribute('href') ?? '', base);
    if (current.pathname !== path) continue;
    const next = link.cloneNode() as HTMLLinkElement;
    next.href = fresh.pathname + fresh.search;
    // The old sheet stays until the new one applies: no flash of unstyled page.
    next.addEventListener('load', () => link.remove(), { once: true });
    // A stylesheet that does not load leaves the page as it was.
    next.addEventListener('error', () => next.remove(), { once: true });
    link.after(next);
  }
}
