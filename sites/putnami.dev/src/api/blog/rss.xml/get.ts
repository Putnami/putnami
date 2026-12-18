import { HttpResponse, endpoint } from '@putnami/application';
import { BASE_URL } from '../../../components/page-meta';
import { renderFeed } from '../../../lib/blog/feed';
import { visiblePosts } from '../../../lib/blog/posts.server';

// Serves /blog/rss.xml, the RSS 2.0 feed of the Putnami Journal: every post
// of `blog/` a reader may see now, newest first. A scheduled post enters the
// feed on its day; readers and caches keep the feed an hour.
export default endpoint(
  async () =>
    new HttpResponse(renderFeed(visiblePosts(), BASE_URL), {
      headers: {
        'Content-Type': 'application/rss+xml; charset=utf-8',
        'Cache-Control': 'public, max-age=3600',
      },
    }),
);
