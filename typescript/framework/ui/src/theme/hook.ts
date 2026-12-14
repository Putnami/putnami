'use client';

import { type ComponentProps, type ComponentType, createElement, forwardRef, useContext } from 'react';
import { ThemeContext } from './context';
import { ColorModeContext, type ColorModeContextValue } from './provider';
import type { Theme } from './theme';

/** What `useTheme` returns outside a `ThemeProvider`: an empty theme. */
const NO_THEME = {} as Theme;

/**
 * Hook to access the current theme: the one the nearest `ThemeProvider` resolved for
 * the color mode. Outside one, an empty object.
 */
export const useTheme = <T extends Theme>(): T => (useContext(ThemeContext)?.theme ?? NO_THEME) as T;

/**
 * HOC that injects the current theme as the `theme` prop of the wrapped component.
 * A `theme` prop given to the wrapper wins, and the ref reaches the wrapped component.
 */
export function withTheme<C extends ComponentType<ComponentProps<C> & { theme?: Theme }>>(Component: C) {
  const Themed = forwardRef<unknown, Omit<ComponentProps<C>, 'theme'> & { theme?: Theme }>(function Themed(props, ref) {
    const theme = useTheme();
    return createElement(Component as ComponentType<Record<string, unknown>>, { theme, ref, ...props });
  });
  Themed.displayName = `WithTheme(${Component.displayName || Component.name || 'Component'})`;
  return Themed;
}

/** Hook to read and set the current color mode. Must be used within ThemeProvider. */
export function useColorMode(): ColorModeContextValue {
  const context = useContext(ColorModeContext);
  if (!context) {
    throw new Error('useColorMode must be used within a ThemeProvider');
  }
  return context;
}
