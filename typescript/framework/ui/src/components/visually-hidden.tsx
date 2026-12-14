import type { ComponentPropsWithoutRef } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './visually-hidden.module.css';

/** Props for VisuallyHidden: the props of a span. */
export type VisuallyHiddenProps = ComponentPropsWithoutRef<'span'>;

/**
 * Text that assistive technology reads and the screen does not show, such as the
 * words an icon or a color stands for. It stays in the accessibility tree, unlike
 * `display: none` or `aria-hidden`.
 */
export const VisuallyHidden = forwardRef<HTMLSpanElement, VisuallyHiddenProps>(function VisuallyHidden(
  { className, ...props },
  ref,
) {
  return <span ref={ref} className={cx(styles['pui-visually-hidden'], className)} {...props} />;
});
