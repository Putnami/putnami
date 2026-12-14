import type { ComponentProps, CSSProperties } from 'react';
import { cx } from '../class-names';
import { Box, type BoxProps } from '../layout';
import { fontSizes, fontWeight, STATUS_COLORS, TEXT_COLORS } from './typography';
import styles from './text.module.css';

type TextSize = 'xs' | 'sm' | 'md' | 'lg' | 'xl' | '2xl' | '3xl' | '4xl';
type TextWeight = 'regular' | 'medium' | 'bold';
type TextColor = 'primary' | 'secondary' | 'disabled' | 'error' | 'success' | 'warning' | 'info';
type TextAlign = 'left' | 'center' | 'right' | 'justify';

/** Props for the Text component, a styled text span with configurable font size, weight, color, and line clamp. */
export interface TextProps extends Omit<BoxProps, 'color'> {
  as?: 'p' | 'span' | 'div' | 'label' | 'small' | 'strong' | 'em';
  size?: TextSize | TextSize[];
  weight?: TextWeight;
  color?: TextColor | string;
  align?: TextAlign | TextAlign[];
  truncate?: boolean;
  lineClamp?: number;
}

/**
 * Renders a styled text element with responsive size, weight, color, and truncation
 * support. Its size and alignment win over the `fontSize` and `textAlign` Box props, and
 * truncation and line clamping over `overflow` and `display`.
 */
export function Text({
  as = 'span',
  size = 'md',
  weight,
  color,
  align,
  truncate,
  lineClamp,
  className,
  style,
  ...props
}: TextProps & ComponentProps<typeof Box>) {
  const clamped = !!lineClamp;
  return (
    <Box
      as={as}
      {...props}
      fontSize={fontSizes(size)}
      textAlign={align || props.textAlign}
      overflow={truncate || clamped ? undefined : props.overflow}
      display={clamped ? undefined : props.display}
      className={cx(styles['pui-text'], styles['pui-text-body'], className)}
      data-weight={weight ? fontWeight(weight, 'regular') : undefined}
      data-truncate={truncate || undefined}
      data-line-clamp={clamped || undefined}
      style={
        {
          ...(color ? { color: TEXT_COLORS[color] ?? STATUS_COLORS[color] ?? color } : {}),
          ...(clamped ? { '--ui-line-clamp': String(lineClamp) } : {}),
          ...style,
        } as CSSProperties
      }
    />
  );
}
