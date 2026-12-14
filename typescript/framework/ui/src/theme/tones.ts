import type { ThemeColors } from './theme';

// Internal to the theme: GlobalStyles emits these properties; the module is not part of the public API.

/** The semantic tones that carry derived `-soft`, `-line` and `-text` properties. */
export const TONES = ['primary', 'secondary', 'info', 'success', 'warning', 'error'] as const;

/** The color ramps each palette declares as `--color-<ramp>-50 … --color-<ramp>-900`: one per tone, and `gray`. */
export const RAMPS = [...TONES, 'gray'] as const;

/** The steps of a color ramp. */
export const RAMP_STEPS = [50, 100, 200, 300, 400, 500, 600, 700, 800, 900] as const;

/** Share of the tone in its tinted background, its border and its text, mixed with the background or the text. */
export const TONE_MIX = { soft: 14, line: 40, text: 40 } as const;

/**
 * Share of the tone in the background of a solid control on hover and when pressed. The
 * rest is the tone's state target (see `toneStateTarget`).
 */
export const TONE_STATE_MIX = { hover: 85, active: 75 } as const;

/**
 * Emits the tints of each semantic tone, derived from the tone and the page's own
 * background and text properties: `--color-<tone>-soft` (a tinted background),
 * `--color-<tone>-line` (a border) and `--color-<tone>-text` (text on the soft
 * background). Declared on the root element with the properties they read, they
 * follow the color mode and any palette that redefines those properties there, and
 * a palette may set them directly.
 */
export function toneColorVars(): string {
  return TONES.map(
    (tone) => `
    --color-${tone}-soft: color-mix(in srgb, var(--color-${tone}) ${TONE_MIX.soft}%, var(--color-bg));
    --color-${tone}-line: color-mix(in srgb, var(--color-${tone}) ${TONE_MIX.line}%, var(--color-bg));
    --color-${tone}-text: color-mix(in srgb, var(--color-${tone}) ${TONE_MIX.text}%, var(--color-text));`,
  ).join('');
}

type Rgb = [number, number, number];

const NAMED = new Map<string, Rgb>([
  ['white', [255, 255, 255]],
  ['black', [0, 0, 0]],
]);

/** Parses a hex color, an `rgb()` or `rgba()` color, `white` or `black` into its channels; `undefined` otherwise. */
export function parseColor(value: string): Rgb | undefined {
  const color = value.trim().toLowerCase();
  const named = NAMED.get(color);
  if (named) return named;
  const hex = /^#([0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})$/.exec(color)?.[1];
  if (hex) {
    const digits =
      hex.length <= 4
        ? [...hex.slice(0, 3)].map((digit) => digit + digit)
        : [0, 2, 4].map((at) => hex.slice(at, at + 2));
    return digits.map((pair) => Number.parseInt(pair, 16)) as Rgb;
  }
  const rgb = /^rgba?\(\s*([^)]*)\)$/.exec(color)?.[1];
  if (!rgb) return undefined;
  const channels = rgb
    .split(/\s*[,/]\s*|\s+/)
    .slice(0, 3)
    .map((channel) => (channel.endsWith('%') ? (Number.parseFloat(channel) * 255) / 100 : Number.parseFloat(channel)));
  return channels.length === 3 && channels.every(Number.isFinite) ? (channels as Rgb) : undefined;
}

/** The relative luminance of a color, as WCAG defines it. */
export function relativeLuminance(rgb: Rgb): number {
  const [r, g, b] = rgb.map((channel) => {
    const c = channel / 255;
    return c <= 0.039_28 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  }) as Rgb;
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/**
 * What a solid tone mixes with on hover and when pressed: white when the text on the tone
 * is darker than the tone, black otherwise, so the background moves away from its text and
 * their contrast only grows. When either color is not one `parseColor` reads, the page
 * text, `var(--color-text)`.
 */
export function toneStateTarget(tone: string, text: string): string {
  const toneRgb = parseColor(tone);
  const textRgb = parseColor(text);
  if (!toneRgb || !textRgb) return 'var(--color-text)';
  return relativeLuminance(textRgb) < relativeLuminance(toneRgb) ? '#ffffff' : '#000000';
}

/**
 * Emits the background of each solid tone on hover, `--color-<tone>-hover`, and when
 * pressed, `--color-<tone>-active`, for one resolved palette: the tone mixed with its state
 * target. A palette that redefines a tone and the text on it in CSS, with a text on the
 * other side of the tone than the theme's, sets these two as well.
 */
export function toneStateVars(colors: ThemeColors): string {
  return TONES.map((tone) => {
    const target = toneStateTarget(colors[tone].main, colors[tone].contrastText);
    return `
    --color-${tone}-hover: color-mix(in srgb, var(--color-${tone}) ${TONE_STATE_MIX.hover}%, ${target});
    --color-${tone}-active: color-mix(in srgb, var(--color-${tone}) ${TONE_STATE_MIX.active}%, ${target});`;
  }).join('');
}
