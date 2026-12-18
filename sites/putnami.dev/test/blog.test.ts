import { describe, expect, it } from 'bun:test';
import { readdirSync } from 'node:fs';
import { joinPath } from '@putnami/utils';
import { specTest } from '@putnami/spectest';
import { renderFeed } from '../src/lib/blog/feed';
import { AUTHORS, isPostPath, postPath, WHY_PUTNAMI_EXISTS_SLUG } from '../src/lib/blog/journal';
import { renderMarkdown } from '../src/lib/markdown';
import { MERMAID_DIAGRAM_CLASS } from '../src/lib/markdown-classes';
import {
  type BlogPostMeta,
  formatPostDate,
  formatReadingTime,
  newestFirst,
  otherPosts,
  parsePost,
  publishedPosts,
  readingMinutes,
  utcDay,
} from '../src/lib/blog/post';
import { BLOG_POSTS, checkJournal, POST_SOURCES } from '../src/lib/blog/posts.server';

const feature = 'putnami-dev/blog';
const BLOG_DIR = joinPath(import.meta.dir, '..', 'blog');

/** A post's metadata for the ordering and feed tests. */
function meta(slug: string, date: string): BlogPostMeta {
  return { slug, title: slug.toUpperCase(), description: `About ${slug}.`, author: 'A', date, readingMinutes: 1 };
}

const VALID = `---
title: A title
description: One sentence.
author: Someone
date: 2026-12-08
---

The body.
`;

describe('blog posts', () => {
  it('registers every Markdown file of blog/ and nothing else', () => {
    const files = readdirSync(BLOG_DIR)
      .filter((name) => name.endsWith('.md'))
      .map((name) => name.slice(0, -'.md'.length))
      .sort();
    expect(files.length).toBeGreaterThan(0);
    expect(Object.keys(POST_SOURCES).sort()).toEqual(files);
    expect(BLOG_POSTS.map((post) => post.slug).sort()).toEqual(files);
  });

  it('orders the posts newest first, and same-day posts by slug', () => {
    const posts = [meta('b', '2026-01-01'), meta('c', '2026-03-01'), meta('a', '2026-01-01')];
    expect(newestFirst(posts).map((post) => post.slug)).toEqual(['c', 'a', 'b']);
    expect(BLOG_POSTS).toEqual(newestFirst(BLOG_POSTS));
  });

  it('reads the four keys, quoted or not, and keeps the body', () => {
    const post = parsePost('a-post', VALID.replace('title: A title', 'title: "A title: with a colon"'));
    expect(post).toEqual({
      slug: 'a-post',
      title: 'A title: with a colon',
      description: 'One sentence.',
      author: 'Someone',
      date: '2026-12-08',
      readingMinutes: 1,
      body: 'The body.',
    });
  });

  it('counts reading time in whole minutes at 230 words a minute, never below one', () => {
    expect(readingMinutes('A few words.')).toBe(1);
    expect(readingMinutes(Array.from({ length: 690 }, () => 'word').join(' '))).toBe(3);
    // Link targets and Markdown marks are not words.
    expect(readingMinutes('## Title\n\n- [a link](/docs/a/very/long/path) and **bold**')).toBe(1);
    expect(readingMinutes(`[x](${'/y'.repeat(2000)})`)).toBe(1);
    expect(formatReadingTime(9)).toBe('9 min read');
    for (const post of BLOG_POSTS) {
      expect(post.readingMinutes).toBe(readingMinutes(post.body));
    }
  });

  it('knows a post address from the journal and its feed', () => {
    expect(isPostPath('/blog/the-boring-half-of-moving-fast')).toBe(true);
    expect(isPostPath('/blog')).toBe(false);
    expect(isPostPath('/blog/rss.xml')).toBe(false);
    expect(isPostPath('/docs/getting-started')).toBe(false);
    // Every post's own address, from the one slug pattern the parser enforces.
    for (const post of BLOG_POSTS) {
      expect(isPostPath(postPath(post.slug))).toBe(true);
    }
  });

  it('marks a diagram with the class the journal widens', async () => {
    const html = await renderMarkdown('```mermaid\ngraph TD; A-->B\n```');
    expect(html).toContain(`<div class="${MERMAID_DIAGRAM_CLASS}">`);
  });

  it('refuses a post by an author without a bio, and the loss of the genesis post', () => {
    const post = parsePost(WHY_PUTNAMI_EXISTS_SLUG, VALID.replace('author: Someone', 'author: Fabien Dumay'));
    expect(checkJournal([post])).toEqual([post]);
    expect(() => checkJournal([{ ...post, author: 'Someone' }])).toThrow('author "Someone" has no bio');
    expect(() => checkJournal([{ ...post, slug: 'another-post' }])).toThrow('"Why Putnami exists", so it must stay');
    for (const shipped of BLOG_POSTS) {
      expect(AUTHORS[shipped.author]?.bio).toBeTruthy();
      expect(AUTHORS[shipped.author]?.linkedin).toStartWith('https://www.linkedin.com/in/');
    }
  });

  specTest(
    'offers up to two other posts, newest first, never the current one',
    { feature, requirement: 'a-post-leads-to-more-reading', check: 'other-posts-exclude-the-current-one' },
    () => {
      const posts = [
        meta('first', '2026-01-01'),
        meta('second', '2026-02-01'),
        meta('third', '2026-03-01'),
        meta('fourth', '2026-04-01'),
      ];
      const slugs = (list: BlogPostMeta[]) => list.map((post) => post.slug);
      expect(slugs(otherPosts(posts, 'fourth'))).toEqual(['third', 'second']);
      expect(slugs(otherPosts(posts, 'second'))).toEqual(['fourth', 'third']);
      expect(slugs(otherPosts(posts.slice(0, 2), 'first'))).toEqual(['second']);
      expect(slugs(otherPosts(posts.slice(0, 1), 'first'))).toEqual([]);
      expect(slugs(otherPosts([], 'first'))).toEqual([]);
    },
  );

  specTest(
    'renders an RSS 2.0 feed, newest first, with every value escaped',
    { feature, requirement: 'the-journal-has-a-feed', check: 'feed-orders-and-escapes-every-post' },
    () => {
      const feed = renderFeed(
        [
          { ...meta('older', '2026-01-02'), title: 'Rules & "checks"', description: 'A <b> tag' },
          meta('newer', '2026-03-04'),
        ],
        'https://putnami.dev',
      );
      expect(feed).toStartWith('<?xml version="1.0" encoding="UTF-8"?>\n<rss version="2.0"');
      expect(feed).toContain('<title>Putnami Journal</title>');
      expect(feed).toContain('<link>https://putnami.dev/blog</link>');
      expect(feed).toContain(
        '<atom:link href="https://putnami.dev/blog/rss.xml" rel="self" type="application/rss+xml"/>',
      );
      expect(feed).toContain('<lastBuildDate>Wed, 04 Mar 2026 00:00:00 GMT</lastBuildDate>');
      const links = [...feed.matchAll(/<item>[\s\S]*?<link>([^<]+)<\/link>/g)].map((match) => match[1]);
      expect(links).toEqual(['https://putnami.dev/blog/newer', 'https://putnami.dev/blog/older']);
      expect(feed).toContain('<title>Rules &amp; &quot;checks&quot;</title>');
      expect(feed).toContain('<description>A &lt;b&gt; tag</description>');
      expect(feed).toContain('<pubDate>Fri, 02 Jan 2026 00:00:00 GMT</pubDate>');
      expect(feed).toContain('<dc:creator>A</dc:creator>');
      expect(renderFeed([], 'https://putnami.dev')).not.toContain('<item>');
    },
  );

  it('writes the publication day in English', () => {
    expect(formatPostDate('2026-12-08')).toBe('December 8, 2026');
    expect(formatPostDate('2014-04-29')).toBe('April 29, 2014');
  });

  specTest(
    'refuses a post the site cannot publish whole',
    { feature, requirement: 'every-post-file-is-published', check: 'incomplete-front-matter-fails' },
    () => {
      for (const key of ['title', 'description', 'author', 'date']) {
        const missing = VALID.replace(new RegExp(`^${key}: .*\\n`, 'm'), '');
        expect(() => parsePost('a-post', missing)).toThrow(`blog/a-post.md: front matter has no ${key}`);
        const empty = VALID.replace(new RegExp(`^${key}: .*$`, 'm'), `${key}:`);
        expect(() => parsePost('a-post', empty)).toThrow(`blog/a-post.md: front matter has no ${key}`);
      }
      expect(() => parsePost('a-post', VALID.replace('date: 2026-12-08', 'date: 2026-02-30'))).toThrow(
        'is not a day written YYYY-MM-DD',
      );
      expect(() => parsePost('a-post', VALID.replace('date: 2026-12-08', 'date: 8 December 2026'))).toThrow(
        'is not a day written YYYY-MM-DD',
      );
      expect(() => parsePost('a-post', VALID.replace('author: Someone', 'author: Someone\nauthors: Else'))).toThrow(
        'unknown front matter key "authors"',
      );
      expect(() => parsePost('a-post', VALID.replace('author: Someone', 'author: Someone\nauthor: Else'))).toThrow(
        'front matter key "author" appears twice',
      );
      expect(() => parsePost('a-post', VALID.replace('author: Someone', 'author'))).toThrow(
        'front matter line "author" is not key: value',
      );
      expect(() => parsePost('a-post', VALID.replace(/^---\n/, ''))).toThrow('opens with a front matter');
      expect(() => parsePost('a-post', VALID.replace('The body.', ''))).toThrow('the post has no body');
      expect(() => parsePost('A Post', VALID)).toThrow('lowercase words joined by hyphens');

      // Every post the site ships parses: a broken one would have thrown when
      // the registry was imported above.
      expect(BLOG_POSTS.length).toBe(Object.keys(POST_SOURCES).length);
    },
  );
});

describe('scheduled posts', () => {
  const posts = [meta('past', '2026-12-17'), meta('today', '2026-12-18'), meta('next', '2026-12-19')];

  specTest(
    'hides a post dated after today until its day',
    { feature, requirement: 'a-post-waits-for-its-day', check: 'scheduled-posts-wait-for-their-day' },
    () => {
      expect(publishedPosts(posts, '2026-12-18').map((post) => post.slug)).toEqual(['past', 'today']);
      expect(publishedPosts(posts, '2026-12-19').map((post) => post.slug)).toEqual(['past', 'today', 'next']);
      // The day is the UTC one: 23:30 in UTC is still the 18th.
      expect(utcDay(new Date('2026-12-18T23:30:00Z'))).toBe('2026-12-18');
      expect(utcDay(new Date('2026-12-19T00:00:00Z'))).toBe('2026-12-19');
    },
  );

  specTest(
    'shows the scheduled posts to a deployment that previews them',
    { feature, requirement: 'a-post-waits-for-its-day', check: 'a-preview-shows-scheduled-posts' },
    () => {
      expect(publishedPosts(posts, '2026-12-18', true).map((post) => post.slug)).toEqual(['past', 'today', 'next']);
    },
  );
});
