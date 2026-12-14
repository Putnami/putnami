import type { ComponentProps, ReactNode } from 'react';
import { forwardRef } from 'react';
import type { Box, BoxProps } from '../layout/box';
import { type BoxElementProps, type LayoutDeclaration, useBoxElement } from '../layout/box-element';
import { useTheme } from '../theme/hook';
import type { Theme } from '../theme/theme';

type StackDirection = 'row' | 'column' | 'row-reverse' | 'column-reverse';
type StackAlign = 'start' | 'center' | 'end' | 'stretch' | 'baseline';
type StackJustify = 'start' | 'center' | 'end' | 'between' | 'around' | 'evenly';
type StackSpacing = 'xs' | 'sm' | 'md' | 'lg' | 'xl' | 'xxl' | number;

/** Props for the Stack component, a flexbox layout with configurable direction, spacing, and alignment. */
export interface StackProps extends BoxProps {
  direction?: StackDirection | StackDirection[];
  align?: StackAlign;
  justify?: StackJustify;
  spacing?: StackSpacing | StackSpacing[];
  wrap?: boolean;
  divider?: ReactNode;
  children?: ReactNode;
}

const alignMap: Record<StackAlign, string> = {
  start: 'flex-start',
  center: 'center',
  end: 'flex-end',
  stretch: 'stretch',
  baseline: 'baseline',
};

const justifyMap: Record<StackJustify, string> = {
  start: 'flex-start',
  center: 'center',
  end: 'flex-end',
  between: 'space-between',
  around: 'space-around',
  evenly: 'space-evenly',
};

const getSpacing = (spacing: StackSpacing, theme: Theme): string => {
  if (typeof spacing === 'number') {
    return theme.spacing(spacing);
  }
  return theme.space[spacing] || spacing;
};

/**
 * Renders a vertical or horizontal stack of elements with configurable gap and
 * alignment. It is always `display: flex`; `align` and `justify` win over the
 * `alignItems` and `justifyContent` Box props.
 */
export const Stack = forwardRef<HTMLDivElement, StackProps & ComponentProps<typeof Box>>(function Stack(
  { direction = 'column', align, justify, spacing = 'md', wrap = false, divider: _divider, ...props },
  ref,
) {
  const theme = useTheme<Theme>();
  const box: BoxElementProps = {
    ...props,
    display: 'flex',
    alignItems: align ? alignMap[align] : props.alignItems,
    justifyContent: justify ? justifyMap[justify] : props.justifyContent,
  };
  const declarations: LayoutDeclaration[] = [];
  if (direction) declarations.push({ property: 'flex-direction', value: direction });
  if (spacing) {
    declarations.push({ property: 'gap', value: spacing, transform: (v) => getSpacing(v as StackSpacing, theme) });
  }
  if (wrap) declarations.push({ property: 'flex-wrap', value: 'wrap' });
  return useBoxElement(box, ref, declarations);
});

// Convenience components
/** Renders a horizontal stack (row direction) with centered vertical alignment. */
export const HStack = forwardRef<HTMLDivElement, Omit<StackProps, 'direction'> & ComponentProps<typeof Box>>(
  function HStack(props, ref) {
    return <Stack ref={ref} direction='row' align='center' {...props} />;
  },
);

/** Renders a vertical stack (column direction). */
export const VStack = forwardRef<HTMLDivElement, Omit<StackProps, 'direction'> & ComponentProps<typeof Box>>(
  function VStack(props, ref) {
    return <Stack ref={ref} direction='column' {...props} />;
  },
);
