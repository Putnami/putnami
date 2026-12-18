/**
 * The Putnami Journal: the name, the line and the addresses of the blog, and
 * the authors its posts may name. Client-safe: it holds no post text.
 */
import { POST_SLUG } from './post';

export const JOURNAL_NAME = 'Putnami Journal';

/** The journal's subtitle, on its home and in its feed. */
export const JOURNAL_TAGLINE = 'Notes on engineering, AI agents, and building Putnami.';

export const JOURNAL_PATH = '/blog';

/** The RSS 2.0 feed of every post, served by `api/blog/rss.xml`. */
export const FEED_PATH = '/blog/rss.xml';

/**
 * How often the server renders a journal page again, in seconds: every hour.
 * A post scheduled for a day appears on /blog and at its address at most this
 * long after that day starts, in UTC.
 */
export const JOURNAL_REVALIDATE_SECONDS = 60 * 60;

/** The genesis post, which the journal home keeps linked as "Why Putnami exists". */
export const WHY_PUTNAMI_EXISTS_SLUG = 'the-boring-half-of-moving-fast';

/** The address of a post. */
export function postPath(slug: string): string {
  return `${JOURNAL_PATH}/${slug}`;
}

/** True for the address of a post, which reads in the journal's own layout. */
export function isPostPath(path: string): boolean {
  const prefix = `${JOURNAL_PATH}/`;
  if (!path.startsWith(prefix)) return false;
  const slug = path.slice(prefix.length).replace(/\/$/, '');
  return POST_SLUG.test(slug);
}

export interface Author {
  /** One or two sentences, in the third person. */
  bio: string;
  linkedin: string;
}

/**
 * Every author a post may name in its front matter, by that name. A post by
 * anyone else fails the build: each post ends with its author's bio.
 */
export const AUTHORS: Readonly<Record<string, Author>> = {
  'Fabien Dumay': {
    bio: 'Fabien Dumay founded Putnami after working on a codebase shared by thousands of engineers, and on a team small enough to fit around a table that served tens of millions of users.',
    linkedin: 'https://www.linkedin.com/in/fabiendumay/',
  },
};
