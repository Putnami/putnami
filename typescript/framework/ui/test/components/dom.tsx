import { act, type ReactElement } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { Window } from 'happy-dom';

/** The browser globals components and React read, taken from the happy-dom window. */
const GLOBALS = [
  'window',
  'document',
  'navigator',
  'localStorage',
  'Node',
  'Element',
  'HTMLElement',
  'SVGElement',
  'Event',
  'MouseEvent',
  'KeyboardEvent',
  'FocusEvent',
  'getComputedStyle',
  'requestAnimationFrame',
  'cancelAnimationFrame',
  'MutationObserver',
] as const;

type Scope = typeof globalThis & Record<string, unknown>;

/**
 * Installs a fresh happy-dom window as the global browser environment and returns
 * the function that puts the previous globals back. The default test preload keeps a
 * minimal fake `document` for the server-render tests, so a file that needs a real DOM
 * installs one in `beforeAll` and restores the fake one in `afterAll`. The viewport is
 * `width` pixels wide, 1024 by default: happy-dom matches the media queries of the
 * document's stylesheets against it.
 */
export function installDom({ width = 1024 }: { width?: number } = {}): { window: Window; restore: () => void } {
  const window = new Window({ url: 'http://localhost/', width, height: 768 });
  const scope = globalThis as Scope;
  const previous = new Map<string, PropertyDescriptor | undefined>();
  const source = window as unknown as Record<string, unknown>;

  for (const name of [...GLOBALS, 'IS_REACT_ACT_ENVIRONMENT']) {
    previous.set(name, Object.getOwnPropertyDescriptor(scope, name));
    const value = name === 'IS_REACT_ACT_ENVIRONMENT' ? true : name === 'window' ? window : source[name];
    const bound = typeof value === 'function' && name === 'getComputedStyle' ? value.bind(window) : value;
    Object.defineProperty(scope, name, { value: bound, configurable: true, writable: true });
  }

  return {
    window,
    restore: () => {
      for (const [name, descriptor] of previous) {
        if (descriptor) Object.defineProperty(scope, name, descriptor);
        else delete scope[name];
      }
      window.close();
    },
  };
}

/** A component mounted into the document, with the container it renders in. */
export interface Mounted {
  container: HTMLElement;
  root: Root;
  unmount: () => void;
}

/** Mounts `ui` into a new container attached to the document body, flushing React's work. */
export function mount(ui: ReactElement): Mounted {
  const container = document.createElement('div');
  document.body.appendChild(container);
  const root = createRoot(container);
  act(() => {
    root.render(ui);
  });
  return {
    container,
    root,
    unmount: () => {
      act(() => root.unmount());
      container.remove();
    },
  };
}

/** Renders `ui` again into an already mounted root. */
export function rerender(mounted: Mounted, ui: ReactElement): void {
  act(() => {
    mounted.root.render(ui);
  });
}

/** Dispatches a bubbling event of `type` on `target` inside `act`, as the browser would. */
export function fire(
  target: EventTarget,
  type: string,
  kind: 'MouseEvent' | 'KeyboardEvent' | 'FocusEvent' | 'Event' = 'Event',
  init: Record<string, unknown> = {},
): void {
  const Ctor = (window as unknown as Record<string, new (type: string, init: object) => Event>)[kind] as new (
    type: string,
    init: object,
  ) => Event;
  act(() => {
    target.dispatchEvent(new Ctor(type, { bubbles: true, cancelable: true, ...init }));
  });
}

/** Clicks `target`. */
export const click = (target: EventTarget): void => fire(target, 'click', 'MouseEvent');

/** Presses `key` on the document. */
export const pressKey = (key: string, target: EventTarget = document): void =>
  fire(target, 'keydown', 'KeyboardEvent', { key });

/**
 * Gives every element the bounding box `rects` returns for it, and returns the function
 * that puts the previous measurement back. The happy-dom layout is empty, so geometry is
 * stubbed to exercise the positioning code.
 */
export function stubRects(rects: (element: HTMLElement) => Partial<DOMRect>): () => void {
  const proto = window.HTMLElement.prototype as unknown as { getBoundingClientRect: () => DOMRect };
  const original = proto.getBoundingClientRect;
  proto.getBoundingClientRect = function (this: HTMLElement) {
    const rect = rects(this);
    const width = rect.width ?? 0;
    const height = rect.height ?? 0;
    const left = rect.left ?? 0;
    const top = rect.top ?? 0;
    return {
      width,
      height,
      left,
      top,
      right: rect.right ?? left + width,
      bottom: rect.bottom ?? top + height,
      x: left,
      y: top,
      toJSON: () => ({}),
    } as DOMRect;
  };
  return () => {
    proto.getBoundingClientRect = original;
  };
}
