import { loader } from '@putnami/web';
import { AUTHORS, type Author } from '../../../lib/blog/journal';
import { type BlogPostMeta, metaOf, otherPosts } from '../../../lib/blog/post';
import { findPost, renderPostBody, visiblePosts } from '../../../lib/blog/posts.server';

export interface BlogPostData extends BlogPostMeta {
  /** The post's body, rendered from its Markdown. */
  html: string;
  /** The post's author, whose bio and LinkedIn close the post. */
  authorProfile: Author;
  /** Up to two other posts, newest first, offered at the end of the post. */
  others: BlogPostMeta[];
}

// Runs at build for every post `paths()` lists, then each time the page renders
// again, every hour. An address that names no post a reader may see yet,
// missing or scheduled, renders on request and answers 404.
export default loader()
  .params({ slug: String })
  .static()
  .handle(async ({ params }): Promise<BlogPostData> => {
    const now = new Date();
    const post = findPost(params.slug, now);
    if (!post) {
      throw new Response('Post not found', { status: 404 });
    }
    // The registry already refused a post whose author has no bio.
    const authorProfile = AUTHORS[post.author] as Author;
    return {
      ...metaOf(post),
      html: await renderPostBody(post),
      authorProfile,
      others: otherPosts(visiblePosts(now), post.slug).map(metaOf),
    };
  });
