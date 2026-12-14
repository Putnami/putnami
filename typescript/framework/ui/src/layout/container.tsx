import { forwardRef } from 'react';
import { cx } from '../class-names';
import { Box } from './box';
import type { BoxElementProps } from './box-element';
import styles from './container.module.css';

/**
 * Centered content container with responsive horizontal padding. Its max-width is the
 * theme's xl breakpoint, `--bp-xl`; pass maxWidth to override.
 */
export const Container = forwardRef<HTMLDivElement, BoxElementProps>(function Container({ className, ...props }, ref) {
  return <Box ref={ref} {...props} className={cx(styles['pui-container'], className)} />;
});
