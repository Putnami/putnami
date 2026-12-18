import { describe, expect, it } from 'bun:test';
import { readFileSync } from 'node:fs';
import { fileExists, joinPath } from '@putnami/utils';
import { specTest } from '@putnami/spectest';
import {
  CARD_SIZE,
  type CardStamp,
  DRAW_CARDS_COMMAND,
  cardAlt,
  cardPath,
  pngSize,
  readCardStamp,
  stampCard,
} from '../src/lib/blog/card';
import { BLOG_POSTS } from '../src/lib/blog/posts.server';
import { CARD_ASSET_FILES, captureProblem, cardHtml, cardStamp } from '../scripts/card-page';

const feature = 'putnami-dev/blog';
const PUBLIC_DIR = joinPath(import.meta.dir, '..', 'public');

/** A 1 by 1 PNG without a stamp: the bytes the stamp tests start from. */
const SAMPLE = Uint8Array.from(
  atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=='),
  (char) => char.charCodeAt(0),
);

const STAMP: CardStamp = {
  title: `42 µs & "boring": what’s left?`,
  author: 'Zoë <Ada>',
  date: '2026-02-03',
  page: '0123456789abcdef',
};

/** The type of each chunk of a PNG, in order. */
function chunkTypes(png: Uint8Array): string[] {
  const view = new DataView(png.buffer, png.byteOffset, png.byteLength);
  const types: string[] = [];
  for (let offset = 8; offset < png.length; offset += 12 + view.getUint32(offset)) {
    types.push(String.fromCharCode(...png.subarray(offset + 4, offset + 8)));
  }
  return types;
}

describe('a post card', () => {
  specTest(
    'stamps a card with what it shows and reads the stamp back',
    { feature, requirement: 'a-post-has-its-own-link-preview', check: 'a-card-carries-the-post-it-shows' },
    () => {
      expect(readCardStamp(SAMPLE)).toBeUndefined();
      const stamped = stampCard(SAMPLE, STAMP);
      expect(readCardStamp(stamped)).toEqual(STAMP);
      // The stamp sits right after the header, a second stamp replaces the first,
      // and the image itself is untouched.
      const restamped = stampCard(stamped, { ...STAMP, title: 'Another title' });
      expect(readCardStamp(restamped)).toEqual({ ...STAMP, title: 'Another title' });
      expect(chunkTypes(restamped)).toEqual(['IHDR', 'tEXt', ...chunkTypes(SAMPLE).slice(1)]);
      expect(pngSize(restamped)).toEqual({ width: 1, height: 1 });

      // The current stamp of a post: its three facts, and a digest that moves with the page.
      const post = BLOG_POSTS[0];
      if (!post) throw new Error('the journal has no post');
      const current = cardStamp(post, PUBLIC_DIR);
      expect(current).toEqual({ title: post.title, author: post.author, date: post.date, page: current.page });
      expect(current.page).toMatch(/^[0-9a-f]{16}$/);
      expect(cardStamp({ ...post, title: `${post.title}!` }, PUBLIC_DIR).page).not.toBe(current.page);

      const html = cardHtml(STAMP, CARD_ASSET_FILES);
      expect(html).toContain('42 µs &amp; &quot;boring&quot;: what’s left?');
      expect(html).toContain('Zoë &lt;Ada&gt; · February 3, 2026');
      expect(html).toContain('/ Journal');
      expect(html).toContain(`width: ${CARD_SIZE.width}px; height: ${CARD_SIZE.height}px`);
      expect(cardAlt(STAMP)).toBe(`Putnami Journal: ${STAMP.title}, by ${STAMP.author}, February 3, 2026`);
    },
  );

  it('draws a card only from a capture of the page at exactly its size', () => {
    const exact = { ...CARD_SIZE, scale: 1 };
    expect(captureProblem(exact, CARD_SIZE)).toBeUndefined();
    expect(captureProblem({ ...CARD_SIZE, scale: 2 }, { width: 2400, height: 1260 })).toBeUndefined();
    // Chrome on Linux sizes its window, frame included, to the card: the viewport is shorter.
    expect(captureProblem({ width: 1200, height: 543, scale: 1 }, { width: 1200, height: 543 })).toBe(
      'the view lays the page out in 1200 by 543, not 1200 by 630',
    );
    expect(captureProblem(exact, { width: 1200, height: 543 })).toBe(
      'the view captured 1200 by 543, not 1200 by 630 at a pixel ratio of 1',
    );
    expect(captureProblem({ ...CARD_SIZE, scale: 2 }, CARD_SIZE)).toBe(
      'the view captured 1200 by 630, not 2400 by 1260 at a pixel ratio of 2',
    );
  });

  it('refuses bytes that are not a whole PNG', () => {
    expect(() => readCardStamp(new TextEncoder().encode('not a png'))).toThrow('not a PNG');
    expect(() => pngSize(SAMPLE.subarray(0, 40))).toThrow('not a PNG');
  });

  specTest(
    'every post has a committed card that shows its current title, author and date',
    { feature, requirement: 'a-post-has-its-own-link-preview', check: 'every-post-has-a-current-card' },
    () => {
      const problems: string[] = [];
      for (const post of BLOG_POSTS) {
        const file = `public${cardPath(post.slug)}`;
        const path = joinPath(PUBLIC_DIR, cardPath(post.slug));
        if (!fileExists(path)) {
          problems.push(`${file} is missing`);
          continue;
        }
        try {
          const png = readFileSync(path);
          const size = pngSize(png);
          if (size.width !== CARD_SIZE.width || size.height !== CARD_SIZE.height) {
            problems.push(`${file} is ${size.width} by ${size.height}, not ${CARD_SIZE.width} by ${CARD_SIZE.height}`);
          }
          const stamp = readCardStamp(png);
          const current = cardStamp(post, PUBLIC_DIR);
          if (JSON.stringify(stamp) !== JSON.stringify(current)) {
            problems.push(`${file} is stamped ${JSON.stringify(stamp)}, not ${JSON.stringify(current)}`);
          }
        } catch (error) {
          problems.push(`${file} is not a card: ${(error as Error).message}`);
        }
      }
      if (problems.length > 0) {
        throw new Error(
          `${problems.join('\n')}\nDraw the cards again with \`${DRAW_CARDS_COMMAND}\` in sites/putnami.dev, then commit them.`,
        );
      }
      expect(problems).toEqual([]);
    },
  );
});
