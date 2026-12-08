import { loader } from '@putnami/web';
import { type BlogPostMeta, metaOf } from '../../lib/blog/post';
import { BLOG_POSTS } from '../../lib/blog/posts.server';

export interface BlogIndexData {
  /** Every post, newest first, without its body. */
  posts: BlogPostMeta[];
}

// Runs at build time only: it reads no request data, and the posts are part
// of the build.
export default loader()
  .static()
  .handle(async (): Promise<BlogIndexData> => ({ posts: BLOG_POSTS.map(metaOf) }));
