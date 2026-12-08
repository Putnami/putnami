/**
 * A post's card: the 1200 by 630 PNG its link preview shows, committed at
 * `public/assets/blog/<slug>/card.png`. It shows the Putnami logo, the
 * journal's name, and the post's title, author and date.
 *
 * `scripts/post-cards.ts` draws each card from the page of
 * `scripts/card-page.ts` and stamps it, in a PNG `tEXt` chunk, with the facts
 * it shows and a digest of the page and the files it loads. The stamp tells a
 * card that still shows its post from one that an edit of the front matter,
 * the design, a font or the logo left behind: `test/post-card.test.ts` fails
 * on a missing, wrongly sized or stale card.
 */
import { JOURNAL_NAME } from './journal';
import { type BlogPostMeta, formatPostDate } from './post';

const CARD_WIDTH = 1200;
const CARD_HEIGHT = 630;
/** The size link previews expect of a large image, in pixels. */
export const CARD_SIZE = { width: CARD_WIDTH, height: CARD_HEIGHT } as const;

/** The command, run from `sites/putnami.dev`, that draws every stale or missing card. */
export const DRAW_CARDS_COMMAND = 'bun run cards:draw';

/** What a card shows of its post. */
export type CardFacts = Pick<BlogPostMeta, 'title' | 'author' | 'date'>;

/** The facts of a post that its card shows, and nothing else. */
export function cardFacts({ title, author, date }: CardFacts): CardFacts {
  return { title, author, date };
}

/** What a card is stamped with: the facts it shows, and the digest of the page it is drawn from. */
export interface CardStamp extends CardFacts {
  page: string;
}

/** The card's address on the site, `/assets/blog/<slug>/card.png`. */
export function cardPath(slug: string): string {
  return `/assets/blog/${slug}/card.png`;
}

/** The card's text alternative: what the image shows, for a reader who does not see it. */
export function cardAlt(post: CardFacts): string {
  return `${JOURNAL_NAME}: ${post.title}, by ${post.author}, ${formatPostDate(post.date)}`;
}

const PNG_SIGNATURE = [137, 80, 78, 71, 13, 10, 26, 10];
/** The keyword of the `tEXt` chunk that holds a card's facts. */
const STAMP_KEYWORD = 'putnami:card';

interface Chunk {
  type: string;
  data: Uint8Array;
  /** Offset of the chunk's length field, and of the byte after its CRC. */
  start: number;
  end: number;
}

/** The chunks of a PNG, in order. Throws on bytes that are not a whole PNG. */
function pngChunks(png: Uint8Array): Chunk[] {
  if (png.length < PNG_SIGNATURE.length || PNG_SIGNATURE.some((byte, index) => png[index] !== byte)) {
    throw new Error('not a PNG: the signature is missing');
  }
  const view = new DataView(png.buffer, png.byteOffset, png.byteLength);
  const chunks: Chunk[] = [];
  let offset = PNG_SIGNATURE.length;
  while (offset < png.length) {
    if (offset + 12 > png.length) throw new Error('not a PNG: a chunk is cut short');
    const length = view.getUint32(offset);
    const end = offset + 12 + length;
    if (end > png.length) throw new Error('not a PNG: a chunk is cut short');
    const type = String.fromCharCode(...png.subarray(offset + 4, offset + 8));
    chunks.push({ type, data: png.subarray(offset + 8, offset + 8 + length), start: offset, end });
    offset = end;
  }
  if (chunks[0]?.type !== 'IHDR' || chunks.at(-1)?.type !== 'IEND') {
    throw new Error('not a PNG: it does not open with IHDR and close with IEND');
  }
  return chunks;
}

/** A PNG's size in pixels, from its header. */
export function pngSize(png: Uint8Array): { width: number; height: number } {
  const header = pngChunks(png)[0] as Chunk;
  const view = new DataView(header.data.buffer, header.data.byteOffset, header.data.byteLength);
  return { width: view.getUint32(0), height: view.getUint32(4) };
}

function isStamp(chunk: Chunk): boolean {
  return chunk.type === 'tEXt' && latin1(chunk.data.subarray(0, chunk.data.indexOf(0))) === STAMP_KEYWORD;
}

function latin1(bytes: Uint8Array): string {
  return String.fromCharCode(...bytes);
}

/** The stamp of a card, or `undefined` for a PNG without one. */
export function readCardStamp(png: Uint8Array): CardStamp | undefined {
  const chunk = pngChunks(png).find(isStamp);
  if (!chunk) return undefined;
  const text = latin1(chunk.data.subarray(chunk.data.indexOf(0) + 1));
  const { title, author, date, page } = JSON.parse(text) as Partial<CardStamp>;
  if (typeof title !== 'string' || typeof author !== 'string' || typeof date !== 'string' || typeof page !== 'string') {
    throw new Error(`the ${STAMP_KEYWORD} stamp is not a title, an author, a date and a page digest`);
  }
  return { title, author, date, page };
}

/**
 * The same PNG, stamped right after its header; an earlier stamp is
 * replaced. `tEXt` holds Latin-1, so the stamp is JSON with every character
 * past ASCII escaped.
 */
export function stampCard(png: Uint8Array, { title, author, date, page }: CardStamp): Uint8Array {
  const chunks = pngChunks(png);
  const text = JSON.stringify({ title, author, date, page }).replace(
    /[\u007f-\uffff]/g,
    (char) => `\\u${char.charCodeAt(0).toString(16).padStart(4, '0')}`,
  );
  const stamp = encodeChunk(
    'tEXt',
    Uint8Array.from(`${STAMP_KEYWORD}\0${text}`, (char) => char.charCodeAt(0)),
  );
  const parts: Uint8Array[] = [png.subarray(0, PNG_SIGNATURE.length)];
  for (const [index, chunk] of chunks.entries()) {
    if (isStamp(chunk)) continue;
    parts.push(png.subarray(chunk.start, chunk.end));
    if (index === 0) parts.push(stamp);
  }
  const out = new Uint8Array(parts.reduce((total, part) => total + part.length, 0));
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.length;
  }
  return out;
}

function encodeChunk(type: string, data: Uint8Array): Uint8Array {
  const chunk = new Uint8Array(12 + data.length);
  const view = new DataView(chunk.buffer);
  view.setUint32(0, data.length);
  for (let index = 0; index < 4; index++) chunk[4 + index] = type.charCodeAt(index);
  chunk.set(data, 8);
  view.setUint32(8 + data.length, crc32(chunk.subarray(4, 8 + data.length)));
  return chunk;
}

const CRC_TABLE = Uint32Array.from({ length: 256 }, (_, byte) => {
  let crc = byte;
  for (let bit = 0; bit < 8; bit++) crc = crc & 1 ? 0xed_b8_83_20 ^ (crc >>> 1) : crc >>> 1;
  return crc >>> 0;
});

/** The CRC-32 a PNG chunk ends with, over its type and data. */
function crc32(bytes: Uint8Array): number {
  let crc = 0xff_ff_ff_ff;
  for (const byte of bytes) crc = (CRC_TABLE[(crc ^ byte) & 0xff] as number) ^ (crc >>> 8);
  return (crc ^ 0xff_ff_ff_ff) >>> 0;
}
