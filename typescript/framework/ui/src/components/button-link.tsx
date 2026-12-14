import { Link as RouterLink } from '@putnami/web';
import type { ComponentPropsWithoutRef, ReactNode } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import type { ButtonColorScheme, ButtonSize, ButtonVariant } from './button';
import styles from './button.module.css';
import tone from './tone.module.css';

/** Props for ButtonLink: the router link's props, with the look of a button. */
export type ButtonLinkProps = ComponentPropsWithoutRef<typeof RouterLink> & {
  variant?: ButtonVariant;
  size?: ButtonSize;
  colorScheme?: ButtonColorScheme;
  fullWidth?: boolean;
  leftIcon?: ReactNode;
  rightIcon?: ReactNode;
};

/**
 * A link with the look of a button, for an action that navigates. It renders an
 * anchor through the framework router, so it works from server markup without a
 * script and the router takes over once the page hydrates. In its own module, and
 * pure: a bundle that renders only `Button` keeps no router code.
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
    className,
    ...props
  },
  ref,
) {
  return (
    <RouterLink
      ref={ref}
      {...props}
      className={cx(styles['pui-button'], tone['pui-tone'], className)}
      data-tone={colorScheme}
      data-variant={variant}
      data-size={size}
      data-full-width={fullWidth || undefined}
    >
      {!!leftIcon && <span className={styles['pui-button-icon']}>{leftIcon}</span>}
      <span className={styles['pui-button-content']}>{children}</span>
      {!!rightIcon && <span className={styles['pui-button-icon']}>{rightIcon}</span>}
    </RouterLink>
  );
});
