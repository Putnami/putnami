import { loader } from '@putnami/web';
import { type BlogPostMeta, metaOf } from '../../lib/blog/post';
import { visiblePosts } from '../../lib/blog/posts.server';

export interface BlogIndexData {
  /** Every post a reader may see now, newest first, without its body. */
  posts: BlogPostMeta[];
}

// Runs at build, then each time the page renders again, every hour, so a
// scheduled post is listed from its day on. It reads no request data.
export default loader()
  .static()
  .handle(async (): Promise<BlogIndexData> => ({ posts: visiblePosts().map(metaOf) }));
