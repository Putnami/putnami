import { type ComponentPropsWithoutRef, createElement, type ElementType, forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './markdown-content.module.css';

/** Props for MarkdownContent: the props of a `div`, and `as`, the element or component it renders instead. */
export type MarkdownContentProps = ComponentPropsWithoutRef<'div'> & { as?: ElementType };

/**
 * Container that applies typography and layout styles to rendered markdown HTML content.
 * It renders a `div`, unless `as` names another element or component, such as `article`.
 *
 * It does not sanitize its content. When injecting an HTML string with
 * `dangerouslySetInnerHTML`, pass it through {@link sanitizeHtml} first (or use
 * {@link MarkdownRenderer}, which sanitizes automatically). Never inject unsanitized,
 * user-controlled HTML.
 */
export const MarkdownContent = forwardRef<HTMLDivElement, MarkdownContentProps>(function MarkdownContent(
  { as = 'div', className, ...rest },
  ref,
) {
  return createElement(as, { ...rest, ref, className: cx(styles['pui-markdown-content'], className) });
});
