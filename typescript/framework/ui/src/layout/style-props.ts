import { defaultTheme } from '../theme/default';
import type { Theme } from '../theme/theme';

// Internal to the layout: the style props Box, Flex, Grid and the components built on them map to CSS.

/**
 * The breakpoints a responsive array maps to, in order, with their widths: index 0 of
 * the array is the base, index 1 the first breakpoint. They are the default theme's,
 * whatever theme renders, as `box.module.css` holds one static rule per breakpoint.
 */
export const BREAKPOINTS: ReadonlyArray<readonly [keyof Theme['breakpoints'], number]> = (
  ['sm', 'md', 'lg', 'xl', 'xxl'] as const
).map((breakpoint) => [breakpoint, defaultTheme.breakpoints[breakpoint]] as const);

/**
 * The CSS properties a layout prop can set from a responsive array, in the order the
 * stylesheet declares them: a later property wins over an earlier one it overlaps, at
 * every breakpoint, such as `margin-top` over `margin`.
 */
export const RESPONSIVE_PROPERTIES = [
  'margin',
  'margin-top',
  'margin-right',
  'margin-bottom',
  'margin-left',
  'margin-inline',
  'margin-block',
  'padding',
  'padding-top',
  'padding-right',
  'padding-bottom',
  'padding-left',
  'padding-inline',
  'padding-block',
  'width',
  'height',
  'max-width',
  'min-width',
  'display',
  'text-align',
  'font-size',
  'align-items',
  'justify-content',
  'overflow',
  'position',
  'top',
  'right',
  'bottom',
  'left',
  'gap',
  'flex-direction',
  'flex-wrap',
  'grid-template-columns',
  'grid-template-rows',
  'grid-template-areas',
  'grid-auto-flow',
] as const;

export type ResponsiveProperty = (typeof RESPONSIVE_PROPERTIES)[number];

/** The custom property and the flag attribute that carry one value of `property`, at `breakpoint` or at the base. */
export function responsiveSlot(property: ResponsiveProperty, breakpoint?: string): { variable: string; flag: string } {
  const name = breakpoint ? `${property}-${breakpoint}` : property;
  return { variable: `--ui-${name}`, flag: `data-ui-${name}` };
}

/**
 * The Box props that style the element: Box consumes them, and a component that takes
 * them without rendering a Box keeps them off the DOM.
 */
export const BOX_STYLE_PROPS = [
  'm',
  'mt',
  'mr',
  'mb',
  'ml',
  'mx',
  'my',
  'p',
  'pt',
  'pr',
  'pb',
  'pl',
  'px',
  'py',
  'width',
  'height',
  'maxWidth',
  'minWidth',
  'bg',
  'color',
  'display',
  'textAlign',
  'fontSize',
  'overflow',
  'position',
  'top',
  'right',
  'bottom',
  'left',
  'zIndex',
  'border',
  'borderRadius',
  'flex',
  'flexGrow',
  'flexShrink',
  'alignItems',
  'justifyContent',
] as const;

/** `props` without the Box style props. */
export function omitBoxStyleProps<P extends object>(props: P): P {
  const rest = { ...props } as Record<string, unknown>;
  for (const key of BOX_STYLE_PROPS) delete rest[key];
  return rest as P;
}
