import { HeaderLink } from '@putnami/web';
import { FEED_PATH, JOURNAL_NAME } from '../lib/blog/journal';

/** Announces the journal's RSS feed in the page head, so a feed reader finds it from any journal page. */
export function JournalFeedLink() {
  return HeaderLink({ rel: 'alternate', type: 'application/rss+xml', title: JOURNAL_NAME, href: FEED_PATH });
}
