import { Link } from '@putnami/web';
import type { ReactNode } from 'react';
import type { Author } from '../lib/blog/journal';
import { postPath } from '../lib/blog/journal';
import { type BlogPostMeta, formatPostDate, formatReadingTime } from '../lib/blog/post';
import { type ShareTarget, shareLinks } from '../lib/blog/share';
import { GITHUB_URL } from './site-header';

export interface PostEndProps {
  /** The post's address and title, which its share links carry. */
  share: ShareTarget;
  /** The button that copies the post's address: an island the page renders. */
  copyLink: ReactNode;
  /** Up to two other posts, newest first; none leaves the list out. */
  others: readonly BlogPostMeta[];
  /** The post's author, whose bio and LinkedIn close the post. */
  author: Author;
}

/**
 * The end of a post, inside the journal's reading column: its share links
 * and Copy link button, then up to two other posts, then the author's bio and
 * LinkedIn, then the links to putnami.dev, the docs and GitHub. The site
 * footer follows it. A share link opens its network's compose page in a new
 * tab, so the post stays open.
 */
export function PostEnd({ share, copyLink, others, author }: PostEndProps) {
  return (
    <div className='post-end'>
      <section className='share' aria-labelledby='post-end-share'>
        <h2 id='post-end-share'>Share</h2>
        <ul>
          {shareLinks(share).map((link) => (
            <li key={link.network}>
              <a href={link.href} target='_blank' rel='noopener noreferrer'>
                {link.network}
              </a>
            </li>
          ))}
          <li>{copyLink}</li>
        </ul>
      </section>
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
