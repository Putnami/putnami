import { Link } from '@putnami/web';
import type { Author } from '../lib/blog/journal';
import { postPath } from '../lib/blog/journal';
import { type BlogPostMeta, formatPostDate, formatReadingTime } from '../lib/blog/post';
import { GITHUB_URL } from './site-header';

export interface PostEndProps {
  /** Up to two other posts, newest first; none leaves the list out. */
  others: readonly BlogPostMeta[];
  /** The post's author, whose bio and LinkedIn close the post. */
  author: Author;
}

/**
 * The end of a post, inside the journal's reading column: up to two other
 * posts, then the author's bio and LinkedIn, then the links to putnami.dev,
 * the docs and GitHub. The site footer follows it.
 */
export function PostEnd({ others, author }: PostEndProps) {
  return (
    <div className='post-end'>
      {others.length > 0 && (
        <section className='more' aria-labelledby='post-end-more'>
          <h2 id='post-end-more'>More from the journal</h2>
          <ul>
            {others.map((other) => (
              <li key={other.slug}>
                <Link to={postPath(other.slug)}>{other.title}</Link>
                <p>
                  <time dateTime={other.date}>{formatPostDate(other.date)}</time> ·{' '}
                  {formatReadingTime(other.readingMinutes)}
                </p>
              </li>
            ))}
          </ul>
        </section>
      )}
      <section className='author' aria-labelledby='post-end-author'>
        <h2 id='post-end-author'>About the author</h2>
        <p>{author.bio}</p>
        <p>
          <a href={author.linkedin} rel='author'>
            LinkedIn
          </a>
        </p>
      </section>
      <nav className='site-links' aria-label='Putnami'>
        <Link to='/'>Putnami.dev</Link>
        <Link to='/docs'>Docs</Link>
        <a href={GITHUB_URL}>GitHub</a>
      </nav>
    </div>
  );
}
