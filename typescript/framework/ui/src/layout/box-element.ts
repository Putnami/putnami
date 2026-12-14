import {
  type ComponentPropsWithoutRef,
  type CSSProperties,
  createElement,
  type ElementType,
  type ForwardedRef,
  type ReactElement,
} from 'react';
import { cx } from '../class-names';
import { getColorStyle, getSpacing, getThemeValue, type Theme, useTheme } from '../theme';
import type { BoxProps } from './box';
import styles from './box.module.css';
import { BREAKPOINTS, RESPONSIVE_PROPERTIES, type ResponsiveProperty, responsiveSlot } from './style-props';

// Internal to the layout: how Box and the components built on it render their element.

/** The props of a Box element: its style props, the props of a `div`, and `as`, the element or component it renders. */
export type BoxElementProps = BoxProps & Omit<ComponentPropsWithoutRef<'div'>, keyof BoxProps> & { as?: ElementType };

type StyleValue = string | number;

/** One CSS declaration a layout prop asks for: a value, or a responsive array of values. */
export interface LayoutDeclaration {
  property: string;
  value: StyleValue | ReadonlyArray<StyleValue | null | undefined>;
  transform?: (value: StyleValue) => StyleValue;
}

const RESPONSIVE = new Set<string>(RESPONSIVE_PROPERTIES);

/** The properties whose number value is a length in pixels. */
const LENGTHS = new Set([
  'width',
  'height',
  'max-width',
  'min-width',
  'top',
  'right',
  'bottom',
  'left',
  'font-size',
  'border-radius',
]);

/** The elements whose `width` and `height` attributes size them, which a Box also sets from a scalar `width` and `height`. */
const SIZED_ELEMENTS = new Set(['img', 'svg', 'video', 'canvas', 'iframe', 'embed', 'object']);

/** The properties that overlap one another: a shorthand and its longhands. */
const family = (property: string): string =>
  property.startsWith('margin') ? 'margin' : property.startsWith('padding') ? 'padding' : property;

const camelCase = (property: string): string =>
  property.replace(/-([a-z])/g, (_, letter: string) => letter.toUpperCase());

/**
 * Maps layout declarations to an inline style and flag attributes. A value is an inline
 * declaration, and a number for a length, such as a `width`, is in pixels. A responsive
 * array sets, per defined entry, the inline custom property of its slot and the flag
 * attribute that applies it, the base for index 0 and the breakpoints in order after it;
 * a null entry is skipped and an entry past the last breakpoint is ignored.
 * `box.module.css` holds the rules the flags select, so media queries apply to them,
 * which they never do to an inline declaration: a value of a property that overlaps a
 * responsive one, such as `margin` beside a responsive `margin-top`, takes the base slot
 * too, so the stylesheet's order decides between them.
 */
export function layoutStyle(declarations: readonly LayoutDeclaration[]): {
  style: Record<string, string>;
  flags: Record<string, ''>;
} {
  const style: Record<string, string> = {};
  const flags: Record<string, ''> = {};
  const responsive = new Set(
    declarations
      .filter((declaration) => Array.isArray(declaration.value) && RESPONSIVE.has(declaration.property))
      .map((declaration) => family(declaration.property)),
  );
  for (const { property, value, transform } of declarations) {
    const format = (entry: StyleValue): string => {
      const resolved = transform ? transform(entry) : entry;
      return typeof resolved === 'number' && LENGTHS.has(property) ? `${resolved}px` : String(resolved);
    };
    if (!RESPONSIVE.has(property) || !responsive.has(family(property))) {
      style[camelCase(property)] = format(value as StyleValue);
      continue;
    }
    const entries = Array.isArray(value) ? value : [value as StyleValue];
    entries.slice(0, BREAKPOINTS.length + 1).forEach((entry, index) => {
      if (entry == null) return;
      const slot = responsiveSlot(property as ResponsiveProperty, BREAKPOINTS[index - 1]?.[0]);
      style[slot.variable] = format(entry);
      flags[slot.flag] = '';
    });
  }
  return { style, flags };
}

/** Whether a size prop holds one set value, not a responsive array. */
const isScalar = (value: BoxProps['width']): value is StyleValue =>
  typeof value === 'number' || (typeof value === 'string' && value !== '');

/** The props a Box keeps off the DOM besides its style props: transient `$` props, a convention of styled components. */
function domProps(props: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const key of Object.keys(props)) {
    if (!key.startsWith('$')) out[key] = props[key];
  }
  return out;
}

/**
 * Renders the element of a Box: its style props, then `declarations`, as an inline
 * style and flags, with the `box` class. Flex, Grid and the components built on a Box
 * pass the declarations of their own props, which come after the Box props.
 */
export function useBoxElement(
  props: BoxElementProps,
  ref: ForwardedRef<HTMLDivElement>,
  declarations: readonly LayoutDeclaration[] = [],
): ReactElement {
  const {
    as = 'div',
    m,
    mt,
    mr,
    mb,
    ml,
    mx,
    my,
    p,
    pt,
    pr,
    pb,
    pl,
    px,
    py,
    width,
    height,
    maxWidth,
    minWidth,
    display,
    textAlign,
    fontSize,
    alignItems,
    justifyContent,
    overflow,
    position,
    top,
    right,
    bottom,
    left,
    zIndex,
    bg,
    color,
    border,
    borderRadius,
    flex,
    flexGrow,
    flexShrink,
    className,
    style,
    ...rest
  } = props;
  const theme = useTheme<Theme>();
  const spacing = (value: StyleValue) => getSpacing(theme, value);
  const own: LayoutDeclaration[] = [];
  // A style prop applies when it is set to a truthy value; zIndex and the flex props when they are defined.
  const add = (
    property: string,
    value: LayoutDeclaration['value'] | undefined,
    transform?: LayoutDeclaration['transform'],
  ) => {
    if (value) own.push({ property, value, transform });
  };
  add('margin', m, spacing);
  add('margin-top', mt, spacing);
  add('margin-right', mr, spacing);
  add('margin-bottom', mb, spacing);
  add('margin-left', ml, spacing);
  add('margin-inline', mx, spacing);
  add('margin-block', my, spacing);
  add('padding', p, spacing);
  add('padding-top', pt, spacing);
  add('padding-right', pr, spacing);
  add('padding-bottom', pb, spacing);
  add('padding-left', pl, spacing);
  add('padding-inline', px, spacing);
  add('padding-block', py, spacing);
  add('width', width);
  add('height', height);
  add('max-width', maxWidth);
  add('min-width', minWidth);
  add('display', display);
  add('text-align', textAlign);
  add('font-size', fontSize);
  add('align-items', alignItems);
  add('justify-content', justifyContent);
  add('overflow', overflow);
  add('position', position);
  add('top', top);
  add('right', right);
  add('bottom', bottom);
  add('left', left);
  if (zIndex !== undefined) own.push({ property: 'z-index', value: zIndex });
  add('background-color', bg, (value) => getColorStyle(theme, String(value)));
  add('color', color, (value) => getColorStyle(theme, String(value)));
  add('border', border);
  add('border-radius', borderRadius, (value) => (getThemeValue(theme.radii, String(value)) as string) || value);
  if (flex !== undefined) own.push({ property: 'flex', value: flex });
  if (flexGrow !== undefined) own.push({ property: 'flex-grow', value: flexGrow });
  if (flexShrink !== undefined) own.push({ property: 'flex-shrink', value: flexShrink });

  const layout = layoutStyle([...own, ...declarations]);
  const sized = typeof as === 'string' && SIZED_ELEMENTS.has(as);
  return createElement(as, {
    ...domProps(rest),
    ...(sized && isScalar(width) ? { width } : {}),
    ...(sized && isScalar(height) ? { height } : {}),
    ...layout.flags,
    ref,
    className: cx(styles['pui-box'], className),
    style: { ...layout.style, ...style } as CSSProperties,
  });
}
