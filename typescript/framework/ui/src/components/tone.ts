import { css } from '../emotion';

import { TONES } from '../theme/tones';

/**
 * Binds the local `--ui-tone*` properties to the theme's custom properties, per
 * `data-tone` value: `--ui-tone` (the tone), `--ui-tone-contrast` (text on the
 * tone), `--ui-tone-soft` (a tinted background), `--ui-tone-line` (a border) and
 * `--ui-tone-text` (text on the soft background).
 *
 * The rules are static: a component sets `data-tone` and draws with the local
 * properties, so its class is the same in every mode and palette, and the browser
 * resolves the color from whatever the page's properties say.
 */
export const toneProperties = css`
  ${TONES.map(
    (tone) => `
  &[data-tone='${tone}'] {
    --ui-tone: var(--color-${tone});
    --ui-tone-contrast: var(--color-on-${tone});
    --ui-tone-soft: var(--color-${tone}-soft);
    --ui-tone-line: var(--color-${tone}-line);
    --ui-tone-text: var(--color-${tone}-text);
  }`,
  ).join('')}

  &[data-tone='gray'] {
    --ui-tone: var(--color-text-muted);
    --ui-tone-contrast: var(--color-bg);
    --ui-tone-soft: var(--color-surface-hover);
    --ui-tone-line: color-mix(in srgb, var(--color-text-muted) 60%, var(--color-bg));
    --ui-tone-text: var(--color-text-muted);
  }
`;
