#!/usr/bin/env bun
/**
 * `cards:draw` — draws the card of every Journal post whose card is missing,
 * not a PNG, not 1200 by 630, or stamped with other facts or another page,
 * into `public/assets/blog/<slug>/card.png`. Commit the cards it writes.
 *
 * Usage, from `sites/putnami.dev`:
 *   bun run cards:draw [--all]
 *
 * `--all` draws every card again. The cards are drawn by `Bun.WebView`, the
 * browser view built into Bun: WebKit on macOS, Chrome elsewhere, which must
 * then be installed. The build does not draw them, so it needs no browser.
 * A card is drawn only from a viewport of exactly 1200 by 630: the script
 * fails rather than write a card cut or stretched to that size.
 */
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { pathToFileURL } from 'node:url';
import { fileExists, joinPath } from '@putnami/utils';
import { CARD_SIZE, cardPath, pngSize, readCardStamp, stampCard } from '../src/lib/blog/card';
import type { BlogPostMeta } from '../src/lib/blog/post';
import { BLOG_POSTS } from '../src/lib/blog/posts.server';
import { CARD_ASSET_FILES, type CardAssets, type CardLayout, captureProblem, cardHtml, cardStamp } from './card-page';

const all = process.argv.includes('--all');
const projectRoot = joinPath(import.meta.dir, '..');
const publicRoot = joinPath(projectRoot, 'public');

// CLI progress goes through stdout directly: the repo lints with noConsole:error.
const report = (message: string) => process.stdout.write(`${message}\n`);

/** Whether the committed card is a PNG that shows the post, from the current page, at the right size. */
function isCurrent(post: BlogPostMeta, file: string): boolean {
  if (!fileExists(file)) return false;
  try {
    const png = readFileSync(file);
    const size = pngSize(png);
    return (
      size.width === CARD_SIZE.width &&
      size.height === CARD_SIZE.height &&
      JSON.stringify(readCardStamp(png)) === JSON.stringify(cardStamp(post, publicRoot))
    );
  } catch {
    // Bytes that are not a card are drawn again.
    return false;
  }
}

const stale = BLOG_POSTS.filter((post) => all || !isCurrent(post, joinPath(publicRoot, cardPath(post.slug))));
if (stale.length === 0) {
  report(`Every card of the ${BLOG_POSTS.length} posts is current.`);
  process.exit(0);
}

const assets = Object.fromEntries(
  Object.entries(CARD_ASSET_FILES).map(([name, file]) => [name, pathToFileURL(joinPath(publicRoot, file)).href]),
) as CardAssets;
const work = mkdtempSync(joinPath(tmpdir(), 'post-cards-'));
let view: Bun.WebView | undefined;
try {
  view = new Bun.WebView({ ...CARD_SIZE, backend: process.platform === 'darwin' ? 'webkit' : 'chrome' });
  // Chrome sizes its window, frame included, from the options, which leaves a
  // shorter viewport: size the viewport itself, once a page is loaded.
  await view.navigate('about:blank');
  await view.resize(CARD_SIZE.width, CARD_SIZE.height);
  for (const post of stale) {
    const page = joinPath(work, `${post.slug}.html`);
    writeFileSync(page, cardHtml(post, assets));
    // biome-ignore lint/performance/noAwaitInLoops: one view draws one card at a time
    await view.navigate(pathToFileURL(page).href);
    // The fonts and the logo load before the capture, or the card shows fallbacks.
    await view.evaluate(
      'Promise.all([document.fonts.ready, ...Array.from(document.images, (image) => image.decode())]).then(() => true)',
    );
    const layout = JSON.parse(
      await view.evaluate('JSON.stringify({ width: innerWidth, height: innerHeight, scale: devicePixelRatio })'),
    ) as CardLayout;
    let png: Uint8Array = await (await view.screenshot()).bytes();
    const problem = captureProblem(layout, pngSize(png));
    if (problem) throw new Error(`No card was drawn for ${post.slug}: ${problem}.`);
    // A high-density screen captures the card at its pixel ratio: scale it back down.
    if (layout.scale !== 1) png = await new Bun.Image(png).resize(CARD_SIZE.width, CARD_SIZE.height).png().bytes();
    mkdirSync(joinPath(publicRoot, 'assets', 'blog', post.slug), { recursive: true });
    writeFileSync(joinPath(publicRoot, cardPath(post.slug)), stampCard(png, cardStamp(post, publicRoot)));
    report(`Drew ${joinPath('public', cardPath(post.slug))}`);
  }
} finally {
  view?.close();
  rmSync(work, { recursive: true, force: true });
}
