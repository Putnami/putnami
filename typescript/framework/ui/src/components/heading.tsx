import type { ComponentProps } from 'react';
import { cx } from '../class-names';
import { Box, type BoxProps } from '../layout';
import { fontSizes, fontWeight, TEXT_COLORS } from './typography';
import styles from './text.module.css';

type HeadingLevel = 1 | 2 | 3 | 4 | 5 | 6;
type HeadingElement = 'h1' | 'h2' | 'h3' | 'h4' | 'h5' | 'h6';
type HeadingSize = 'xs' | 'sm' | 'md' | 'lg' | 'xl' | '2xl' | '3xl' | '4xl';
type HeadingWeight = 'regular' | 'medium' | 'bold';
type HeadingAlign = 'left' | 'center' | 'right';

/** Props for the Heading component, a themed heading element (h1-h6) with configurable size and weight. */
export interface HeadingProps extends Omit<BoxProps, 'color'> {
  as?: HeadingElement;
  level?: HeadingLevel;
  size?: HeadingSize | HeadingSize[];
  weight?: HeadingWeight;
  color?: 'primary' | 'secondary' | 'disabled' | string;
  align?: HeadingAlign | HeadingAlign[];
  truncate?: boolean;
}

const levelToSize: Record<HeadingLevel, HeadingSize> = {
  1: '3xl',
  2: '2xl',
  3: 'xl',
  4: 'lg',
  5: 'md',
  6: 'sm',
};

const levelToElement: Record<HeadingLevel, HeadingElement> = {
  1: 'h1',
  2: 'h2',
  3: 'h3',
  4: 'h4',
  5: 'h5',
  6: 'h6',
};

/**
 * Renders a themed heading element with automatic size mapping from heading level. Its
 * size and alignment win over the `fontSize` and `textAlign` Box props, and truncation
 * over `overflow`.
 */
export function Heading({
  as,
  level = 2,
  size,
  weight = 'bold',
  color,
  align,
  truncate,
  className,
  style,
  ...props
}: HeadingProps & ComponentProps<typeof Box>) {
  return (
    <Box
      as={as || levelToElement[level]}
      {...props}
      fontSize={fontSizes(size || levelToSize[level])}
      textAlign={align || props.textAlign}
      overflow={truncate ? undefined : props.overflow}
      className={cx(styles['pui-text'], className)}
      data-weight={fontWeight(weight, 'bold')}
      data-truncate={truncate || undefined}
      style={{ color: (color && TEXT_COLORS[color]) || color || TEXT_COLORS['primary'], ...style }}
    />
  );
}
