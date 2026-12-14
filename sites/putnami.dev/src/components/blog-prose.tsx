import type { ReactNode } from 'react';
import styles from './blog-prose.module.css';

/**
 * The masthead of a post: the journal's name, which links back to the
 * journal, and a discreet "All articles" link. It scrolls with the page, and
 * it replaces the product site's header on a post.
 */
export function JournalMasthead({ children }: { children: ReactNode }) {
  return <header className={styles.masthead}>{children}</header>;
}

/**
 * The reading column of the journal, for its home and for a post. It styles
 * only its own parts: the title, the lede, the byline, the list of posts, a
 * post's body and a post's end. A post's body is a `MarkdownRenderer`, which
 * keeps the typography of the docs; its tables, diagrams and images may grow
 * past the column, up to the wide width, and a table scrolls sideways past it.
 * A terminal recording (a `figure.rec`) keeps its own layout.
 */
export function BlogProse({ children }: { children: ReactNode }) {
  return <article className={styles.prose}>{children}</article>;
}
