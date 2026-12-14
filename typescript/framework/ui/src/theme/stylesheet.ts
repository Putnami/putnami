'use client';

import { useDocumentMeta } from '@putnami/web';
import { createContext, useContext, useEffect, useId, useInsertionEffect } from 'react';
import type { ResolvedColorMode } from './theme';

// Internal to the theme: how ThemeProvider and GlobalStyles deliver the global stylesheet.

/** The attribute of the one `<style>` element that holds the theme's global stylesheet. */
export const THEME_STYLE_ATTRIBUTE = 'data-putnami-theme';

/** The attribute where the server writes the depth of the owner whose stylesheet the element holds. */
export const THEME_DEPTH_ATTRIBUTE = 'data-putnami-theme-depth';

/** The attribute where the server writes the `useId` of that owner. */
export const THEME_OWNER_ATTRIBUTE = 'data-putnami-theme-owner';

/** The attribute where the server writes the `useId` of each owner it rendered, as a JSON array, in its order. */
export const THEME_OWNERS_ATTRIBUTE = 'data-putnami-theme-owners';

/**
 * The depth of the nearest `ThemeProvider` in the tree: 0 outside one. A stylesheet owner,
 * a `ThemeProvider` or a `GlobalStyles`, sits one level below it.
 */
const OwnerDepthContext = createContext(0);

/** Hands the depth of a `ThemeProvider` to its descendants, so a nested owner sits below it. */
export const StylesheetOwnerDepth = OwnerDepthContext.Provider;

interface Owner {
  depth: number;
  order: number;
  text: string;
}

/** The owner whose stylesheet won, as the registry reports it. */
export interface WinningOwner {
  id: string;
  depth: number;
  text: string;
}

/** What the server wrote on its last stylesheet element: the owners it rendered, in its order, and its winner. */
export interface ServerStylesheet {
  owners: string[];
  winner: string;
  depth: number;
  text: string;
}

/**
 * The stylesheet owners of one document. The innermost one wins, the one of greatest
 * depth; between owners at the same depth, the one registered last. An owner keeps the
 * place of its first registration when its text changes, so the winner depends on the
 * tree, not on which owner rendered again.
 *
 * In the browser, the registry adopts what the server wrote (see `adopt`): an owner the
 * server rendered takes the place it had in the server's order, which is the order its
 * render reached them in, and an owner the server did not render comes after all of them.
 * Hydration commits the shell before a Suspense boundary, so the browser registers owners
 * in another order than the server: the server's order keeps the winner the same.
 */
export class StylesheetOwners {
  private readonly owners = new Map<string, Owner>();
  private readonly serverOrders = new Map<string, number>();
  private registered = 0;
  /** The id of the server's winner while its text stands in for it, before it registers. */
  private standIn: string | undefined;

  /**
   * Adopts the server's stylesheet, before any owner registers. The server's winner stands
   * in, with the server's text, until it registers itself, so an owner that hydrates before
   * it, such as a layout's provider outside the page's Suspense boundary, does not replace
   * the text. The stand-in leaves when an owner the server did not render registers at its
   * depth or deeper, which wins over it at once, or when any owner unmounts: the tree is no
   * longer the server's.
   */
  adopt({ owners, winner, depth, text }: ServerStylesheet): void {
    for (const id of [...owners, winner]) {
      if (!this.serverOrders.has(id)) this.serverOrders.set(id, this.serverOrders.size);
    }
    this.registered = this.serverOrders.size;
    this.standIn = winner;
    this.owners.set(winner, { depth, order: this.serverOrders.get(winner) ?? 0, text });
  }

  set(id: string, depth: number, text: string): void {
    const standIn = this.standIn;
    if (id === standIn) this.standIn = undefined;
    else if (standIn !== undefined && !this.serverOrders.has(id) && depth >= (this.owners.get(standIn)?.depth ?? 0)) {
      this.release();
    }
    const order = this.owners.get(id)?.order ?? this.serverOrders.get(id) ?? this.registered++;
    this.owners.set(id, { depth, order, text });
  }

  delete(id: string): void {
    this.owners.delete(id);
    this.release();
  }

  /** The text of the winning owner, or `undefined` when none is registered. */
  winner(): string | undefined {
    return this.winning()?.text;
  }

  /** The winning owner, or `undefined` when none is registered. */
  winning(): WinningOwner | undefined {
    let best: (Owner & { id: string }) | undefined;
    for (const [id, owner] of this.owners) {
      if (!best || owner.depth > best.depth || (owner.depth === best.depth && owner.order > best.order)) {
        best = { id, ...owner };
      }
    }
    return best && { id: best.id, depth: best.depth, text: best.text };
  }

  /** The id of every registered owner, in their order. */
  ids(): string[] {
    return [...this.owners].sort(([, a], [, b]) => a.order - b.order).map(([id]) => id);
  }

  private release(): void {
    if (this.standIn === undefined) return;
    this.owners.delete(this.standIn);
    this.standIn = undefined;
  }
}

/** The part of the document metadata of a server render that collects extracted styles. */
interface StyleExtractorHost {
  styleExtractors?: Array<() => unknown[]>;
}

const serverOwners = new WeakMap<object, StylesheetOwners>();

/**
 * Registers a stylesheet owner of a server render. A document gets one extractor, first
 * among its extractors, so the stylesheet precedes every extracted component style. The
 * streaming renderer calls it for the head and again after the root: it returns one
 * `<style data-putnami-theme>` with the text of the winning owner when that text differs
 * from the one it returned last, and nothing otherwise. A boundary that resolves after
 * the head and renders a winning owner so gets its stylesheet after the root, where it
 * comes later in the document than the first one. The element names the winner, its
 * depth and every owner rendered so far, in order, which the browser adopts on hydration.
 */
export function registerServerStylesheet(
  documentMeta: StyleExtractorHost | null | undefined,
  id: string,
  depth: number,
  text: string,
): void {
  if (!documentMeta) return;
  let owners = serverOwners.get(documentMeta);
  if (!owners) {
    const registry = new StylesheetOwners();
    owners = registry;
    serverOwners.set(documentMeta, registry);
    let sent: string | undefined;
    documentMeta.styleExtractors ||= [];
    documentMeta.styleExtractors.unshift(() => {
      const winner = registry.winning();
      if (winner === undefined || winner.text === sent) return [];
      sent = winner.text;
      return [
        {
          dangerouslySetInnerHTML: { __html: winner.text },
          [THEME_STYLE_ATTRIBUTE]: '',
          [THEME_DEPTH_ATTRIBUTE]: String(winner.depth),
          [THEME_OWNER_ATTRIBUTE]: winner.id,
          [THEME_OWNERS_ATTRIBUTE]: JSON.stringify(registry.ids()),
        },
      ];
    });
  }
  owners.set(id, depth, text);
}

const clientOwners = new WeakMap<Document, StylesheetOwners>();

function ownersOf(document: Document): StylesheetOwners {
  let owners = clientOwners.get(document);
  if (!owners) {
    owners = new StylesheetOwners();
    const server = readServerStylesheet(document);
    if (server) owners.adopt(server);
    clientOwners.set(document, owners);
  }
  return owners;
}

/**
 * What the server wrote on the last `<style data-putnami-theme>` of the document, the one
 * that holds its final winner, or `undefined` when the element names no winner.
 */
export function readServerStylesheet(document: Document): ServerStylesheet | undefined {
  const elements = document.querySelectorAll<HTMLStyleElement>(`style[${THEME_STYLE_ATTRIBUTE}]`);
  const element = elements[elements.length - 1];
  const winner = element?.getAttribute(THEME_OWNER_ATTRIBUTE);
  const depth = Number(element?.getAttribute(THEME_DEPTH_ATTRIBUTE) ?? Number.NaN);
  if (!element || !winner || !Number.isSafeInteger(depth) || depth < 1) return undefined;
  let owners: unknown;
  try {
    owners = JSON.parse(element.getAttribute(THEME_OWNERS_ATTRIBUTE) ?? '[]');
  } catch {
    owners = [];
  }
  return {
    owners: Array.isArray(owners) ? owners.filter((id): id is string => typeof id === 'string') : [],
    winner,
    depth,
    text: element.textContent ?? '',
  };
}

/**
 * Makes the one `<style data-putnami-theme>` of the document hold `text`. It adopts the
 * last such element of the document, the one that holds the server's final winner, in the
 * head or after the root, moves it to the end of the head when it is elsewhere, and
 * removes any other; else it appends a new one to the head. The end of the head is where the server's order puts
 * it, after the stylesheet links of the page. The stylesheet is in the cascade layer
 * `putnami-base`, so every unlayered rule of a component or a page outranks it, wherever
 * it lands. It writes the text only when it differs.
 */
export function applyClientStylesheet(document: Document, text: string): void {
  const others = [...document.querySelectorAll<HTMLStyleElement>(`style[${THEME_STYLE_ATTRIBUTE}]`)];
  let element = others.pop();
  if (!element) {
    element = document.createElement('style');
    element.setAttribute(THEME_STYLE_ATTRIBUTE, '');
    document.head.appendChild(element);
  } else if (element.parentNode !== document.head) {
    document.head.appendChild(element);
  }
  for (const other of others) other.remove();
  if (element.textContent !== text) element.textContent = text;
}

/**
 * Delivers the global stylesheet of an owner: through the document metadata on the
 * server, into the document head in the browser. Of every owner of a document, the
 * innermost one's text is delivered, on both sides, and on hydration the browser keeps
 * the server's text until the owner that wrote it hydrates (see `StylesheetOwners`).
 * Returns the depth of the owner, which a `ThemeProvider` hands to its descendants.
 */
export function useThemeStylesheet(text: string): number {
  const depth = useContext(OwnerDepthContext) + 1;
  const id = useId();
  const documentMeta = useDocumentMeta();
  if (typeof window === 'undefined') registerServerStylesheet(documentMeta, id, depth, text);
  useInsertionEffect(() => {
    const owners = ownersOf(document);
    owners.set(id, depth, text);
    applyClientStylesheet(document, owners.winner() ?? text);
  }, [id, depth, text]);
  useInsertionEffect(() => {
    const current = document;
    return () => {
      const owners = ownersOf(current);
      owners.delete(id);
      const winner = owners.winner();
      if (winner !== undefined) applyClientStylesheet(current, winner);
    };
  }, [id]);
  return depth;
}

interface ModeOwner {
  explicit: boolean;
  depth: number;
  order: number;
  mode: ResolvedColorMode;
}

/**
 * The color mode owners of one document, the `ThemeProvider`s and `GlobalStyles` mounted in
 * it, in every React root. Of them, one decides the mode of `<html>`: an owner with an
 * explicit `colorMode` prop outranks one without; then the shallowest, the one of least
 * depth, since an outer provider decides the document; then the first registered. An owner
 * keeps the place of its first registration when its mode changes.
 */
export class ColorModeOwners {
  private readonly owners = new Map<string, ModeOwner>();
  private registered = 0;

  set(id: string, explicit: boolean, depth: number, mode: ResolvedColorMode): void {
    const order = this.owners.get(id)?.order ?? this.registered++;
    this.owners.set(id, { explicit, depth, order, mode });
  }

  delete(id: string): void {
    this.owners.delete(id);
  }

  /** The mode of the winning owner, or `undefined` when none is registered. */
  winner(): ResolvedColorMode | undefined {
    let best: ModeOwner | undefined;
    for (const owner of this.owners.values()) {
      if (
        !best ||
        (owner.explicit !== best.explicit
          ? owner.explicit
          : owner.depth !== best.depth
            ? owner.depth < best.depth
            : owner.order < best.order)
      ) {
        best = owner;
      }
    }
    return best?.mode;
  }
}

const clientModeOwners = new WeakMap<Document, ColorModeOwners>();

function modeOwnersOf(document: Document): ColorModeOwners {
  let owners = clientModeOwners.get(document);
  if (!owners) {
    owners = new ColorModeOwners();
    clientModeOwners.set(document, owners);
  }
  return owners;
}

function applyColorMode(document: Document, mode: ResolvedColorMode | undefined): void {
  if (!mode) return;
  document.documentElement.dataset['colorMode'] = mode;
  document.documentElement.style.colorScheme = mode;
}

/**
 * Sets `data-color-mode` and `color-scheme` on `<html>`, which switch the palette the global
 * stylesheet declares. Of every owner of a document, whatever its React root, one sets them:
 * see `ColorModeOwners`. `depth` is the one `useThemeStylesheet` returned, and `explicit` tells
 * that the owner's mode comes from a `colorMode` prop. When the winner unmounts or changes its
 * mode, the next one applies.
 */
export function useColorModeAttribute(
  colorMode: ResolvedColorMode | undefined,
  depth: number,
  explicit: boolean,
): void {
  const id = useId();
  useEffect(() => {
    if (!colorMode) return;
    const owners = modeOwnersOf(document);
    owners.set(id, explicit, depth, colorMode);
    applyColorMode(document, owners.winner());
  }, [id, colorMode, depth, explicit]);
  useEffect(() => {
    const current = document;
    return () => {
      const owners = modeOwnersOf(current);
      owners.delete(id);
      applyColorMode(current, owners.winner());
    };
  }, [id]);
}
