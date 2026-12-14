'use client';

import type { ComponentProps, MouseEventHandler, ReactNode } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import type { BoxProps } from '../layout';
import { omitBoxStyleProps } from '../layout/style-props';
import styles from './button.module.css';
import { Spinner } from './spinner';
import tone from './tone.module.css';

export type ButtonVariant = 'solid' | 'outline' | 'ghost' | 'link';
export type ButtonSize = 'sm' | 'md' | 'lg';
export type ButtonColorScheme = 'primary' | 'secondary' | 'error' | 'success' | 'warning' | 'info';

/** Props for the Button component, an interactive button with solid, outline, ghost, and link variants. */
export interface ButtonProps extends Omit<BoxProps, 'as' | 'color'> {
  variant?: ButtonVariant;
  size?: ButtonSize;
  colorScheme?: ButtonColorScheme;
  disabled?: boolean;
  loading?: boolean;
  fullWidth?: boolean;
  leftIcon?: ReactNode;
  rightIcon?: ReactNode;
  type?: 'button' | 'submit' | 'reset';
  onClick?: MouseEventHandler<HTMLButtonElement>;
  children?: ReactNode;
}

/**
 * Renders an interactive button with configurable variant, size, color scheme, and
 * loading state with spinner. Its look comes from its variant, size and color scheme:
 * the Box style props its type takes leave the element unstyled and off the DOM.
 */
export const Button = forwardRef<HTMLButtonElement, ButtonProps & ComponentProps<'button'>>(function Button(
  {
    variant = 'solid',
    size = 'md',
    colorScheme = 'primary',
    disabled = false,
    loading = false,
    fullWidth = false,
    leftIcon,
    rightIcon,
    type = 'button',
    onClick,
    children,
    className,
    ...props
  },
  ref,
) {
  const isDisabled = disabled || loading;

  return (
    <button
      ref={ref}
      type={type}
      disabled={isDisabled}
      onClick={onClick}
      aria-busy={loading}
      aria-disabled={isDisabled}
      {...omitBoxStyleProps(props)}
      className={cx(styles['pui-button'], tone['pui-tone'], className)}
      data-tone={colorScheme}
      data-variant={variant}
      data-size={size}
      data-full-width={fullWidth || undefined}
    >
      {!!loading && (
        <span className={styles['pui-button-loading']}>
          <Spinner size={size === 'lg' ? 'md' : 'sm'} />
        </span>
      )}

      {!!leftIcon && <span className={styles['pui-button-icon']}>{leftIcon}</span>}
      <span className={styles['pui-button-content']}>{children}</span>
      {!!rightIcon && <span className={styles['pui-button-icon']}>{rightIcon}</span>}
    </button>
  );
});
