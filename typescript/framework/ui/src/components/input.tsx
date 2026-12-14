'use client';

import type { InputHTMLAttributes, ReactNode } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './input.module.css';

type InputSize = 'sm' | 'md' | 'lg';
type InputVariant = 'outline' | 'filled' | 'flushed';

/** Props for the Input component, a styled text input with outline, filled, and flushed variants. */
export interface InputProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'size'> {
  size?: InputSize;
  variant?: InputVariant;
  isInvalid?: boolean;
  isDisabled?: boolean;
  isReadOnly?: boolean;
  fullWidth?: boolean;
  leftElement?: ReactNode;
  rightElement?: ReactNode;
}

/** Renders a styled text input with optional left/right addon elements and validation state. */
export const Input = forwardRef<HTMLInputElement, InputProps>(function Input(
  {
    size = 'md',
    variant = 'outline',
    isInvalid = false,
    isDisabled = false,
    isReadOnly = false,
    fullWidth = false,
    leftElement,
    rightElement,
    disabled,
    readOnly,
    className,
    ...props
  },
  ref,
) {
  const computedDisabled = isDisabled || disabled;
  const computedReadOnly = isReadOnly || readOnly;

  return (
    <div
      className={styles['pui-input']}
      data-size={size}
      data-variant={variant}
      data-full-width={fullWidth ? '' : undefined}
      data-invalid={isInvalid ? '' : undefined}
      data-disabled={computedDisabled ? '' : undefined}
      data-has-left={leftElement ? '' : undefined}
      data-has-right={rightElement ? '' : undefined}
    >
      {!!leftElement && (
        <span className={styles['pui-input-element']} data-position='left'>
          {leftElement}
        </span>
      )}

      <input
        ref={ref}
        disabled={computedDisabled}
        readOnly={computedReadOnly}
        aria-invalid={isInvalid}
        {...props}
        className={cx(styles['pui-input-field'], className)}
      />

      {!!rightElement && (
        <span className={styles['pui-input-element']} data-position='right'>
          {rightElement}
        </span>
      )}
    </div>
  );
});
