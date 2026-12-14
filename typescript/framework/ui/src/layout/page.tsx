import { type ComponentPropsWithoutRef, createElement, type ElementType, forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './page.module.css';

/**
 * Full-viewport page wrapper with theme background, text color, and default padding.
 * Colors come from the custom properties of the global stylesheet, so they follow the
 * color mode.
 */
export const Page = forwardRef<HTMLDivElement, ComponentPropsWithoutRef<'div'> & { as?: ElementType }>(function Page(
  { as = 'div', className, ...props },
  ref,
) {
  return createElement(as, { ...props, ref, className: cx(styles['pui-page'], className) });
});
