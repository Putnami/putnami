import { css } from '../emotion';
import { toneProperties } from './tone';

/**
 * The look of a button, shared by `Button` and `ButtonLink`. Every rule is static:
 * the size, variant and tone are data attributes, and the colors are the theme's
 * custom properties, so a mode or palette change recolors a rendered button.
 */
export const buttonStyles = css`
  ${toneProperties}
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-family: var(--font-sans);
  font-weight: 500;
  border-radius: var(--radius-md);
  cursor: pointer;
  transition: all var(--transition-fast);
  text-decoration: none;
  white-space: nowrap;
  user-select: none;
  position: relative;
  box-sizing: border-box;
  height: 40px;
  min-height: 40px;
  padding: 0 16px;
  font-size: 1rem;
  gap: 8px;

  &[data-size='sm'] {
    height: 32px;
    min-height: 32px;
    padding: 0 12px;
    font-size: 0.875rem;
    gap: 6px;
  }

  &[data-size='lg'] {
    height: 48px;
    min-height: 48px;
    padding: 0 24px;
    font-size: 1.125rem;
    gap: 10px;
  }

  &[data-variant='solid'] {
    background: var(--ui-tone);
    color: var(--ui-tone-contrast);
    border: none;
  }

  &[data-variant='solid']:hover:not(:disabled, [aria-disabled='true']) {
    background: color-mix(in srgb, var(--ui-tone) 85%, var(--color-text));
  }

  &[data-variant='solid']:active:not(:disabled, [aria-disabled='true']) {
    background: color-mix(in srgb, var(--ui-tone) 75%, var(--color-text));
  }

  &[data-variant='outline'] {
    background: transparent;
    color: var(--ui-tone-text);
    border: 1px solid var(--ui-tone);
  }

  &[data-variant='ghost'] {
    background: transparent;
    color: var(--ui-tone-text);
    border: none;
  }

  &[data-variant='outline']:hover:not(:disabled, [aria-disabled='true']),
  &[data-variant='ghost']:hover:not(:disabled, [aria-disabled='true']) {
    background: var(--ui-tone-soft);
  }

  &[data-variant='outline']:active:not(:disabled, [aria-disabled='true']),
  &[data-variant='ghost']:active:not(:disabled, [aria-disabled='true']) {
    background: color-mix(in srgb, var(--ui-tone) 24%, var(--color-bg));
  }

  &[data-variant='link'] {
    background: transparent;
    color: var(--ui-tone-text);
    border: none;
    padding: 0;
    height: auto;
    min-height: auto;
    /* Underlined at rest: its tint alone would not set it apart from the text around it. */
    text-decoration: underline;
    text-underline-offset: 0.2em;
  }

  &[data-variant='link']:hover:not(:disabled, [aria-disabled='true']) {
    text-decoration-thickness: 2px;
  }

  &[data-full-width] {
    width: 100%;
  }

  &:focus-visible {
    outline: 2px solid var(--color-primary);
    outline-offset: 2px;
  }

  &:disabled,
  &[aria-disabled='true'] {
    opacity: 0.5;
    cursor: not-allowed;
  }

  &:active:not(:disabled, [aria-disabled='true']) {
    transform: scale(0.98);
  }

  &[aria-busy='true'] {
    cursor: wait;
    pointer-events: none;
  }
`;

/** The icon beside a button's label; hidden while the button is busy. */
export const buttonIconStyles = css`
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;

  [aria-busy='true'] > & {
    visibility: hidden;
  }

  svg {
    width: 1em;
    height: 1em;
  }
`;

/** A button's label; hidden while the button is busy, so the spinner shows alone. */
export const buttonContentStyles = css`
  [aria-busy='true'] > & {
    visibility: hidden;
  }
`;
