import { describe, expect } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { specTest } from '@putnami/spectest';
import { PostEnd } from '../src/components/post-end';
import { GITHUB_URL } from '../src/components/site-header';
import type { Author } from '../src/lib/blog/journal';
import { type BlogPostMeta, otherPosts } from '../src/lib/blog/post';
import { copyAddress, type ShareLink, type ShareTarget, shareLinks } from '../src/lib/blog/share';

const feature = 'putnami-dev/blog';

const AUTHOR: Author = { bio: 'Someone writes here.', linkedin: 'https://www.linkedin.com/in/someone/' };

const SHARE: ShareTarget = { url: 'https://putnami.dev/blog/current', title: `Fast & "boring": what's left?` };

/** Stands for the Copy link island, which only a page renders. */
const COPY_LINK = <button type='button'>Copy link</button>;

function post(slug: string, date: string, readingMinutes: number): BlogPostMeta {
  return { slug, title: `Title of ${slug}`, description: `About ${slug}.`, author: 'Someone', date, readingMinutes };
}

/** The end of the post `current`, among `posts`. */
function endOf(current: string, posts: BlogPostMeta[]): string {
  return renderToStaticMarkup(
    <PostEnd share={SHARE} copyLink={COPY_LINK} others={otherPosts(posts, current)} author={AUTHOR} />,
  );
}

/** The share section of a post's end. */
function shareSection(html: string): string {
  const start = html.indexOf('<section class="share"');
  return start < 0 ? '' : html.slice(start, html.indexOf('</section>', start));
}

/** The share links of a post's end, with their address decoded from the markup. */
function shared(html: string): ShareLink[] {
  return [...shareSection(html).matchAll(/<a href="([^"]+)"[^>]*>([^<]+)<\/a>/g)].map((match) => ({
    network: match[2] ?? '',
    href: (match[1] ?? '').replaceAll('&amp;', '&').replaceAll('&#x27;', "'"),
  }));
}

/** The posts the end offers, by the address of their links. */
function offered(html: string): string[] {
  return [...html.matchAll(/<a[^>]*href="\/blog\/([^"#]+)"/g)].map((match) => match[1] ?? '');
}

describe('the end of a post', () => {
  specTest(
    'renders up to two other posts, then the author and the links to the site',
    { feature, requirement: 'a-post-leads-to-more-reading', check: 'post-end-renders-other-posts-bio-and-links' },
    () => {
      const current = post('current', '2026-03-01', 7);
      const many = [
        current,
        post('oldest', '2026-01-01', 3),
        post('newest', '2026-05-01', 12),
        post('middle', '2026-02-01', 5),
      ];

      // Three others: the two newest, newest first, each with its date and reading time.
      const three = endOf('current', many);
      expect(offered(three)).toEqual(['newest', 'middle']);
      expect(three).toContain('More from the journal');
      expect(three).toContain('<a href="/blog/newest">Title of newest</a>');
      expect(three).toContain('<time dateTime="2026-05-01">May 1, 2026</time> · 12 min read');
      expect(three).toContain('<time dateTime="2026-02-01">February 1, 2026</time> · 5 min read');

      // One other: just that one.
      expect(offered(endOf('current', [current, post('oldest', '2026-01-01', 3)]))).toEqual(['oldest']);

      // None: no list and no heading, and the rest of the end stays.
      const none = endOf('current', [current]);
      expect(offered(none)).toEqual([]);
      expect(none).not.toContain('More from the journal');

      for (const html of [three, none]) {
        expect(html).toContain('About the author');
        expect(html).toContain(`<p>${AUTHOR.bio}</p>`);
        expect(html).toContain(`<a href="${AUTHOR.linkedin}" rel="author">LinkedIn</a>`);
        for (const href of ['/', '/docs', GITHUB_URL]) {
          expect({ href, linked: html.includes(`href="${href}"`) }).toEqual({ href, linked: true });
        }
        expect(html.indexOf('About the author')).toBeGreaterThan(html.indexOf('More from the journal'));
      }
    },
  );

  specTest(
    'shares the post on four networks and offers its Copy link button, before the other posts',
    { feature, requirement: 'a-post-can-be-shared', check: 'share-links-carry-the-post-address-and-title' },
    () => {
      // Each network's compose page receives the post's address and title, decoded intact.
      const carried = Object.fromEntries(
        shareLinks(SHARE).map((link) => {
          const address = new URL(link.href);
          return [link.network, { host: address.host, query: Object.fromEntries(address.searchParams) }];
        }),
      );
      expect(carried).toEqual({
        LinkedIn: { host: 'www.linkedin.com', query: { url: SHARE.url } },
        X: { host: 'x.com', query: { text: SHARE.title, url: SHARE.url } },
        Bluesky: { host: 'bsky.app', query: { text: `${SHARE.title} ${SHARE.url}` } },
        'Hacker News': { host: 'news.ycombinator.com', query: { u: SHARE.url, t: SHARE.title } },
      });

      const current = post('current', '2026-03-01', 7);
      for (const html of [endOf('current', [current, post('other', '2026-01-01', 3)]), endOf('current', [current])]) {
        // The end renders every link as written, each in a new tab, then the Copy link button.
        expect(shared(html)).toEqual(shareLinks(SHARE));
        for (const anchor of shareSection(html).match(/<a [^>]*>/g) ?? []) {
          expect(anchor).toContain('target="_blank"');
          expect(anchor).toContain('rel="noopener noreferrer"');
        }
        expect(shareSection(html)).toContain('<li><button type="button">Copy link</button></li>');
        expect(html.indexOf('<section class="share"')).toBe(html.indexOf('<section'));
      }
    },
  );
});

describe('the Copy link button', () => {
  specTest(
    'puts the address on the clipboard, and reports a missing or refusing clipboard as failed',
    { feature, requirement: 'a-post-can-be-shared', check: 'copy-link-reports-whether-the-address-is-copied' },
    async () => {
      const written: string[] = [];
      const working = {
        writeText: (text: string) => {
          written.push(text);
          return Promise.resolve();
        },
      };
      expect(await copyAddress(SHARE.url, working)).toBe('copied');
      expect(written).toEqual([SHARE.url]);

      const refusing = { writeText: () => Promise.reject(new Error('The document is not focused')) };
      expect(await copyAddress(SHARE.url, refusing)).toBe('failed');

      const throwing = {
        writeText: (): Promise<void> => {
          throw new TypeError('writeText is not a function');
        },
      };
      expect(await copyAddress(SHARE.url, throwing)).toBe('failed');

      // Outside a secure context, the browser offers no clipboard.
      expect(await copyAddress(SHARE.url, undefined)).toBe('failed');
    },
  );
});
