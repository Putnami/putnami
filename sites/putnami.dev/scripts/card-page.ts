/**
 * The page a Journal post's card is drawn from, by `scripts/post-cards.ts`.
 * It is an image, not a page of the site: the site serves the PNG drawn from it.
 */
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { joinPath } from '@putnami/utils';
import { CARD_SIZE, type CardFacts, type CardStamp, cardFacts } from '../src/lib/blog/card';
import { formatPostDate } from '../src/lib/blog/post';

/** The files a card page loads, under the site's `public` folder: the site's fonts and its white logo. */
export const CARD_ASSET_FILES = {
  inter: 'fonts/inter-latin.woff2',
  interExt: 'fonts/inter-latin-ext.woff2',
  mono: 'fonts/jetbrains-mono-regular.woff2',
  logo: 'assets/putnami-logo-white.svg',
} as const;

/** The address the page loads each file from. */
export type CardAssets = Record<keyof typeof CARD_ASSET_FILES, string>;

// The two halves of Inter, split as the site's layout splits them.
const INTER_LATIN =
  'U+0000-00FF, U+0131, U+0152-0153, U+02BB-02BC, U+02C6, U+02DA, U+02DC, U+0304, U+0308, U+0329, U+2000-206F, U+20AC, U+2122, U+2191, U+2193, U+2212, U+2215, U+FEFF, U+FFFD';
const INTER_LATIN_EXT =
  'U+0100-02BA, U+02BD-02C5, U+02C7-02CC, U+02CE-02D7, U+02DD-02FF, U+0304, U+0308, U+0329, U+1D00-1DBF, U+1E00-1E9F, U+1EF2-1EFF, U+2020, U+20A0-20AB, U+20AD-20C0, U+2113, U+2C60-2C7F, U+A720-A7FF';

const HTML_ESCAPES: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };

function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (char) => HTML_ESCAPES[char] ?? char);
}

/**
 * The page a card is drawn from: exactly {@link CARD_SIZE}, dark, in the
 * site's fonts. A title longer than four lines is cut with an ellipsis.
 */
export function cardHtml(post: CardFacts, assets: CardAssets): string {
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<style>
@font-face { font-family: Inter; font-weight: 100 900; src: url("${escapeHtml(assets.interExt)}") format("woff2"); unicode-range: ${INTER_LATIN_EXT}; }
@font-face { font-family: Inter; font-weight: 100 900; src: url("${escapeHtml(assets.inter)}") format("woff2"); unicode-range: ${INTER_LATIN}; }
@font-face { font-family: JetBrains Mono; src: url("${escapeHtml(assets.mono)}") format("woff2"); }
html, body { margin: 0; width: ${CARD_SIZE.width}px; height: ${CARD_SIZE.height}px; overflow: hidden; background: #0b0b0b; }
.card { box-sizing: border-box; width: 100%; height: 100%; padding: 72px 80px; display: flex; flex-direction: column; justify-content: space-between; color: #f5f5f5; font-family: Inter, sans-serif; }
.top, .foot { font-family: "JetBrains Mono", monospace; color: #a3a3a3; }
.top { display: flex; align-items: center; gap: 22px; font-size: 30px; }
.top img { height: 46px; }
h1 { margin: 0; padding-bottom: 0.15em; max-width: 1000px; font-size: 68px; line-height: 1.1; font-weight: 650; letter-spacing: -0.02em; display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 4; overflow: hidden; }
.foot { display: flex; justify-content: space-between; font-size: 30px; }
</style>
</head>
<body>
<div class="card">
<div class="top"><img src="${escapeHtml(assets.logo)}" alt="Putnami"><span>/ Journal</span></div>
<h1>${escapeHtml(post.title)}</h1>
<div class="foot"><span>${escapeHtml(post.author)} · ${escapeHtml(formatPostDate(post.date))}</span><span>putnami.dev/blog</span></div>
</div>
</body>
</html>
`;
}

/**
 * The stamp of a post's current card: the facts it shows, and a digest of its
 * page and of every file the page loads. A change to the design, a font or
 * the logo makes every card stale.
 */
export function cardStamp(post: CardFacts, publicRoot: string): CardStamp {
  const digest = createHash('sha256').update(cardHtml(post, CARD_ASSET_FILES));
  for (const file of Object.values(CARD_ASSET_FILES)) digest.update(readFileSync(joinPath(publicRoot, file)));
  return { ...cardFacts(post), page: digest.digest('hex').slice(0, 16) };
}

/** How the browser view laid a card page out: its viewport in CSS pixels, and its pixel ratio. */
export interface CardLayout {
  width: number;
  height: number;
  scale: number;
}

/**
 * Why a capture cannot become a card, or `undefined` when it can. The view
 * must lay the page out in exactly {@link CARD_SIZE}, and capture it at that
 * size times its pixel ratio, which is then scaled back down: any other
 * capture would be a card cut or stretched to size.
 */
export function captureProblem(layout: CardLayout, capture: { width: number; height: number }): string | undefined {
  const { width, height } = CARD_SIZE;
  if (layout.width !== width || layout.height !== height) {
    return `the view lays the page out in ${layout.width} by ${layout.height}, not ${width} by ${height}`;
  }
  if (capture.width !== width * layout.scale || capture.height !== height * layout.scale) {
    return `the view captured ${capture.width} by ${capture.height}, not ${width * layout.scale} by ${height * layout.scale} at a pixel ratio of ${layout.scale}`;
  }
  return undefined;
}
