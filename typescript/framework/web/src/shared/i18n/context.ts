import { createContext } from 'react';
import type { LocaleServing, LocaleSettings } from './locale';

/**
 * The locale context of a rendered tree, in a module of its own: a reader
 * such as the router's link carries the context without the message
 * formatting of `messages.ts`.
 */

/** Translations for one locale, by namespace then key. */
export type LocaleMessages = Readonly<Record<string, Readonly<Record<string, string>>>>;

/** What a rendered tree knows about its locale. */
export interface I18nState {
  readonly settings: LocaleSettings;
  readonly locale: string;
  /** The current page's path without its locale prefix. */
  readonly path: string;
  /** Where the page is served: at its locale's domain, on the site, or under its prefix elsewhere. */
  readonly served: LocaleServing;
  /** Translations of the current locale; empty for the default locale. */
  readonly messages: LocaleMessages;
  /** The `i18n.suggestion` namespace's translations, by non-default locale. */
  readonly suggestions?: Readonly<Record<string, Readonly<Record<string, string>>>>;
  /** Namespaces read while rendering, collected on the server for the payload. */
  readonly rendered?: Set<string>;
}

export const I18nContext = createContext<I18nState | undefined>(undefined);
