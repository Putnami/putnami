import { afterAll, afterEach, beforeAll, describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { installDom, type Mounted, mount, rerender } from '../components/dom';
import { createTheme } from '../../src/theme/default';
import { GlobalStyles, globalStylesheet } from '../../src/theme/global-style';
import { resolveTheme, ThemeProvider } from '../../src/theme/provider';
import { applyClientStylesheet } from '../../src/theme/stylesheet';
import { useColorMode } from '../../src/theme/hook';
import type { ColorMode, Theme } from '../../src/theme/theme';
import { INNER_THEME, OUTER_THEME, OVERRIDE_LIGHT } from './nested-owners';

let dom: ReturnType<typeof installDom>;
let mounted: Mounted | undefined;

beforeAll(() => {
  dom = installDom();
});

afterAll(() => {
  dom.restore();
});

afterEach(() => {
  mounted?.unmount();
  mounted = undefined;
  for (const style of document.querySelectorAll('style')) style.remove();
});

const themeStyles = () => [...document.querySelectorAll('style[data-putnami-theme]')];
const sheetOf = (theme: Parameters<typeof resolveTheme>[0]) =>
  globalStylesheet(resolveTheme(theme, 'light'), resolveTheme(theme, 'dark'));
const defaultSheet = () => globalStylesheet(createTheme('light'), createTheme('dark'));

describe('ThemeProvider in a browser', () => {
  test('writes the global stylesheet into one style element of the head and sets the color mode on <html>', () => {
    mounted = mount(<ThemeProvider colorMode='dark'>content</ThemeProvider>);
    expect(themeStyles()).toHaveLength(1);
    expect(themeStyles()[0]?.textContent).toBe(defaultSheet());
    expect(document.documentElement.dataset['colorMode']).toBe('dark');
    expect(document.documentElement.style.colorScheme).toBe('dark');

    const element = themeStyles()[0];
    rerender(mounted, <ThemeProvider colorMode='light'>content</ThemeProvider>);
    expect(themeStyles()).toEqual([element as Element]);
    expect(document.documentElement.dataset['colorMode']).toBe('light');
  });

  test("keeps the server's style element and rewrites it only when the text differs", () => {
    const server = document.createElement('style');
    server.setAttribute('data-putnami-theme', '');
    server.textContent = defaultSheet();
    document.head.appendChild(server);
    const writes: MutationRecord[] = [];
    const observer = new MutationObserver((records) => writes.push(...records));
    observer.observe(server, { childList: true, characterData: true, subtree: true });

    mounted = mount(<ThemeProvider colorMode='light'>content</ThemeProvider>);
    expect(themeStyles()).toEqual([server]);
    expect(observer.takeRecords().length + writes.length).toBe(0);

    const theme = (base: Theme): Theme => ({ ...base, colors: { ...base.colors, background: '#fefce8' } });
    rerender(
      mounted,
      <ThemeProvider theme={theme} colorMode='light'>
        content
      </ThemeProvider>,
    );
    expect(themeStyles()).toEqual([server]);
    expect(server.textContent).toContain('--color-bg: #fefce8;');
    observer.disconnect();
  });

  test('creates the style element at the end of the head, after the stylesheet links, as the server orders it', () => {
    const link = document.createElement('link');
    link.rel = 'stylesheet';
    link.href = '/ui.css';
    document.head.appendChild(link);
    applyClientStylesheet(document, 'a {}');
    expect(document.head.lastElementChild).toBe(themeStyles()[0] as Element);
    expect(link.nextElementSibling).toBe(themeStyles()[0] as Element);
    expect(themeStyles()[0]?.textContent).toBe('a {}');
    link.remove();
  });

  test("adopts the server's last stylesheet, the one after the root: it moves it to the end of the head and removes any other", () => {
    const head = document.createElement('style');
    head.setAttribute('data-putnami-theme', '');
    head.textContent = 'head {}';
    document.head.appendChild(head);
    const late = head.cloneNode() as HTMLStyleElement;
    late.textContent = 'late {}';
    document.body.append(late);

    mounted = mount(<ThemeProvider colorMode='light'>content</ThemeProvider>);
    expect(themeStyles()).toEqual([late]);
    expect(late.parentNode).toBe(document.head);
    expect(document.head.lastElementChild).toBe(late);
    expect(late.textContent).toBe(defaultSheet());
    expect(head.isConnected).toBe(false);
  });

  test('GlobalStyles delivers the palettes it is given, else those of the provider, else the default ones', () => {
    const light = { ...createTheme('light'), colors: { ...createTheme('light').colors, background: '#000001' } };
    mounted = mount(<GlobalStyles lightTheme={light} />);
    expect(themeStyles()[0]?.textContent).toBe(globalStylesheet(light, createTheme('dark')));
    mounted.unmount();

    mounted = mount(<GlobalStyles />);
    expect(themeStyles()[0]?.textContent).toBe(defaultSheet());
  });
});

describe('nested owners of the stylesheet in a browser', () => {
  specTest(
    'writes the stylesheet of the innermost ThemeProvider or GlobalStyles, as the server render does',
    {
      feature: 'typescript/ui-system',
      requirement: 'mode-reactive-colors',
      check: 'the-innermost-owner-writes-the-stylesheet-in-the-browser',
    },
    () => {
      mounted = mount(
        <ThemeProvider colorMode='light'>
          <GlobalStyles lightTheme={OVERRIDE_LIGHT} />
        </ThemeProvider>,
      );
      expect(themeStyles()).toHaveLength(1);
      expect(themeStyles()[0]?.textContent).toBe(globalStylesheet(OVERRIDE_LIGHT, createTheme('dark')));
      mounted.unmount();

      const nested = (outer: typeof OUTER_THEME, inner?: typeof INNER_THEME) => (
        <ThemeProvider colorMode='light' theme={outer}>
          {inner ? (
            <ThemeProvider colorMode='light' theme={inner}>
              content
            </ThemeProvider>
          ) : (
            'content'
          )}
        </ThemeProvider>
      );
      mounted = mount(nested(OUTER_THEME, INNER_THEME));
      expect(themeStyles()).toHaveLength(1);
      expect(themeStyles()[0]?.textContent).toBe(sheetOf(INNER_THEME));

      // The outer provider renders again with another palette: the inner one still wins.
      const otherOuter = (base: Theme): Theme => ({ ...base, colors: { ...base.colors, background: '#000004' } });
      rerender(mounted, nested(otherOuter, INNER_THEME));
      expect(themeStyles()[0]?.textContent).toBe(sheetOf(INNER_THEME));

      // Without the inner provider, the outer one owns the stylesheet again.
      rerender(mounted, nested(otherOuter));
      expect(themeStyles()).toHaveLength(1);
      expect(themeStyles()[0]?.textContent).toBe(sheetOf(otherOuter));
    },
  );

  test('between owners at the same depth, writes the stylesheet of the last one', () => {
    mounted = mount(
      <>
        <ThemeProvider colorMode='light' theme={OUTER_THEME}>
          first
        </ThemeProvider>
        <ThemeProvider colorMode='light' theme={INNER_THEME}>
          second
        </ThemeProvider>
      </>,
    );
    expect(themeStyles()).toHaveLength(1);
    expect(themeStyles()[0]?.textContent).toBe(sheetOf(INNER_THEME));
  });
});

describe('the color mode of the document in a browser', () => {
  const mode = () => document.documentElement.dataset['colorMode'];
  const scheme = () => document.documentElement.style.colorScheme;
  const modeOf = () => `${mode()}/${scheme()}`;
  let other: Mounted | undefined;

  afterEach(() => {
    other?.unmount();
    other = undefined;
    delete document.documentElement.dataset['colorMode'];
    document.documentElement.style.colorScheme = '';
  });

  specTest(
    'keeps the mode of an explicit provider on <html> against a provider of another root that follows the system, whichever mounts last',
    {
      feature: 'typescript/ui-system',
      requirement: 'mode-reactive-colors',
      check: 'the-document-color-mode-has-one-owner',
    },
    () => {
      // The system prefers light: happy-dom does not match `prefers-color-scheme: dark`.
      expect(window.matchMedia('(prefers-color-scheme: dark)').matches).toBe(false);

      mounted = mount(<ThemeProvider colorMode='dark'>layout</ThemeProvider>);
      other = mount(<ThemeProvider>island</ThemeProvider>);
      expect(modeOf()).toBe('dark/dark');
      other.unmount();
      other = undefined;
      mounted.unmount();
      mounted = undefined;

      other = mount(<ThemeProvider>island</ThemeProvider>);
      expect(modeOf()).toBe('light/light');
      mounted = mount(<ThemeProvider colorMode='dark'>layout</ThemeProvider>);
      expect(modeOf()).toBe('dark/dark');
    },
  );

  test('a theme that pins its mode draws <html> in that mode, whatever the preference', () => {
    // The site's theme gives its dark palette to both modes, and names it dark in both.
    const pinned = (base: Theme): Theme => ({
      ...resolveTheme(undefined, 'dark'),
      colorMode: 'dark',
      spacing: base.spacing,
    });
    expect(window.matchMedia('(prefers-color-scheme: dark)').matches).toBe(false);
    mounted = mount(<ThemeProvider theme={pinned}>island</ThemeProvider>);
    expect(modeOf()).toBe('dark/dark');
  });

  test('a provider that does not own the attribute still resolves its own mode for its context', () => {
    const seen: string[] = [];
    const Probe = () => {
      seen.push(useColorMode().resolvedColorMode);
      return null;
    };
    mounted = mount(<ThemeProvider colorMode='dark'>layout</ThemeProvider>);
    other = mount(
      <ThemeProvider>
        <Probe />
      </ThemeProvider>,
    );
    expect(seen.at(-1)).toBe('light');
    expect(mode()).toBe('dark');
  });

  test('of nested providers, an inner explicit one outranks an outer one that follows the system, and the outer one decides otherwise', () => {
    const nested = (outer: ColorMode | undefined, inner: ColorMode | undefined) => (
      <ThemeProvider colorMode={outer}>
        <ThemeProvider colorMode={inner}>content</ThemeProvider>
      </ThemeProvider>
    );
    mounted = mount(nested(undefined, 'dark'));
    expect(modeOf()).toBe('dark/dark');

    // Both explicit: the outer one decides.
    rerender(mounted, nested('light', 'dark'));
    expect(modeOf()).toBe('light/light');

    // Neither explicit: the outer one decides, which follows the system.
    rerender(mounted, nested(undefined, undefined));
    expect(modeOf()).toBe('light/light');
  });

  test('when the winner unmounts or changes its mode, the next one applies', () => {
    mounted = mount(<ThemeProvider colorMode='dark'>layout</ThemeProvider>);
    other = mount(<ThemeProvider colorMode='light'>island</ThemeProvider>);
    expect(mode()).toBe('dark');

    // The first registered explicit provider at the same depth wins; its mode changes.
    rerender(mounted, <ThemeProvider colorMode='light'>layout</ThemeProvider>);
    expect(modeOf()).toBe('light/light');
    rerender(other, <ThemeProvider colorMode='dark'>island</ThemeProvider>);
    expect(mode()).toBe('light');

    // The winner unmounts: the other explicit provider decides.
    mounted.unmount();
    mounted = undefined;
    expect(modeOf()).toBe('dark/dark');

    // An explicit provider unmounts and leaves one that follows the system.
    mounted = mount(<ThemeProvider>system</ThemeProvider>);
    other.unmount();
    other = undefined;
    expect(modeOf()).toBe('light/light');
  });

  test('a GlobalStyles inside a provider leaves the mode to the provider', () => {
    mounted = mount(
      <ThemeProvider colorMode='dark'>
        <GlobalStyles />
      </ThemeProvider>,
    );
    expect(modeOf()).toBe('dark/dark');
  });
});
