'use client';

import { createContext } from 'react';
import type { Theme } from './theme';

/** What a `ThemeProvider` resolved: the theme of the current color mode, and the theme of each mode. */
export interface ResolvedThemes {
  theme: Theme;
  lightTheme: Theme;
  darkTheme: Theme;
}

/** The themes of the nearest `ThemeProvider`; `null` outside one. Internal to the package. */
export const ThemeContext = createContext<ResolvedThemes | null>(null);
