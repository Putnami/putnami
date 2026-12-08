import { describe, expect } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { specTest } from '@putnami/spectest';
import { PostEnd } from '../src/components/post-end';
import { GITHUB_URL } from '../src/components/site-header';
import type { Author } from '../src/lib/blog/journal';
import { type BlogPostMeta, otherPosts } from '../src/lib/blog/post';

const feature = 'putnami-dev/blog';

const AUTHOR: Author = { bio: 'Someone writes here.', linkedin: 'https://www.linkedin.com/in/someone/' };

function post(slug: string, date: string, readingMinutes: number): BlogPostMeta {
  return { slug, title: `Title of ${slug}`, description: `About ${slug}.`, author: 'Someone', date, readingMinutes };
}

/** The end of the post `current`, among `posts`. */
function endOf(current: string, posts: BlogPostMeta[]): string {
  return renderToStaticMarkup(<PostEnd others={otherPosts(posts, current)} author={AUTHOR} />);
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
});
