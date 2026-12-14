import type { ComponentPropsWithoutRef, ReactNode } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './badge.module.css';
import tone from './tone.module.css';

type BadgeVariant = 'solid' | 'subtle' | 'outline';
type BadgeSize = 'sm' | 'md' | 'lg';
type BadgeColorScheme = 'gray' | 'primary' | 'secondary' | 'error' | 'success' | 'warning' | 'info';

/** Props for the Badge component, a small label for status or category with color scheme and variant support. */
export interface BadgeProps extends ComponentPropsWithoutRef<'span'> {
  variant?: BadgeVariant;
  size?: BadgeSize;
  colorScheme?: BadgeColorScheme;
  children?: ReactNode;
}

/** Renders a small inline label with solid, subtle, or outline styling. */
export const Badge = forwardRef<HTMLSpanElement, BadgeProps>(function Badge(
  { variant = 'subtle', size = 'md', colorScheme = 'gray', children, className, ...rest },
  ref,
) {
  return (
    <span
      ref={ref}
      {...rest}
      className={cx(styles['pui-badge'], tone['pui-tone'], className)}
      data-tone={colorScheme}
      data-variant={variant}
      data-size={size}
    >
      {children}
    </span>
  );
});
