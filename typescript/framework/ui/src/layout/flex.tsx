import { forwardRef } from 'react';
import { getSpacing, type Theme, useTheme } from '../theme';
import type { BoxProps } from './box';
import { type BoxElementProps, type LayoutDeclaration, useBoxElement } from './box-element';

/** Props extending BoxProps with flexbox-specific properties (gap, direction, align, justify, wrap). */
export type FlexProps = BoxProps & {
  gap?: string | number | (string | number)[];
  direction?: string | string[];
  align?: string | string[];
  justify?: string | string[];
  wrap?: string | string[];
  flexDirection?: string | string[];
  alignItems?: string | string[];
  justifyContent?: string | string[];
  flexWrap?: string | string[];
};

/**
 * Flexbox layout component. Extends Box with `display: flex`, unless `display` says
 * otherwise, and flexbox shorthand props; the long form of a prop wins over its short
 * form, such as `alignItems` over `align`.
 */
export const Flex = forwardRef<HTMLDivElement, FlexProps & BoxElementProps>(function Flex(
  { gap, direction, align, justify, wrap, flexDirection, alignItems, justifyContent, flexWrap, display, ...props },
  ref,
) {
  const theme = useTheme<Theme>();
  const box = {
    ...props,
    display: display || 'flex',
    alignItems: alignItems || align,
    justifyContent: justifyContent || justify,
  };
  const declarations: LayoutDeclaration[] = [];
  if (gap) declarations.push({ property: 'gap', value: gap, transform: (v) => getSpacing(theme, v) });
  const flow = flexDirection || direction;
  if (flow) declarations.push({ property: 'flex-direction', value: flow });
  const wrapping = flexWrap || wrap;
  if (wrapping) declarations.push({ property: 'flex-wrap', value: wrapping });
  return useBoxElement(box, ref, declarations);
});
