import { forwardRef } from 'react';
import { getSpacing, type Theme, useTheme } from '../theme';
import type { BoxProps } from './box';
import { type BoxElementProps, type LayoutDeclaration, useBoxElement } from './box-element';

/** Props extending BoxProps with CSS grid properties (gap, columns, rows, areas, autoFlow). */
export type GridProps = BoxProps & {
  gap?: string | number | (string | number)[];
  columns?: string | number | (string | number)[];
  rows?: string | number | (string | number)[];
  areas?: string | string[];
  autoFlow?: string | string[];
};

/** CSS Grid layout component, always `display: grid`. Number values for `columns` generate `repeat(n, minmax(0, 1fr))`. */
export const Grid = forwardRef<HTMLDivElement, GridProps & BoxElementProps>(function Grid(
  { gap, columns, rows, areas, autoFlow, display: _display, ...props },
  ref,
) {
  const theme = useTheme<Theme>();
  const declarations: LayoutDeclaration[] = [];
  if (gap) declarations.push({ property: 'gap', value: gap, transform: (v) => getSpacing(theme, v) });
  if (columns) {
    declarations.push({
      property: 'grid-template-columns',
      value: columns,
      transform: (v) => (typeof v === 'number' ? `repeat(${v}, minmax(0, 1fr))` : v),
    });
  }
  if (rows) declarations.push({ property: 'grid-template-rows', value: rows });
  if (areas) declarations.push({ property: 'grid-template-areas', value: areas });
  if (autoFlow) declarations.push({ property: 'grid-auto-flow', value: autoFlow });
  return useBoxElement({ ...props, display: 'grid' }, ref, declarations);
});
