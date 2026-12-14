import type { ComponentProps, ReactNode } from 'react';
import { cx } from '../class-names';
import { Box, type BoxProps } from '../layout';
import styles from './card.module.css';

type CardVariant = 'elevated' | 'outline' | 'filled';

/** Props for the Card component, a content container with elevated, outline, and filled variants. */
export interface CardProps extends BoxProps {
  variant?: CardVariant;
  children?: ReactNode;
}

/** Props for the CardHeader section. */
export interface CardHeaderProps extends BoxProps {
  children?: ReactNode;
}

/** Props for the CardBody section. */
export interface CardBodyProps extends BoxProps {
  children?: ReactNode;
}

/** Props for the CardFooter section. */
export interface CardFooterProps extends BoxProps {
  children?: ReactNode;
}

/** Renders a card container with configurable visual variant. Its Box style props win over the card's own look. */
export function Card({ variant = 'elevated', className, ...props }: CardProps & ComponentProps<typeof Box>) {
  return <Box {...props} className={cx(styles['pui-card'], className)} data-variant={variant} />;
}

/** Renders the header section of a Card with a bottom border. */
export function CardHeader({ className, ...props }: CardHeaderProps & ComponentProps<typeof Box>) {
  return <Box {...props} className={cx(styles['pui-card-header'], className)} />;
}

/** Renders the main body section of a Card. */
export function CardBody({ className, ...props }: CardBodyProps & ComponentProps<typeof Box>) {
  return <Box {...props} className={cx(styles['pui-card-body'], className)} />;
}

/** Renders the footer section of a Card with a top border. */
export function CardFooter({ className, ...props }: CardFooterProps & ComponentProps<typeof Box>) {
  return <Box {...props} className={cx(styles['pui-card-footer'], className)} />;
}
