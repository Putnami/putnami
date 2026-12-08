import { FEED_PATH, JOURNAL_NAME, JOURNAL_PATH, JOURNAL_TAGLINE, postPath } from './journal';
import { type BlogPostMeta, newestFirst } from './post';

/** Escapes the five characters XML reserves. */
function escapeXml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&apos;');
}

/** `2026-10-01` → `Thu, 01 Oct 2026 00:00:00 GMT`, the RFC 822 date RSS reads. */
function rfc822(date: string): string {
  return new Date(`${date}T00:00:00Z`).toUTCString();
}

/**
 * The journal's RSS 2.0 feed: every post newest first, each with its title,
 * its address, its day, its author and its description. The feed's own date
 * is the newest post's, so the same posts always give the same bytes.
 */
export function renderFeed(posts: readonly BlogPostMeta[], baseUrl: string): string {
  const items = newestFirst(posts).map((post) => {
    const url = `${baseUrl}${postPath(post.slug)}`;
    return [
      '    <item>',
      `      <title>${escapeXml(post.title)}</title>`,
      `      <link>${escapeXml(url)}</link>`,
      `      <guid isPermaLink="true">${escapeXml(url)}</guid>`,
      `      <pubDate>${rfc822(post.date)}</pubDate>`,
      `      <dc:creator>${escapeXml(post.author)}</dc:creator>`,
      `      <description>${escapeXml(post.description)}</description>`,
      '    </item>',
    ].join('\n');
  });
  const newest = newestFirst(posts)[0];
  return [
    '<?xml version="1.0" encoding="UTF-8"?>',
    '<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom" xmlns:dc="http://purl.org/dc/elements/1.1/">',
    '  <channel>',
    `    <title>${escapeXml(JOURNAL_NAME)}</title>`,
    `    <link>${escapeXml(`${baseUrl}${JOURNAL_PATH}`)}</link>`,
    `    <description>${escapeXml(JOURNAL_TAGLINE)}</description>`,
    '    <language>en</language>',
    `    <atom:link href="${escapeXml(`${baseUrl}${FEED_PATH}`)}" rel="self" type="application/rss+xml"/>`,
    ...(newest ? [`    <lastBuildDate>${rfc822(newest.date)}</lastBuildDate>`] : []),
    ...items,
    '  </channel>',
    '</rss>',
    '',
  ].join('\n');
}
