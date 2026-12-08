import { Box, MarkdownRenderer } from '@putnami/ui';
import { Link, page, useLoaderData } from '@putnami/web';
import { BlogProse, JournalMasthead } from '../../../components/blog-prose';
import { JournalFeedLink } from '../../../components/journal-feed-link';
import { BASE_URL, PageMeta } from '../../../components/page-meta';
import { PostEnd } from '../../../components/post-end';
import { JOURNAL_NAME, JOURNAL_PATH, postPath } from '../../../lib/blog/journal';
import { formatPostDate } from '../../../lib/blog/post';
import type { BlogPostData } from './loader';

// The slugs come from the server-only registry, which carries every post's
// text. Imported lazily through a variable specifier, like the docs paths, so
// that text never reaches a client bundle.
const POSTS_SERVER_MODULE = '../../../lib/blog/posts.server';
async function postPaths(): Promise<Array<{ slug: string }>> {
  const { BLOG_POSTS } = (await import(POSTS_SERVER_MODULE)) as typeof import('../../../lib/blog/posts.server');
  return BLOG_POSTS.map((post) => ({ slug: post.slug }));
}

/** What search engines and link previews read about the post: a blog posting with its author and day. */
function blogPostingJsonLd(post: BlogPostData) {
  const url = `${BASE_URL}${postPath(post.slug)}`;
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
 * back to the journal. Then the post's title, subtitle, author and day, its
 * body rendered at build time from `blog/<slug>.md`, and its end: up to two
 * other posts, the author's bio and the site's links. The site footer
 * follows. Its text ships in no client bundle.
 */
export default page()
  .static({ paths: postPaths })
  .render(() => {
    const post = useLoaderData<BlogPostData>();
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
            jsonLd={blogPostingJsonLd(post)}
          />
          <BlogProse>
            <h1>{post.title}</h1>
            <p className='lede'>{post.description}</p>
            <p className='byline'>
              <span>{post.author}</span> · <time dateTime={post.date}>{formatPostDate(post.date)}</time>
            </p>
            {/* Sanitized and styled like a docs page; rendered at build time. */}
            <div className='post-body'>
              <MarkdownRenderer html={post.html} />
            </div>
            <PostEnd others={post.others} author={post.authorProfile} />
          </BlogProse>
        </Box>
      </>
    );
  });
