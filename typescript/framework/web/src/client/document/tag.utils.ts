import { escapeHtml } from '@putnami/utils';
import type { AllHTMLAttributes, LinkHTMLAttributes, StyleHTMLAttributes } from 'react';

// Re-exported for existing call sites and tests that import the escaper from
// this module; backed by the shared `Bun.escapeHTML`-accelerated helper.
export { escapeHtml };

/** Tags whose content is raw text per the HTML spec (not HTML-escaped). */
const RAW_TEXT_TAGS = new Set(['script', 'style']);

/** Escape a value for use inside a CSS `[attr="value"]` selector. */
export const escapeCssAttrValue = (value: string) => value.replace(/\\/g, '\\\\').replace(/"/g, '\\"');

/**
 * Neutralize raw-text-element breakout sequences for `<script>`/`<style>` content.
 *
 * Inside a raw-text element the HTML parser does not decode entities; the only
 * sequence that can terminate the element early is a case-insensitive `</script`
 * or `</style` (and `<!--`, which can flip the tokenizer into a comment-like state).
 * We escape just those by splitting the `<`, so hostile `</script>...` inside
 * `<Script>{userControlledString}</Script>` cannot break out — while leaving
 * ordinary content such as `if (a < b)` or `el.querySelector('script')` untouched.
 *
 * `dangerouslySetInnerHTML` on non-raw-text tags is trusted-only and not affected.
 */
export const escapeRawText = (value: string) =>
  value.replace(/<\/(script|style)/gi, '<\\/$1').replace(/<!--/g, '<\\!--');

/** React props whose HTML attribute is not the prop name in lower case. */
const HTML_ATTRIBUTE_NAMES: Readonly<Record<string, string>> = {
  acceptCharset: 'accept-charset',
  className: 'class',
  htmlFor: 'for',
  httpEquiv: 'http-equiv',
};

/** The HTML attribute a React prop writes, such as `http-equiv` for `httpEquiv`. */
export const htmlAttributeName = (prop: string): string => HTML_ATTRIBUTE_NAMES[prop] ?? prop.toLowerCase();

export const asHtml = <A>(tag: string, attr: AllHTMLAttributes<A>) => {
  const buf: string[] = [];
  buf.push(`<${tag}`);
  for (const [k, v] of Object.entries(attr)) {
    if (k === 'children' || k === 'dangerouslySetInnerHTML') {
      continue;
    }
    if (v !== undefined && v !== null) {
      buf.push(` ${htmlAttributeName(k)}="${escapeHtml(String(v))}"`);
    }
  }

  const content = elementContent(tag, attr);
  if (content !== undefined) {
    buf.push('>');
    buf.push(content);
    buf.push(`</${tag}>`);
  } else if (VOID_TAGS.has(tag)) {
    buf.push('/>');
  } else {
    // `<script src="x"/>` opens a script the parser never closes: it would
    // swallow the markup that follows, such as the hydration script.
    buf.push(`></${tag}>`);
  }
  return buf.join('');
};

/**
 * The text `asHtml` writes between the element's tags, escaped as it writes
 * it, or `undefined` when the element has no string content.
 */
export const elementContent = <A>(tag: string, attr: AllHTMLAttributes<A>): string | undefined => {
  // React's dangerouslySetInnerHTML is not in the base attribute type; access via Record
  const rawHtml = (attr as Record<string, { __html?: string } | undefined>)['dangerouslySetInnerHTML']?.__html;
  const content = rawHtml ?? attr.children;
  return typeof content === 'string' ? emitContent(tag, content, rawHtml !== undefined) : undefined;
};

/** Elements that have no end tag; every other one is closed explicitly. */
const VOID_TAGS = new Set(['meta', 'link', 'base']);

/**
 * Decide how to emit element content based on the tag's parsing mode.
 *
 * - Raw-text tags (`script`/`style`): entities are not decoded, so we only
 *   neutralize end-tag breakout sequences via {@link escapeRawText}. This keeps
 *   inline JS/CSS intact while preventing `</script>` injection.
 * - Other tags with text children: HTML-escape so untrusted text can't inject markup.
 * - Other tags with `dangerouslySetInnerHTML`: trusted-only raw HTML, emitted verbatim.
 */
const emitContent = (tag: string, content: string, isRawHtml: boolean): string => {
  if (RAW_TEXT_TAGS.has(tag)) {
    return escapeRawText(content);
  }
  return isRawHtml ? content : escapeHtml(content);
};

/**
 * The stylesheet link a style element stands for: one with an `href` and no
 * inline CSS loads that file. A style with CSS keeps its `<style>` element,
 * `href` included, as React's keyed `<style href precedence>` does.
 */
export const stylesheetLink = (
  style: StyleHTMLAttributes<HTMLStyleElement>,
): LinkHTMLAttributes<HTMLLinkElement> | undefined => {
  const { href, children, dangerouslySetInnerHTML, precedence: _precedence, scoped: _scoped, ...rest } = style;
  if (!href || children != null || dangerouslySetInnerHTML != null) return undefined;
  return { ...rest, rel: 'stylesheet', href };
};
