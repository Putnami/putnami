import { afterAll, beforeAll, describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { act, type ReactNode, Suspense } from 'react';
import { hydrateRoot, type Root } from 'react-dom/client';
import { renderToString } from 'react-dom/server';
// The serializer the document of `@putnami/web` writes the extracted styles with, by its source path:
// the package entry does not export it.
// putnami:allow-import white-box: reads the source module, not the package entry
import { asHtml } from '../../../web/src/client/document/tag.utils';
import { createTheme } from '../../src/theme/default';
import { GlobalStyles, globalStylesheet } from '../../src/theme/global-style';
import { resolveTheme, ThemeProvider } from '../../src/theme/provider';
import { readServerStylesheet } from '../../src/theme/stylesheet';
import { installDom } from '../components/dom';
import { setMockDocumentMeta } from '../setup';
import { INNER_THEME, OUTER_THEME, OVERRIDE_LIGHT } from './nested-owners';

// A server render hydrated in the browser, as `@putnami/web` serves a page: the layout renders a
// ThemeProvider, and the page, inside a Suspense boundary, a stylesheet owner of its own. React
// hydrates the boundary in a render of its own, after the shell commits.

const sheetOf = (theme: Parameters<typeof resolveTheme>[0]) =>
  globalStylesheet(resolveTheme(theme, 'light'), resolveTheme(theme, 'dark'));

/** A layout with a ThemeProvider, and its page in a Suspense boundary. */
const layout = (page: ReactNode) => (
  <ThemeProvider colorMode='light' theme={OUTER_THEME}>
    <header>layout</header>
    <Suspense fallback={null}>{page}</Suspense>
  </ThemeProvider>
);

/** A layout without a provider: the page, in a Suspense boundary, then a GlobalStyles of its own. */
const layoutWithGlobalStylesAfter = (page: ReactNode) => (
  <>
    <Suspense fallback={null}>{page}</Suspense>
    <GlobalStyles />
  </>
);

/** A layout without a provider: a GlobalStyles of its own, then the page in a Suspense boundary. */
const layoutWithGlobalStylesBefore = (page: ReactNode) => (
  <>
    <GlobalStyles />
    <Suspense fallback={null}>{page}</Suspense>
  </>
);

const pageWithGlobalStyles = (
  <main>
    <GlobalStyles lightTheme={OVERRIDE_LIGHT} />
    page
  </main>
);

const pageWithProvider = (
  <ThemeProvider colorMode='light' theme={INNER_THEME}>
    <main>page</main>
  </ThemeProvider>
);

interface ServerPage {
  html: string;
  head: string;
}

/** Renders `ui` as the server renders a document: its markup, and the head the extracted styles go in. */
function serverRender(ui: ReactNode): ServerPage {
  const documentMeta: { scripts?: Array<{ children?: unknown }>; styleExtractors?: Array<() => unknown[]> } = {};
  setMockDocumentMeta(documentMeta);
  try {
    const html = renderToString(ui);
    const styles = (documentMeta.styleExtractors ?? []).flatMap((extractor) => extractor());
    return { html, head: styles.map((style) => asHtml('style', style as Record<string, unknown>)).join('') };
  } finally {
    setMockDocumentMeta(null);
  }
}

// Each document is rendered before the DOM is installed: a server render runs without `window`.
const cases = {
  override: {
    ui: layout(pageWithGlobalStyles),
    // GlobalStyles takes the dark palette of the provider it is in.
    winner: globalStylesheet(OVERRIDE_LIGHT, resolveTheme(OUTER_THEME, 'dark')),
  },
  provider: { ui: layout(pageWithProvider), winner: sheetOf(INNER_THEME) },
  tieAfter: {
    ui: layoutWithGlobalStylesAfter(pageWithProvider),
    winner: globalStylesheet(createTheme('light'), createTheme('dark')),
  },
  tieBefore: { ui: layoutWithGlobalStylesBefore(pageWithProvider), winner: sheetOf(INNER_THEME) },
};
const rendered = Object.fromEntries(Object.entries(cases).map(([name, { ui }]) => [name, serverRender(ui)])) as Record<
  keyof typeof cases,
  ServerPage
>;

/** Names a text the theme's style held: the server's, else its background color, else the text, such as an error. */
const against = (winner: string) => (text: string) =>
  text === winner ? 'the server text' : (/--color-bg: ([^;]+);/.exec(text)?.[1] ?? text.slice(0, 200));

let dom: ReturnType<typeof installDom> | undefined;

beforeAll(() => {
  dom = installDom();
});

afterAll(() => {
  dom?.restore();
});

/**
 * Loads `page` into a fresh happy-dom document, hydrates it with `ui`, and returns every text
 * the theme's style elements held, from the server's to the last one written.
 */
function hydrate(page: ServerPage, ui: ReactNode): { texts: string[]; final: string[]; root: Root } {
  dom?.restore();
  dom = installDom();
  document.head.innerHTML = `<link rel="stylesheet" href="/ui.css">${page.head}`;
  const container = document.createElement('div');
  container.innerHTML = page.html;
  document.body.appendChild(container);

  const selector = 'style[data-putnami-theme]';
  const themeStyles = () => [...document.querySelectorAll(selector)];
  const texts = themeStyles().map((style) => style.textContent ?? '');
  // Each write, as it was written: a text node a write put in a theme style, or the data a write
  // gave a text node of one. The element's current text would read the last write only.
  const record = (records: MutationRecord[]) => {
    for (const change of records) {
      const target = change.target as Node;
      if (change.type === 'characterData') {
        if (target.parentElement?.matches(selector)) texts.push(change.target.textContent ?? '');
      } else if ((target as Element).matches?.(selector)) {
        for (const added of change.addedNodes) texts.push(added.textContent ?? '');
      }
    }
  };
  const observer = new MutationObserver(record);
  observer.observe(document.documentElement, { childList: true, characterData: true, subtree: true });

  let root!: Root;
  act(() => {
    root = hydrateRoot(container, ui, { onRecoverableError: (error) => texts.push(`recoverable: ${String(error)}`) });
  });
  // The boundary hydrated: its content is the server's markup, still in place.
  expect(container.innerHTML).toBe(page.html);
  record(observer.takeRecords());
  observer.disconnect();
  return { texts, final: themeStyles().map((style) => style.textContent ?? ''), root };
}

describe('the theme stylesheet on hydration', () => {
  specTest(
    "keeps the server's stylesheet while the page's Suspense boundary hydrates after the layout",
    {
      feature: 'typescript/ui-system',
      requirement: 'mode-reactive-colors',
      check: 'hydration-keeps-the-stylesheet-the-server-wrote',
    },
    () => {
      for (const name of ['override', 'provider'] as const) {
        const { ui, winner } = cases[name];
        const page = rendered[name];
        // The server wrote the innermost owner's stylesheet.
        expect(page.head).toContain('data-putnami-theme-depth="2"');
        const { texts, final, root } = hydrate(page, ui);
        expect(texts.length).toBeGreaterThan(0);
        // Never the layout's stylesheet, not even between the shell's commit and the page's.
        expect(texts.map(against(winner))).toEqual(texts.map(() => 'the server text'));
        expect(final).toEqual([winner]);
        act(() => root.unmount());
      }
    },
  );

  specTest(
    'between owners at the same depth across a Suspense boundary, the browser keeps the one the server wrote',
    {
      feature: 'typescript/ui-system',
      requirement: 'mode-reactive-colors',
      check: 'hydration-breaks-a-tie-at-the-same-depth-as-the-server',
    },
    () => {
      for (const name of ['tieAfter', 'tieBefore'] as const) {
        const { ui, winner } = cases[name];
        const page = rendered[name];
        expect(page.head).toContain('data-putnami-theme-depth="1"');
        const { texts, final, root } = hydrate(page, ui);
        expect(texts.map(against(winner))).toEqual(texts.map(() => 'the server text'));
        expect(final).toEqual([winner]);
        act(() => root.unmount());
      }
    },
  );

  test('adopts nothing from a server style element that names no winner or no depth, and no malformed owner list', () => {
    dom?.restore();
    dom = installDom();
    document.head.innerHTML = '<style data-putnami-theme="">plain {}</style>';
    expect(readServerStylesheet(document)).toBeUndefined();
    document.head.innerHTML = '<style data-putnami-theme="" data-putnami-theme-owner="_R_1_">a {}</style>';
    expect(readServerStylesheet(document)).toBeUndefined();
    document.head.innerHTML =
      '<style data-putnami-theme="" data-putnami-theme-owner="_R_1_" data-putnami-theme-depth="1" data-putnami-theme-owners="not json">a {}</style>';
    expect(readServerStylesheet(document)).toEqual({ owners: [], winner: '_R_1_', depth: 1, text: 'a {}' });
  });

  test('after hydration, an owner that unmounts hands the stylesheet to the next one', () => {
    const { root } = hydrate(rendered.override, cases.override.ui);
    act(() => root.render(layout(<main>another page</main>)));
    expect([...document.querySelectorAll('style[data-putnami-theme]')].map((style) => style.textContent)).toEqual([
      sheetOf(OUTER_THEME),
    ]);
    act(() => root.unmount());
  });
});
