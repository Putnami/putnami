'use client';

import { useDocumentMeta } from '@putnami/web';
import { createContext, useCallback, useEffect, useMemo, useState } from 'react';
import {
  buildColorModeScript,
  isColorModeScript,
  parseStoredColorMode,
  resolveColorMode,
  STORAGE_KEY,
} from './color-mode';
import { ThemeContext } from './context';
import { createTheme } from './default';
import { globalStylesheet } from './global-style';
import { StylesheetOwnerDepth, useColorModeAttribute, useThemeStylesheet } from './stylesheet';
import type { ColorMode, ResolvedColorMode, Theme } from './theme';
import { deepMerge } from './utils';

const isServer = typeof window === 'undefined';

/** Context value providing color mode state and setter. */
export interface ColorModeContextValue {
  colorMode: ColorMode;
  setColorMode: (mode: ColorMode) => void;
  resolvedColorMode: ResolvedColorMode;
}

export const ColorModeContext = createContext<ColorModeContextValue | null>(null);

function getStoredColorMode(): ColorMode | null {
  if (typeof window === 'undefined') return null;
  return parseStoredColorMode(localStorage.getItem(STORAGE_KEY));
}

/** Props for the ThemeProvider component. */
export interface ThemeProviderProps {
  theme?: Partial<Theme> | ((baseTheme: Theme) => Theme);
  colorMode?: ColorMode;
  children: React.ReactNode;
}

/** Resolves a user theme override against a base theme for one color mode. */
export function resolveTheme(themeProp: ThemeProviderProps['theme'], colorMode: ResolvedColorMode): Theme {
  const baseTheme = createTheme(colorMode);

  if (!themeProp) {
    return baseTheme;
  }

  if (typeof themeProp === 'function') {
    return themeProp(baseTheme);
  }

  return deepMerge(baseTheme, themeProp);
}

/**
 * Root provider that supplies the theme and the color mode context, and delivers the
 * global stylesheet of both palettes. Handles SSR color-mode flash prevention. Of nested
 * providers and `GlobalStyles`, the innermost one delivers the stylesheet of the document,
 * on the server and in the browser alike. The mode of `<html>` is decided by one provider
 * of the document, in any React root: one with a `colorMode` prop, else the outermost, else
 * the first mounted. Each provider still resolves its own mode for its descendants.
 */
export function ThemeProvider({ theme: themeProp, colorMode: colorModeProp, children }: ThemeProviderProps) {
  // Initialize color mode from prop or default to 'system'
  // We avoid reading from storage during initialization to prevent hydration mismatch
  const [colorMode, setColorModeState] = useState<ColorMode>(() => {
    if (colorModeProp) return colorModeProp;
    return 'system';
  });

  // Sync with storage on mount
  useEffect(() => {
    if (!colorModeProp) {
      const stored = getStoredColorMode();
      if (stored) {
        setColorModeState(stored);
      }
    }
  }, [colorModeProp]);

  // Initialize to 'light' to match the server render and avoid hydration mismatch.
  // The actual system preference is read in the useEffect below, after hydration.
  const [systemMode, setSystemMode] = useState<ResolvedColorMode>('light');

  // Read actual system color mode after hydration + listen for changes
  useEffect(() => {
    const mediaQuery = window.matchMedia('(prefers-color-scheme: dark)');
    setSystemMode(mediaQuery.matches ? 'dark' : 'light');
    const handler = (e: MediaQueryListEvent) => {
      setSystemMode(e.matches ? 'dark' : 'light');
    };
    mediaQuery.addEventListener('change', handler);
    return () => mediaQuery.removeEventListener('change', handler);
  }, []);

  // Sync with controlled colorMode prop
  useEffect(() => {
    if (colorModeProp) {
      setColorModeState(colorModeProp);
    }
  }, [colorModeProp]);

  const resolvedColorMode: ResolvedColorMode = resolveColorMode(colorMode, systemMode);

  const setColorMode = useCallback((mode: ColorMode) => {
    setColorModeState(mode);
    if (typeof window !== 'undefined') {
      localStorage.setItem(STORAGE_KEY, mode);
    }
  }, []);

  // Resolve both palettes so the global stylesheet switches custom CSS variables
  // without re-rendering components. A theme factory receives the matching base theme
  // for each mode, preserving mode-specific overrides.
  const { lightTheme, darkTheme } = useMemo(
    () => ({ lightTheme: resolveTheme(themeProp, 'light'), darkTheme: resolveTheme(themeProp, 'dark') }),
    [themeProp],
  );
  const themes = useMemo(
    () => ({ theme: resolvedColorMode === 'dark' ? darkTheme : lightTheme, lightTheme, darkTheme }),
    [lightTheme, darkTheme, resolvedColorMode],
  );
  const stylesheet = useMemo(() => globalStylesheet(lightTheme, darkTheme), [lightTheme, darkTheme]);

  const colorModeValue = useMemo(
    () => ({
      colorMode,
      setColorMode,
      resolvedColorMode,
    }),
    [colorMode, setColorMode, resolvedColorMode],
  );

  const depth = useThemeStylesheet(stylesheet);
  // The resolved theme names the mode the page is drawn in: a theme may pin it, whatever the preference.
  useColorModeAttribute(themes.theme.colorMode, depth, colorModeProp !== undefined);

  // On the server, a blocking script detects the color mode before first paint. It sets
  // data-color-mode on <html> so the static CSS variables of the global stylesheet apply the
  // correct palette immediately, avoiding a flash and ensuring Firefox/Safari render the
  // right background.
  const documentMeta = useDocumentMeta();
  if (isServer && documentMeta) {
    documentMeta.scripts ||= [];
    if (!documentMeta.scripts.some(isColorModeScript)) {
      documentMeta.scripts.unshift({ children: buildColorModeScript() });
    }
  }

  return (
    <ColorModeContext.Provider value={colorModeValue}>
      <ThemeContext.Provider value={themes}>
        <StylesheetOwnerDepth value={depth}>{children}</StylesheetOwnerDepth>
      </ThemeContext.Provider>
    </ColorModeContext.Provider>
  );
}
