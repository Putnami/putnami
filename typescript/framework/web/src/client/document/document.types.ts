import type { LinkHTMLAttributes, MetaHTMLAttributes, ScriptHTMLAttributes, StyleHTMLAttributes } from 'react';

export interface DocumentMetaContext {
  documentMeta?: DocumentMeta;
}

export interface DocumentMeta {
  lang?: string;
  title?: string;
  scripts?: ScriptHTMLAttributes<HTMLScriptElement>[];
  links?: LinkHTMLAttributes<HTMLLinkElement>[];
  metas?: MetaHTMLAttributes<HTMLMetaElement>[];
  styles?: StyleHTMLAttributes<HTMLStyleElement>[];
  /**
   * Style extractors, for styles a render inserts at run time, such as the
   * global stylesheet of `@putnami/ui`. The SSR document helper calls each
   * one for the head, then again for the late head, after the root: a call
   * returns what was inserted since the previous one.
   */
  styleExtractors?: Array<() => StyleHTMLAttributes<HTMLStyleElement>[]>;
}

export interface DocumentHelper {
  title: string;
  lang: string;
  addScript: (scriptAttributes: ScriptHTMLAttributes<HTMLScriptElement>) => void;
  addLink: (linkAttributes: LinkHTMLAttributes<HTMLLinkElement>) => void;
  addMeta: (metaAttributes: MetaHTMLAttributes<HTMLMetaElement>) => void;
  addStyle: (styleAttributes: StyleHTMLAttributes<HTMLStyleElement>) => void;
  readonly headHtml?: string;
}
