import { Box } from '@putnami/ui';
import { Link, page, useLoaderData } from '@putnami/web';
import { BlogProse } from '../../components/blog-prose';
import { JournalFeedLink } from '../../components/journal-feed-link';
import { PageMeta } from '../../components/page-meta';
import {
  FEED_PATH,
  JOURNAL_NAME,
  JOURNAL_PATH,
  JOURNAL_REVALIDATE_SECONDS,
  JOURNAL_TAGLINE,
  WHY_PUTNAMI_EXISTS_SLUG,
  postPath,
} from '../../lib/blog/journal';
import { formatPostDate, formatReadingTime } from '../../lib/blog/post';
import type { BlogIndexData } from './loader';

/**
 * The Putnami Journal's home: its title and line, a permanent link to why
 * Putnami exists and to the RSS feed, then every post, newest first, with its
 * date, reading time and description. Each post is one Markdown file in
 * `blog/` (see `lib/blog/posts.server.ts`). The journal is in English only,
 * like the docs: `/fr/blog` redirects here. Rendered again every hour, so a
 * scheduled post is listed from its day on.
 */
export default page()
  .static({ revalidate: JOURNAL_REVALIDATE_SECONDS })
  .render(() => {
    const { posts } = useLoaderData<BlogIndexData>();
    return (
      <Box as='main'>
        <PageMeta title={JOURNAL_NAME} description={JOURNAL_TAGLINE} url={JOURNAL_PATH} />
        <JournalFeedLink />
        <BlogProse>
          <h1>{JOURNAL_NAME}</h1>
          <p className='lede'>{JOURNAL_TAGLINE}</p>
          <p className='journal-links'>
            <Link to={postPath(WHY_PUTNAMI_EXISTS_SLUG)}>Why Putnami exists</Link>
            <a href={FEED_PATH}>RSS</a>
          </p>
          <ol className='posts'>
            {posts.map((post) => (
              <li key={post.slug}>
                <p className='meta'>
                  <time dateTime={post.date}>{formatPostDate(post.date)}</time> ·{' '}
                  {formatReadingTime(post.readingMinutes)}
                </p>
                <h2>
                  <Link to={postPath(post.slug)}>{post.title}</Link>
                </h2>
                <p>{post.description}</p>
              </li>
            ))}
          </ol>
        </BlogProse>
      </Box>
    );
  });
