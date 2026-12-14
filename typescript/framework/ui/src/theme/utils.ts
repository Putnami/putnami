import type { Theme } from './theme';
import { RAMP_STEPS, RAMPS, TONES } from './tones';

function isObject(value: unknown): value is object {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return isObject(value);
}

/** Recursively merges a partial theme into a base theme. */
/** `Partial` at every depth: each nested object may also omit fields. */
export type DeepPartial<T> = { [K in keyof T]?: T[K] extends object ? DeepPartial<T[K]> : T[K] };

export function deepMerge<T extends object>(target: T, source: DeepPartial<T>): T {
  const result = { ...target } as T;
  for (const key in source) {
    const sourceValue = source[key as keyof T];
    const targetValue = target[key as keyof T];
    if (isObject(sourceValue) && isObject(targetValue)) {
      (result as Record<string, unknown>)[key] = deepMerge(targetValue as object, sourceValue as object);
    } else if (sourceValue !== undefined) {
      (result as Record<string, unknown>)[key] = sourceValue;
    }
  }
  return result;
}

/** Retrieves a value from a nested object using dot-notation path. */
export const getThemeValue = (obj: unknown, path: string | number): unknown => {
  if (!obj || path == null) return undefined;
  const pathStr = String(path);
  if (!pathStr.includes('.')) {
    return isRecord(obj) ? obj[pathStr] : undefined;
  }

  return pathStr.split('.').reduce<unknown>((acc, part) => (isRecord(acc) ? acc[part] : undefined), obj);
};

/** Resolves a color string against the theme's color tokens. */
export const getColor = (theme: Theme, value: string): string => {
  const themeColor = getThemeValue(theme.colors, value);
  if (typeof themeColor === 'string') return themeColor;
  return value;
};

/** Resolves a spacing value (number or token name) against the theme. */
export const getSpacing = (theme: Theme, value: string | number): string | number => {
  if (typeof value === 'number') {
    return theme.spacing(value);
  }
  // Look up token from theme.space (xs, sm, md, lg, xl, xxl)
  const spaceValue = theme.space[value as keyof typeof theme.space];
  if (spaceValue) {
    return spaceValue;
  }
  return value;
};

/** The CSS custom property `GlobalStyles` emits for each semantic color token. */
const COLOR_VARIABLES: Record<string, string> = {
  background: '--color-bg',
  surface: '--color-surface',
  surfaceHover: '--color-surface-hover',
  border: '--color-border',
  'text.primary': '--color-text',
  'text.secondary': '--color-text-muted',
  'text.disabled': '--color-text-dim',
};

// Each ramp of the palette of each mode: `<ramp>.<step>` is `--color-<ramp>-<step>`.
for (const ramp of RAMPS) {
  for (const step of RAMP_STEPS) COLOR_VARIABLES[`${ramp}.${step}`] = `--color-${ramp}-${step}`;
}
for (const tone of TONES) {
  COLOR_VARIABLES[tone] = `--color-${tone}`;
  COLOR_VARIABLES[`${tone}.main`] = `--color-${tone}`;
  COLOR_VARIABLES[`${tone}.light`] = `--color-${tone}-light`;
  COLOR_VARIABLES[`${tone}.dark`] = `--color-${tone}-dark`;
  COLOR_VARIABLES[`${tone}.contrastText`] = `--color-on-${tone}`;
}

/**
 * Resolves a color for a style: a semantic token becomes the custom property the
 * theme emits for it, such as `var(--color-surface-hover)` for `surfaceHover`, so
 * the style follows the color mode and any palette that redefines the property.
 * Any other value resolves as `getColor` does.
 */
export const getColorStyle = (theme: Theme, value: string): string => {
  const variable = COLOR_VARIABLES[value];
  return variable ? `var(${variable})` : getColor(theme, value);
};
