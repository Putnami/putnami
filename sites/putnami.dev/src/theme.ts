import { darkColors, type Theme } from '@putnami/ui';

/**
 * The content width of every page: the header, the footer, the designed
 * sections and the documentation shell. One width, so the header and the
 * footer never move when a visitor changes section. A page without a sidebar
 * centers its content inside it and keeps its own readable text columns.
 */
export const PAGE_MAX_WIDTH = '1400px';

/**
 * The outer width of the page, side padding included, for a container that
 * sizes its border box: it aligns with the header.
 */
export const PAGE_SHELL_WIDTH = `calc(${PAGE_MAX_WIDTH} + 48px)`;

/**
 * Sticky offset for the docs rails (left nav, on-this-page TOC). The header
 * scrolls away with the page, so the rails pin near the top of the viewport.
 */
export const DOCS_STICKY_TOP = 24;

/** The terminal-first palette. One palette serves every color mode. */
export const SITE_COLORS = {
  bg: '#0d1117',
  surface: '#161b22',
  raised: '#1c2128',
  border: '#30363d',
  text: '#e6edf3',
  textSoft: '#c9d1d9',
  muted: '#8b949e',
  white: '#ffffff',
  accent: '#2dd4bf',
  accentHover: '#5eead4',
  blue: '#58a6ff',
  green: '#3fb950',
  red: '#f85149',
} as const;

export const SANS_FONT = 'Inter, system-ui, sans-serif';
export const MONO_FONT = "'JetBrains Mono', ui-monospace, Menlo, monospace";

/**
 * The site theme. It gives the same dark palette to the light and the dark
 * mode, so a visitor's stored or system preference never shows another
 * palette, and it squares every corner.
 */
export function putnamiTheme(base: Theme): Theme {
  return {
    ...base,
    colorMode: 'dark',
    colors: {
      ...darkColors,
      primary: {
        ...darkColors.primary,
        main: SITE_COLORS.accent,
        light: SITE_COLORS.accentHover,
        dark: '#14b8a6',
        contrastText: SITE_COLORS.bg,
      },
      info: { ...darkColors.info, main: SITE_COLORS.blue },
      success: { ...darkColors.success, main: SITE_COLORS.green },
      error: { ...darkColors.error, main: SITE_COLORS.red },
      text: { primary: SITE_COLORS.text, secondary: SITE_COLORS.muted, disabled: '#6e7681' },
      background: SITE_COLORS.bg,
      surface: SITE_COLORS.surface,
      surfaceHover: SITE_COLORS.raised,
      border: SITE_COLORS.border,
    },
    radii: { sm: '0', md: '0', lg: '0', full: '0' },
    typography: {
      ...base.typography,
      fontFamily: { sans: SANS_FONT, mono: MONO_FONT },
    },
  };
}
