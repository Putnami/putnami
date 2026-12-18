/**
 * Every post of the blog, read from `blog/` at build time.
 *
 * A post's text is imported into the server build, so a page renders the same
 * at build, in tests and in the container, which ships no `blog/` folder.
 * Server only: the loaders import it, and the post page's static-path callback
 * imports it lazily, so no post text reaches a client bundle.
 *
 * To publish a post, add its Markdown file to `blog/`, then import it and add
 * its entry below. `test/blog.test.ts` fails when the two disagree.
 */
import { useConfig } from '@putnami/runtime';
import { SiteConfig } from '../../config';
import { renderMarkdown } from '../markdown';
import { AUTHORS, WHY_PUTNAMI_EXISTS_SLUG } from './journal';
import { type BlogPost, newestFirst, parsePost, publishedPosts, utcDay } from './post';
import reactSsrOnBun from '../../../blog/react-ssr-on-bun-15000-writes-instead-of-14.md' with { type: 'text' };
import howFastCanAReactFrameworkBe from '../../../blog/how-fast-can-a-react-framework-be.md' with { type: 'text' };
import weReplacedReactRouter from '../../../blog/we-replaced-react-router.md' with { type: 'text' };
import theBoringHalfOfMovingFast from '../../../blog/the-boring-half-of-moving-fast.md' with { type: 'text' };
import whereServerComponentsSpendYourServersCpu from '../../../blog/where-server-components-spend-your-servers-cpu.md' with {
  type: 'text',
};

/** Each post's Markdown, by slug: the file name in `blog/` without `.md`. */
export const POST_SOURCES: Readonly<Record<string, string>> = {
  'how-fast-can-a-react-framework-be': howFastCanAReactFrameworkBe,
  'the-boring-half-of-moving-fast': theBoringHalfOfMovingFast,
  'react-ssr-on-bun-15000-writes-instead-of-14': reactSsrOnBun,
  'where-server-components-spend-your-servers-cpu': whereServerComponentsSpendYourServersCpu,
  'we-replaced-react-router': weReplacedReactRouter,
};

/** Every post, newest first. Parsing throws on a post the site cannot publish whole. */
export const BLOG_POSTS: readonly BlogPost[] = checkJournal(
  newestFirst(Object.entries(POST_SOURCES).map(([slug, source]) => parsePost(slug, source))),
);

/** Throws when a post names an author without a bio, or the genesis post is gone. */
export function checkJournal(posts: BlogPost[]): BlogPost[] {
  for (const post of posts) {
    if (!AUTHORS[post.author]) {
      throw new Error(`blog/${post.slug}.md: author "${post.author}" has no bio in lib/blog/journal.ts`);
    }
  }
  if (!posts.some((post) => post.slug === WHY_PUTNAMI_EXISTS_SLUG)) {
    throw new Error(
      `blog/${WHY_PUTNAMI_EXISTS_SLUG}.md: the journal links it as "Why Putnami exists", so it must stay`,
    );
  }
  return posts;
}

/**
 * The posts a reader sees at `now`, newest first: every post dated today or
 * earlier, in UTC, and the scheduled ones too where `app.showScheduledPosts`
 * is set. The journal's pages and feed read only these.
 */
export function visiblePosts(now: Date = new Date()): BlogPost[] {
  return publishedPosts(BLOG_POSTS, utcDay(now), useConfig(SiteConfig).showScheduledPosts);
}

/** The post at `slug` a reader may see at `now`, or none. */
export function findPost(slug: string, now: Date = new Date()): BlogPost | undefined {
  return visiblePosts(now).find((post) => post.slug === slug);
}

/** The post's body as HTML. Headings get the same anchors as the docs. */
export function renderPostBody(post: BlogPost): Promise<string> {
  return renderMarkdown(post.body);
}
