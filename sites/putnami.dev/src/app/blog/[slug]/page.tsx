import { Box, MarkdownRenderer } from '@putnami/ui';
import { Link, page, useLoaderData } from '@putnami/web';
import { BlogProse, JournalMasthead } from '../../../components/blog-prose';
import { JournalFeedLink } from '../../../components/journal-feed-link';
import { BASE_URL, PageMeta } from '../../../components/page-meta';
import { PostEnd } from '../../../components/post-end';
import { CARD_SIZE, cardAlt, cardPath } from '../../../lib/blog/card';
import { JOURNAL_NAME, JOURNAL_PATH, JOURNAL_REVALIDATE_SECONDS, postPath } from '../../../lib/blog/journal';
import { formatPostDate } from '../../../lib/blog/post';
import CopyLinkIsland from './copy-link.island';
import type { BlogPostData } from './loader';

// The slugs of the posts a reader may see at build, from the server-only
// registry, which carries every post's text. A scheduled post is not written
// at build: its address renders on request, and answers 404 until its day.
// Imported lazily through a variable specifier, like the docs paths, so that
// text never reaches a client bundle.
const POSTS_SERVER_MODULE = '../../../lib/blog/posts.server';
async function postPaths(): Promise<Array<{ slug: string }>> {
  const { visiblePosts } = (await import(POSTS_SERVER_MODULE)) as typeof import('../../../lib/blog/posts.server');
  return visiblePosts().map((post) => ({ slug: post.slug }));
}

/** The post's absolute address, which its JSON-LD and its share links carry. */
function postUrl(slug: string): string {
  return `${BASE_URL}${postPath(slug)}`;
}

/** What search engines and link previews read about the post: a blog posting with its author and day. */
function blogPostingJsonLd(post: BlogPostData) {
  const url = postUrl(post.slug);
  return {
    '@context': 'https://schema.org',
    '@type': 'BlogPosting',
    headline: post.title,
    description: post.description,
    datePublished: post.date,
    author: { '@type': 'Person', name: post.author, url: post.authorProfile.linkedin },
    publisher: { '@type': 'Organization', name: 'Putnami', url: BASE_URL },
    isPartOf: { '@type': 'Blog', name: JOURNAL_NAME, url: `${BASE_URL}${JOURNAL_PATH}` },
    url,
    mainEntityOfPage: url,
  };
}

/**
 * One post, in the journal's own layout: no product header, but a masthead
 * back to the journal. Then the post's title, subtitle, author and day, the
 * author's name linking to their LinkedIn, its
 * body rendered at build time from `blog/<slug>.md`, and its end: its share
 * links and Copy link button, up to two other posts, the author's bio and the
 * site's links. The site footer follows. Its link preview shows the post's own
 * card (`lib/blog/card.ts`). Its text ships in no client bundle; only the Copy
 * link button hydrates. Rendered again every hour, so a scheduled post answers
 * 404 until its day.
 */
export default page()
  .static({ paths: postPaths, revalidate: JOURNAL_REVALIDATE_SECONDS })
  .render(() => {
    const post = useLoaderData<BlogPostData>();
    const url = postUrl(post.slug);
    return (
      <>
        <JournalFeedLink />
        <JournalMasthead>
          <Link to={JOURNAL_PATH} className='journal-name'>
            {JOURNAL_NAME}
          </Link>
          <Link to={JOURNAL_PATH} className='journal-all'>
            All articles
          </Link>
        </JournalMasthead>
        <Box as='main'>
          <PageMeta
            title={`${post.title} — ${JOURNAL_NAME}`}
            description={post.description}
            url={postPath(post.slug)}
            type='article'
            image={`${BASE_URL}${cardPath(post.slug)}`}
            imageAlt={cardAlt(post)}
            imageSize={CARD_SIZE}
            publishedTime={post.date}
            jsonLd={blogPostingJsonLd(post)}
          />
          <BlogProse>
            <h1>{post.title}</h1>
            <p className='lede'>{post.description}</p>
            <p className='byline'>
              <a href={post.authorProfile.linkedin} rel='author'>
                {post.author}
              </a>{' '}
              · <time dateTime={post.date}>{formatPostDate(post.date)}</time>
            </p>
            {/* Sanitized and styled like a docs page; rendered at build time. */}
            <div className='post-body'>
              <MarkdownRenderer html={post.html} />
            </div>
            <PostEnd
              share={{ url, title: post.title }}
              copyLink={<CopyLinkIsland url={url} />}
              others={post.others}
              author={post.authorProfile}
            />
          </BlogProse>
        </Box>
      </>
    );
  });
