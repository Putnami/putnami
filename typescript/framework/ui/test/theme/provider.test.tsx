import { afterEach, describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import type { ReactElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { createTheme } from '../../src/theme/default';
import { GlobalStyles, globalStylesheet, semanticColorVars } from '../../src/theme/global-style';
import { buildColorModeScript } from '../../src/theme/color-mode';
import { useTheme, withTheme } from '../../src/theme/hook';
import { resolveTheme, ThemeProvider } from '../../src/theme/provider';
import type { Theme } from '../../src/theme/theme';
import { Box } from '../../src/layout/box';
import { setMockDocumentMeta } from '../setup';
import { INNER_THEME, OUTER_THEME, OVERRIDE_LIGHT } from './nested-owners';

/** Renders `ui` as the server renders a document, and returns the markup and the styles every extractor hands over. */
function renderDocument(ui: ReactElement): { html: string; styles: unknown[]; again: unknown[] } {
  const documentMeta: { styleExtractors?: Array<() => unknown[]> } = {};
  setMockDocumentMeta(documentMeta);
  const html = renderToStaticMarkup(ui);
  const pull = () => (documentMeta.styleExtractors ?? []).flatMap((extractor) => extractor());
  return { html, styles: pull(), again: pull() };
}

/** The theme's style element the server writes: the winner's text and depth, its id, and the id of every owner, in order. */
const themeStyle = (text: string, depth: number) => ({
  dangerouslySetInnerHTML: { __html: text },
  'data-putnami-theme': '',
  'data-putnami-theme-depth': String(depth),
  'data-putnami-theme-owner': expect.any(String),
  'data-putnami-theme-owners': expect.any(String),
});

/** The ids the server's style element names: its winner, and every owner, in order. */
const ownersOf = (styles: unknown[]) => {
  const style = styles[0] as Record<string, string>;
  return { winner: style['data-putnami-theme-owner'], owners: JSON.parse(style['data-putnami-theme-owners'] ?? '[]') };
};
const sheetOf = (theme: Parameters<typeof resolveTheme>[0]) =>
  globalStylesheet(resolveTheme(theme, 'light'), resolveTheme(theme, 'dark'));

describe('ThemeProvider', () => {
  afterEach(() => {
    setMockDocumentMeta(null);
  });

  specTest(
    'emits custom color variables for both palettes from a theme factory',
    {
      feature: 'typescript/ui-system',
      requirement: 'mode-reactive-colors',
      check: 'both-palettes-emit-custom-color-variables',
    },
    () => {
      const theme = (baseTheme: Theme): Theme => ({
        ...baseTheme,
        colors: {
          ...baseTheme.colors,
          background: baseTheme.colorMode === 'light' ? '#fefce8' : '#172554',
          error: {
            ...baseTheme.colors.error,
            main: baseTheme.colorMode === 'light' ? '#b91c1c' : '#fca5a5',
          },
          text: {
            ...baseTheme.colors.text,
            primary: baseTheme.colorMode === 'light' ? '#422006' : '#fef3c7',
          },
        },
      });
      const lightCss = semanticColorVars(resolveTheme(theme, 'light').colors);
      const darkCss = semanticColorVars(resolveTheme(theme, 'dark').colors);

      expect(lightCss).toContain('--color-bg: #fefce8;');
      expect(lightCss).toContain('--color-text: #422006;');
      expect(lightCss).toContain('--color-error: #b91c1c;');
      expect(darkCss).toContain('--color-bg: #172554;');
      expect(darkCss).toContain('--color-text: #fef3c7;');
      expect(darkCss).toContain('--color-error: #fca5a5;');
    },
  );

  test('supports rendering GlobalStyles without palette props', () => {
    expect(() =>
      renderToStaticMarkup(
        <ThemeProvider colorMode='light'>
          <GlobalStyles />
        </ThemeProvider>,
      ),
    ).not.toThrow();
  });

  specTest(
    'registers exactly one blocking color-mode script during SSR',
    {
      feature: 'typescript/ui-system',
      requirement: 'ssr-color-mode',
      check: 'the-bootstrap-script-is-registered-exactly-once-during-ssr',
    },
    () => {
      const documentMeta: {
        scripts?: Array<{ children?: unknown }>;
        styleExtractors?: Array<() => unknown[]>;
      } = {};
      setMockDocumentMeta(documentMeta);

      renderToStaticMarkup(<ThemeProvider colorMode='system'>first</ThemeProvider>);
      renderToStaticMarkup(<ThemeProvider colorMode='system'>second</ThemeProvider>);

      expect(documentMeta.scripts).toHaveLength(1);
      expect(documentMeta.scripts?.[0]?.children).toBe(buildColorModeScript());
      // One extractor for the theme stylesheet of the document, however many providers render.
      expect(documentMeta.styleExtractors).toHaveLength(1);
    },
  );
  test('the SSR style extractor hands the theme stylesheet over once, however many chunks the render streams', async () => {
    const [atShell, again, late, last] = await streamExtractorCalls();

    // The theme stylesheet comes once, with the shell.
    expect(JSON.stringify(atShell)).toStartWith('[{"dangerouslySetInnerHTML":{"__html":"');
    expect((atShell as Array<Record<string, unknown>>)[0]?.['data-putnami-theme']).toBe('');
    expect(atShell).toHaveLength(1);
    expect(again).toEqual([]);
    expect(late).toEqual([]);
    expect(last).toEqual([]);
  });

  test('hands the stylesheet over again, after the root, when a boundary that resolves later renders an inner provider', async () => {
    const [atShell, again, late, last] = await streamExtractorCalls('late-owner');
    const html = (calls: unknown) =>
      (calls as Array<{ dangerouslySetInnerHTML: { __html: string } }>)[0]?.dangerouslySetInnerHTML.__html;
    expect(atShell).toHaveLength(1);
    expect(html(atShell)).toContain('--color-bg: #ffffff;');
    expect(again).toEqual([]);
    expect(late).toHaveLength(1);
    expect(html(late)).toContain('--color-bg: #000003;');
    // Each element names the winner's depth and the owners rendered so far, in order: the browser adopts the last one.
    expect(atShell).toEqual([themeStyle(html(atShell) ?? '', 1)]);
    expect(late).toEqual([themeStyle(html(late) ?? '', 2)]);
    expect(ownersOf(atShell as unknown[]).owners).toHaveLength(1);
    expect(ownersOf(late as unknown[]).owners).toEqual([
      ...ownersOf(atShell as unknown[]).owners,
      ownersOf(late as unknown[]).winner,
    ]);
    expect(last).toEqual([]);
  });
});

/** What the extractors return in a streamed render of the fixture, at the shell, again, after the late boundary and again. */
async function streamExtractorCalls(...args: string[]): Promise<unknown[]> {
  const run = Bun.spawn([process.execPath, `${import.meta.dir}/../fixtures/ssr-style-extractor.tsx`, ...args], {
    cwd: `${import.meta.dir}/../..`,
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const [out, err, code] = await Promise.all([
    new Response(run.stdout).text(),
    new Response(run.stderr).text(),
    run.exited,
  ]);
  expect(code, err).toBe(0);
  return JSON.parse(out) as unknown[];
}

describe('nested owners of the stylesheet on the server', () => {
  afterEach(() => {
    setMockDocumentMeta(null);
  });

  specTest(
    'hands over the stylesheet of the innermost ThemeProvider or GlobalStyles, as the browser writes it',
    {
      feature: 'typescript/ui-system',
      requirement: 'mode-reactive-colors',
      check: 'the-innermost-owner-writes-the-stylesheet-on-the-server',
    },
    () => {
      const override = renderDocument(
        <ThemeProvider colorMode='light'>
          <GlobalStyles lightTheme={OVERRIDE_LIGHT} />
        </ThemeProvider>,
      );
      expect(override.styles).toEqual([themeStyle(globalStylesheet(OVERRIDE_LIGHT, createTheme('dark')), 2)]);
      // The provider renders, then the GlobalStyles inside it, which wins.
      const { winner, owners } = ownersOf(override.styles);
      expect(owners).toHaveLength(2);
      expect(owners[1]).toBe(winner);
      expect(override.again).toEqual([]);

      const nested = renderDocument(
        <ThemeProvider colorMode='light' theme={OUTER_THEME}>
          <ThemeProvider colorMode='light' theme={INNER_THEME}>
            content
          </ThemeProvider>
          <span>after the inner provider</span>
        </ThemeProvider>,
      );
      expect(nested.styles).toEqual([themeStyle(sheetOf(INNER_THEME), 2)]);
      expect(nested.again).toEqual([]);
    },
  );

  test('between owners at the same depth, hands over the stylesheet of the last one', () => {
    const siblings = renderDocument(
      <>
        <ThemeProvider colorMode='light' theme={OUTER_THEME}>
          first
        </ThemeProvider>
        <ThemeProvider colorMode='light' theme={INNER_THEME}>
          second
        </ThemeProvider>
      </>,
    );
    expect(siblings.styles).toEqual([themeStyle(sheetOf(INNER_THEME), 1)]);
    const { winner, owners } = ownersOf(siblings.styles);
    expect(owners).toHaveLength(2);
    expect(owners[1]).toBe(winner);
  });
});

describe('the global stylesheet', () => {
  afterEach(() => {
    setMockDocumentMeta(null);
  });

  test('hands the head the global stylesheet of both palettes once, from the first of the extractors', () => {
    const documentMeta: { styleExtractors?: (() => unknown[])[] } = {};
    setMockDocumentMeta(documentMeta);
    const theme = (base: Theme): Theme => ({
      ...base,
      colors: { ...base.colors, background: base.colorMode === 'light' ? '#fefce8' : '#172554' },
    });

    renderToStaticMarkup(
      <ThemeProvider theme={theme} colorMode='dark'>
        <GlobalStyles />
      </ThemeProvider>,
    );

    const [extractor, ...others] = documentMeta.styleExtractors ?? [];
    expect(others).toHaveLength(0);
    const expected = globalStylesheet(resolveTheme(theme, 'light'), resolveTheme(theme, 'dark'));
    expect(extractor?.()).toEqual([themeStyle(expected, 2)]);
    expect(extractor?.()).toEqual([]);
    expect(expected).toContain('--color-bg: #fefce8;');
    expect(expected).toContain('--color-bg: #172554;');
  });

  test('registers nothing outside a document render', () => {
    expect(renderToStaticMarkup(<ThemeProvider>content</ThemeProvider>)).toBe('content');
  });

  test('declares the light palette on the root and the dark one under the dark color mode', () => {
    const css = globalStylesheet(createTheme('light'), createTheme('dark'));
    const dark = css.indexOf("html[data-color-mode='dark'] {");
    expect(css.indexOf(':root {')).toBeLessThan(dark);
    expect(css.slice(0, dark)).toContain(`--color-bg: ${createTheme('light').colors.background};`);
    expect(css.slice(dark)).toContain(`--color-bg: ${createTheme('dark').colors.background};`);
    expect(css).toContain('--fs-md: 1rem;');
    expect(css).toContain('.surface-terminal {');
  });

  test('puts every rule in the putnami-base cascade layer, so every unlayered rule of a component or a page outranks it', () => {
    const css = globalStylesheet(createTheme('light'), createTheme('dark'))
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .trim();
    const opening = '@layer putnami-base {';
    expect(css.startsWith(opening)).toBe(true);
    // The brace that closes the layer is the last character: no rule stands outside it.
    let depth = 0;
    let close = -1;
    for (let index = opening.length - 1; index < css.length; index++) {
      if (css[index] === '{') depth++;
      if (css[index] === '}' && --depth === 0) {
        close = index;
        break;
      }
    }
    expect(close).toBe(css.length - 1);
    const layer = css.slice(opening.length, close);
    for (const rule of [
      ':root {',
      "html[data-color-mode='dark'] {",
      '.surface-terminal {',
      'h1:first-child',
      'p:last-child {',
    ]) {
      expect(layer).toContain(rule);
    }
    for (const utility of ['.section-label {', '.display {', '.skip-link {', 'pre.code-block {', '.skeleton {']) {
      expect(layer).toContain(utility);
    }
    expect(layer).toContain('@media (prefers-reduced-motion: reduce)');
  });

  test('lets a component rule win over the focus policy wherever the stylesheet lands', () => {
    const css = globalStylesheet(createTheme('light'), createTheme('dark'));
    expect(css).toContain(':where(:focus) {');
    expect(css).toContain(':where(:focus-visible) {');
    expect(css).not.toMatch(/^\s*:focus(-visible)? \{/m);
  });

  test('reads the theme of the provider, and outside one an empty object', () => {
    let inside: Theme | undefined;
    let outside: Theme | undefined;
    function Probe({ into }: { into: (theme: Theme) => void }) {
      into(useTheme<Theme>());
      return null;
    }
    renderToStaticMarkup(
      <ThemeProvider colorMode='dark'>
        <Probe into={(theme) => (inside = theme)} />
      </ThemeProvider>,
    );
    renderToStaticMarkup(<Probe into={(theme) => (outside = theme)} />);
    expect(inside?.colorMode).toBe('dark');
    expect(inside?.colors.background).toBe(createTheme('dark').colors.background);
    expect(outside).toEqual({} as Theme);
  });

  test('withTheme hands the theme of the provider to a component as its theme prop, which a given one overrides', () => {
    const seen: Array<Theme | undefined> = [];
    const Probe = withTheme(function Probe({ theme, label }: { theme?: Theme; label: string }) {
      seen.push(theme);
      return <span>{label}</span>;
    });
    const html = renderToStaticMarkup(
      <ThemeProvider colorMode='dark'>
        <Probe label='themed' />
        <Probe label='given' theme={createTheme('light')} />
      </ThemeProvider>,
    );
    expect(html).toBe('<span>themed</span><span>given</span>');
    expect(seen.map((theme) => theme?.colorMode)).toEqual(['dark', 'light']);
    expect(Probe.displayName).toBe('WithTheme(Probe)');
  });
});

describe('the ramps of the palettes', () => {
  afterEach(() => {
    setMockDocumentMeta(null);
  });

  const purple = {
    50: '#faf5ff',
    100: '#f3e8ff',
    200: '#e9d5ff',
    300: '#d8b4fe',
    400: '#c084fc',
    500: '#a855f7',
    600: '#9333ea',
    700: '#7e22ce',
    800: '#6b21a8',
    900: '#581c87',
  };
  const darkPurple = { ...purple, 500: '#7c3aed', 900: '#2e1065' };

  specTest(
    'resolves a ramp step to the ramp of the palette of each mode',
    {
      feature: 'typescript/ui-system',
      requirement: 'mode-reactive-colors',
      check: 'a-ramp-step-resolves-to-the-ramp-of-the-palette-of-each-mode',
    },
    () => {
      // A custom secondary ramp, with steps of its own in the dark palette.
      const theme = (base: Theme): Theme => ({
        ...base,
        colors: {
          ...base.colors,
          secondary: { ...base.colors.secondary, ...(base.colorMode === 'dark' ? darkPurple : purple) },
        },
      });
      const { html, styles } = renderDocument(
        <ThemeProvider colorMode='light' theme={theme}>
          <Box bg='secondary.500' color='gray.200'>
            x
          </Box>
        </ThemeProvider>,
      );
      expect(html).toContain('style="background-color:var(--color-secondary-500);color:var(--color-gray-200)"');

      const css =
        (styles as Array<{ dangerouslySetInnerHTML: { __html: string } }>)[0]?.dangerouslySetInnerHTML.__html ?? '';
      const dark = css.indexOf("html[data-color-mode='dark'] {");
      const [light, darkRules] = [css.slice(0, dark), css.slice(dark)];
      expect(light).toContain('--color-secondary-500: #a855f7;');
      expect(darkRules).toContain('--color-secondary-500: #7c3aed;');
      expect(darkRules).toContain('--color-secondary-900: #2e1065;');
      for (const step of [50, 100, 200, 300, 400, 500, 600, 700, 800, 900] as const) {
        expect(light).toContain(`--color-gray-${step}: ${createTheme('light').colors.gray[step]};`);
        expect(darkRules).toContain(`--color-gray-${step}: ${createTheme('dark').colors.gray[step]};`);
        expect(light).toContain(`--color-primary-${step}: ${createTheme('light').colors.primary[step]};`);
      }
      // The raw ramps by hue stay, from the light palette.
      expect(light).toContain(`--neutral-500: ${createTheme('light').colors.gray[500]};`);
      expect(light).toContain(`--teal-500: ${createTheme('light').colors.primary[500]};`);
    },
  );
});
