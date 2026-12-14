import { createTheme } from '../../src/theme/default';
import type { Theme } from '../../src/theme/theme';

// The palettes of the nested-owner tests, shared by the server and the browser tests so both assert the same text.

/** A light theme whose background marks a `GlobalStyles` override. */
export const OVERRIDE_LIGHT: Theme = {
  ...createTheme('light'),
  colors: { ...createTheme('light').colors, background: '#000001' },
};

/** The theme of an outer `ThemeProvider`. */
export const OUTER_THEME = (base: Theme): Theme => ({ ...base, colors: { ...base.colors, background: '#000002' } });

/** The theme of an inner `ThemeProvider`. */
export const INNER_THEME = (base: Theme): Theme => ({ ...base, colors: { ...base.colors, background: '#000003' } });
