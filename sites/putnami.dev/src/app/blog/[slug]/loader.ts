import { loader } from '@putnami/web';
import { AUTHORS, type Author } from '../../../lib/blog/journal';
import { type BlogPostMeta, metaOf, otherPosts } from '../../../lib/blog/post';
import { BLOG_POSTS, findPost, renderPostBody } from '../../../lib/blog/posts.server';

export interface BlogPostData extends BlogPostMeta {
  /** The post's body, rendered from its Markdown. */
  html: string;
  /** The post's author, whose bio and LinkedIn close the post. */
  authorProfile: Author;
  /** Up to two other posts, newest first, offered at the end of the post. */
  others: BlogPostMeta[];
}

// Runs at build time for every post `paths()` lists. An address that names
// no post renders live and answers 404.
export default loader()
  .params({ slug: String })
  .static()
  .handle(async ({ params }): Promise<BlogPostData> => {
    const post = findPost(params.slug);
    if (!post) {
      throw new Response('Post not found', { status: 404 });
    }
    // The registry already refused a post whose author has no bio.
    const authorProfile = AUTHORS[post.author] as Author;
    return {
      ...metaOf(post),
      html: await renderPostBody(post),
      authorProfile,
      others: otherPosts(BLOG_POSTS, post.slug).map(metaOf),
    };
  });
