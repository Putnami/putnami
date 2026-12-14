'use client';

import type { ComponentProps, MouseEventHandler, ReactNode } from 'react';
import { forwardRef } from 'react';
import { styled } from '../emotion';
import type { BoxProps } from '../layout';
import { Spinner } from './spinner';
import { buttonContentStyles, buttonIconStyles, buttonStyles } from './button.styles';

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

const StyledButton = styled.button`
  ${buttonStyles}
`;

const IconWrapper = styled.span(buttonIconStyles);

const ContentWrapper = styled.span(buttonContentStyles);

const LoadingWrapper = styled.span`
  position: absolute;
  display: inline-flex;
  align-items: center;
  justify-content: center;
`;

/** Renders an interactive button with configurable variant, size, color scheme, and loading state with spinner. */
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
    ...props
  },
  ref,
) {
  const isDisabled = disabled || loading;

  return (
    <StyledButton
      ref={ref}
      type={type}
      disabled={isDisabled}
      onClick={onClick}
      aria-busy={loading}
      aria-disabled={isDisabled}
      {...props}
      data-tone={colorScheme}
      data-variant={variant}
      data-size={size}
      data-full-width={fullWidth || undefined}
    >
      {!!loading && (
        <LoadingWrapper>
          <Spinner size={size === 'lg' ? 'md' : 'sm'} />
        </LoadingWrapper>
      )}

      {!!leftIcon && <IconWrapper>{leftIcon}</IconWrapper>}
      <ContentWrapper>{children}</ContentWrapper>
      {!!rightIcon && <IconWrapper>{rightIcon}</IconWrapper>}
    </StyledButton>
  );
});
