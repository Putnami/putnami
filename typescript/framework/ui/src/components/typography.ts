// Internal to the components: how Text and Heading map their tokens to the theme's custom properties.

/** The font sizes of the theme's type ramp, each read from its `--fs-*` custom property. */
const FONT_SIZES = new Set<string>(['xs', 'sm', 'md', 'lg', 'xl', '2xl', '3xl', '4xl']);

/** A font size token as its custom property; any other value as written. */
const fontSizeValue = (size: string): string => (FONT_SIZES.has(size) ? `var(--fs-${size})` : size);

/** A size, a value or a responsive array, mapped entry by entry. */
export const fontSizes = (size: string | string[]): string | string[] =>
  Array.isArray(size) ? size.map(fontSizeValue) : fontSizeValue(size);

/** The font weights of the theme, each with a `data-weight` rule that reads its `--fw-*` custom property. */
const FONT_WEIGHTS = new Set<string>(['regular', 'medium', 'semibold', 'bold']);

/** The `data-weight` of a weight: the weight itself when the theme has it, else `fallback`. */
export const fontWeight = (weight: string, fallback: string): string => (FONT_WEIGHTS.has(weight) ? weight : fallback);

/**
 * The text colors, as the custom properties of the global stylesheet, never as
 * `theme.colors.*`, so the browser resolves them again when the color mode changes.
 */
export const TEXT_COLORS: Readonly<Record<string, string>> = {
  primary: 'var(--color-text)',
  secondary: 'var(--color-text-muted)',
  disabled: 'var(--color-text-dim)',
};

/** The status colors Text takes besides the text colors. */
export const STATUS_COLORS: Readonly<Record<string, string>> = {
  error: 'var(--color-error)',
  success: 'var(--color-success)',
  warning: 'var(--color-warning)',
  info: 'var(--color-info)',
};
