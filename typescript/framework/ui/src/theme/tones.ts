// Internal to the theme: GlobalStyles emits these properties; the module is not part of the public API.

/** The semantic tones that carry derived `-soft`, `-line` and `-text` properties. */
export const TONES = ['primary', 'secondary', 'info', 'success', 'warning', 'error'] as const;

/** Share of the tone in its tinted background, its border and its text, mixed with the background or the text. */
export const TONE_MIX = { soft: 14, line: 40, text: 40 } as const;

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
