import type React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { ThemeProvider } from '../../src/theme/provider';
import type { ColorMode } from '../../src/theme/theme';

export const render = (ui: React.ReactElement, colorMode: ColorMode = 'light'): string =>
  renderToStaticMarkup(<ThemeProvider colorMode={colorMode}>{ui}</ThemeProvider>);

/**
 * Renders `ui` in both color modes. A component styled from the CSS custom properties
 * renders the same markup in both: its classes are static, and the browser resolves the
 * colors of the mode.
 */
export const renderBothModes = (ui: React.ReactElement): { light: string; dark: string } => ({
  light: render(ui, 'light'),
  dark: render(ui, 'dark'),
});
