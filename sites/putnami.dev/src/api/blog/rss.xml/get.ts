import { HttpResponse, endpoint } from '@putnami/application';
import { BASE_URL } from '../../../components/page-meta';
import { renderFeed } from '../../../lib/blog/feed';
import { BLOG_POSTS } from '../../../lib/blog/posts.server';

// Serves /blog/rss.xml, the RSS 2.0 feed of the Putnami Journal: every post
// of `blog/`, newest first. The posts are part of the build, so the feed only
// changes with a release.
export default endpoint(
  async () =>
    new HttpResponse(renderFeed(BLOG_POSTS, BASE_URL), {
      headers: {
        'Content-Type': 'application/rss+xml; charset=utf-8',
        'Cache-Control': 'public, max-age=3600',
      },
    }),
);
