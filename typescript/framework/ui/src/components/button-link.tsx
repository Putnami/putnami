import { Link as RouterLink } from '@putnami/web';
import type { ComponentPropsWithoutRef, ReactNode } from 'react';
import { forwardRef } from 'react';
import { styled } from '../emotion';
import type { ButtonColorScheme, ButtonSize, ButtonVariant } from './button';
import { buttonContentStyles, buttonIconStyles, buttonStyles } from './button.styles';

/** Props for ButtonLink: the router link's props, with the look of a button. */
export type ButtonLinkProps = ComponentPropsWithoutRef<typeof RouterLink> & {
  variant?: ButtonVariant;
  size?: ButtonSize;
  colorScheme?: ButtonColorScheme;
  fullWidth?: boolean;
  leftIcon?: ReactNode;
  rightIcon?: ReactNode;
};

// In its own module, and pure: a bundle that renders only `Button` keeps no router code.
const StyledButtonLink = /* @__PURE__ */ styled(RouterLink)(buttonStyles);
const IconWrapper = /* @__PURE__ */ styled.span(buttonIconStyles);
const ContentWrapper = /* @__PURE__ */ styled.span(buttonContentStyles);

/**
 * A link with the look of a button, for an action that navigates. It renders an
 * anchor through the framework router, so it works from server markup without a
 * script and the router takes over once the page hydrates.
 */
export const ButtonLink = /* @__PURE__ */ forwardRef<HTMLAnchorElement, ButtonLinkProps>(function ButtonLink(
  {
    variant = 'solid',
    size = 'md',
    colorScheme = 'primary',
    fullWidth = false,
    leftIcon,
    rightIcon,
    children,
    ...props
  },
  ref,
) {
  return (
    <StyledButtonLink
      ref={ref}
      {...props}
      data-tone={colorScheme}
      data-variant={variant}
      data-size={size}
      data-full-width={fullWidth || undefined}
    >
      {!!leftIcon && <IconWrapper>{leftIcon}</IconWrapper>}
      <ContentWrapper>{children}</ContentWrapper>
      {!!rightIcon && <IconWrapper>{rightIcon}</IconWrapper>}
    </StyledButtonLink>
  );
});
