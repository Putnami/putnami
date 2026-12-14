import type { ComponentPropsWithoutRef, CSSProperties } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './spinner.module.css';

type SpinnerSize = 'sm' | 'md' | 'lg';

/** Props for the Spinner component, an animated loading indicator. */
export interface SpinnerProps extends Omit<ComponentPropsWithoutRef<'span'>, 'color'> {
  size?: SpinnerSize;
  color?: string;
}

/** Renders a circular spinning loading indicator, in `color` or, slightly faded, in the text color. */
export const Spinner = forwardRef<HTMLSpanElement, SpinnerProps>(function Spinner(
  { size = 'md', color, className, style, ...rest },
  ref,
) {
  return (
    <span
      ref={ref}
      role='status'
      aria-label='Loading'
      {...rest}
      className={cx(styles['pui-spinner'], className)}
      style={{ ...(color ? { '--ui-spinner-color': color } : {}), ...style } as CSSProperties}
      data-size={size}
      data-color={color ? '' : undefined}
    />
  );
});
