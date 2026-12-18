/**
 * A blog post: one Markdown file in the site's `blog/` folder, whose name
 * without `.md` is the post's slug. The file opens with a front matter that
 * holds exactly these four keys, one `key: value` per line:
 *
 * ```md
 * ---
 * title: The boring half of moving fast
 * description: Why I am building Putnami, twelve years after writing its first line of code.
 * author: Fabien Dumay
 * date: 2026-10-01
 * ---
 * ```
 *
 * A missing key, an empty value, an unknown key or a date that is not a real
 * `YYYY-MM-DD` day throws, naming the file: the build reads every post, so a
 * post the site cannot render whole fails the build instead of a page.
 */

export interface BlogPostMeta {
  /** The file name without `.md`, and the last segment of `/blog/<slug>`. */
  slug: string;
  title: string;
  /** One sentence: the post's lede, and its description for search engines and link previews. */
  description: string;
  author: string;
  /** The publication day, `YYYY-MM-DD`. */
  date: string;
  /** Whole minutes a reader needs for the body, at least 1. */
  readingMinutes: number;
}

export interface BlogPost extends BlogPostMeta {
  /** The Markdown after the front matter. */
  body: string;
}

const FRONT_MATTER_KEYS = ['title', 'description', 'author', 'date'] as const;
type FrontMatterKey = (typeof FRONT_MATTER_KEYS)[number];

/** A post's slug: lowercase words joined by hyphens. */
export const POST_SLUG = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const DAY = /^(\d{4})-(\d{2})-(\d{2})$/;

function isFrontMatterKey(key: string): key is FrontMatterKey {
  return (FRONT_MATTER_KEYS as readonly string[]).includes(key);
}

/** Removes one pair of matching quotes around a value, as YAML would. */
function unquote(value: string): string {
  const quoted = /^(["'])(.*)\1$/.exec(value);
  return quoted ? (quoted[2] ?? '') : value;
}

function isRealDay(date: string): boolean {
  const match = DAY.exec(date);
  if (!match) return false;
  const [year, month, day] = [Number(match[1]), Number(match[2]), Number(match[3])];
  const parsed = new Date(Date.UTC(year, month - 1, day));
  return parsed.getUTCFullYear() === year && parsed.getUTCMonth() === month - 1 && parsed.getUTCDate() === day;
}

/** Parses the file `blog/<slug>.md`; throws on anything the site cannot publish whole. */
export function parsePost(slug: string, source: string): BlogPost {
  const file = `blog/${slug}.md`;
  if (!POST_SLUG.test(slug)) {
    throw new Error(`${file}: a post's file name is lowercase words joined by hyphens`);
  }

  const match = /^---\r?\n([\s\S]*?)\r?\n---\r?\n([\s\S]*)$/.exec(source);
  if (!match) {
    throw new Error(`${file}: a post opens with a front matter between two --- lines`);
  }
  const [, frontMatter = '', body = ''] = match;

  const values: Partial<Record<FrontMatterKey, string>> = {};
  for (const line of frontMatter.split(/\r?\n/)) {
    if (line.trim() === '') continue;
    const separator = line.indexOf(':');
    if (separator < 0) {
      throw new Error(`${file}: front matter line "${line.trim()}" is not key: value`);
    }
    const key = line.slice(0, separator).trim();
    if (!isFrontMatterKey(key)) {
      throw new Error(`${file}: unknown front matter key "${key}"; a post has ${FRONT_MATTER_KEYS.join(', ')}`);
    }
    if (values[key] !== undefined) {
      throw new Error(`${file}: front matter key "${key}" appears twice`);
    }
    values[key] = unquote(line.slice(separator + 1).trim());
  }

  for (const key of FRONT_MATTER_KEYS) {
    if (!values[key]) {
      throw new Error(`${file}: front matter has no ${key}`);
    }
  }
  const date = values.date as string;
  if (!isRealDay(date)) {
    throw new Error(`${file}: date "${date}" is not a day written YYYY-MM-DD`);
  }
  if (body.trim() === '') {
    throw new Error(`${file}: the post has no body`);
  }

  return {
    slug,
    title: values.title as string,
    description: values.description as string,
    author: values.author as string,
    date,
    readingMinutes: readingMinutes(body),
    body: body.trim(),
  };
}

/** The pace the journal assumes, in words a minute. */
const WORDS_PER_MINUTE = 230;

/**
 * Whole minutes to read a Markdown body, at least 1: its words, without link
 * targets and Markdown marks, at the journal's pace.
 */
export function readingMinutes(markdown: string): number {
  const text = markdown
    .replace(/\]\([^)]*\)/g, ']')
    .replace(/<[^>]+>/g, ' ')
    .replace(/[#*_`>[\]|]+/g, ' ');
  const words = text.split(/\s+/).filter((word) => /[\p{L}\p{N}]/u.test(word)).length;
  return Math.max(1, Math.round(words / WORDS_PER_MINUTE));
}

/** `9` → `9 min read`. */
export function formatReadingTime(minutes: number): string {
  return `${minutes} min read`;
}

/**
 * The posts a post offers at its end: up to `limit` others, newest first,
 * never the post itself. Fewer posts give a shorter list, possibly empty.
 */
export function otherPosts<T extends BlogPostMeta>(posts: readonly T[], slug: string, limit = 2): T[] {
  return newestFirst(posts)
    .filter((post) => post.slug !== slug)
    .slice(0, limit);
}

/** The UTC day of `now`, written `YYYY-MM-DD` like a post's date. */
export function utcDay(now: Date): string {
  return now.toISOString().slice(0, 10);
}

/**
 * The posts a reader may see on `today`, a UTC day written `YYYY-MM-DD`: those
 * dated `today` or earlier. A post dated later is scheduled: it is not listed,
 * not in the feed and its address answers 404 until its day, unless
 * `showScheduled` is set, as a deployment that previews what comes next does.
 */
export function publishedPosts<T extends BlogPostMeta>(posts: readonly T[], today: string, showScheduled = false): T[] {
  return showScheduled ? [...posts] : posts.filter((post) => post.date <= today);
}

/** Newest first; posts of the same day in slug order, so the list never depends on input order. */
export function newestFirst<T extends BlogPostMeta>(posts: readonly T[]): T[] {
  return [...posts].sort((a, b) => (a.date === b.date ? a.slug.localeCompare(b.slug) : a.date < b.date ? 1 : -1));
}

const MONTHS = [
  'January',
  'February',
  'March',
  'April',
  'May',
  'June',
  'July',
  'August',
  'September',
  'October',
  'November',
  'December',
] as const;

/** `2026-12-08` → `December 8, 2026`. The blog is English only, so the format is fixed. */
export function formatPostDate(date: string): string {
  const match = DAY.exec(date);
  if (!match) return date;
  return `${MONTHS[Number(match[2]) - 1]} ${Number(match[3])}, ${match[1]}`;
}

/** The post's metadata, without its body: what a list of posts needs. */
export function metaOf({ body: _body, ...meta }: BlogPost): BlogPostMeta {
  return meta;
}
