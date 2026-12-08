import { styled } from '@putnami/ui';
import { MERMAID_DIAGRAM_CLASS } from '../lib/markdown-classes';

/** The width of the journal's reading column. */
const COLUMN = '42rem';

/** How wide a table or a chart of a post may grow past the column, on a wide screen. */
const WIDE = '64rem';

/**
 * The masthead of a post: the journal's name, which links back to the
 * journal, and a discreet "All articles" link. It scrolls with the page, and
 * it replaces the product site's header on a post.
 */
export const JournalMasthead = styled.header`
  max-width: ${COLUMN};
  margin: 0 auto;
  padding: var(--space-lg) var(--space-lg) 0;
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-md);

  a {
    text-decoration: none;
  }

  > .journal-name {
    color: var(--color-text);
    font-weight: 600;
    letter-spacing: -0.01em;
  }

  > .journal-all {
    font-family: var(--font-mono);
    font-size: 0.8125rem;
    color: var(--color-text-muted);

    &:hover {
      color: var(--color-text);
    }
  }
`;

/**
 * The reading column of the journal, for its home and for a post. It styles
 * only its own parts: the title, the lede, the byline, the list of posts, a
 * post's body and a post's end. A post's body is a `MarkdownRenderer`, which
 * keeps the typography of the docs; its tables, diagrams and images may grow
 * past the column, up to the wide width, and a table scrolls sideways past it.
 * A terminal recording (a `figure.rec`) keeps its own layout.
 */
export const BlogProse = styled.article`
  max-width: ${COLUMN};
  margin: 0 auto;
  padding: var(--space-2xl) var(--space-lg) var(--space-3xl);
  color: var(--color-text);
  font-size: 1.0625rem;

  > h1 {
    font-size: 2.5rem;
    line-height: 1.15;
    letter-spacing: -0.02em;
    margin: var(--space-sm) 0 var(--space-md);
  }

  > .lede {
    font-size: 1.1875rem;
    line-height: 1.6;
    color: var(--color-text-muted);
    margin: 0 0 var(--space-md);
  }

  > .byline {
    font-family: var(--font-mono);
    font-size: 0.8125rem;
    color: var(--color-text-muted);
    margin: 0 0 var(--space-xl);
    padding-bottom: var(--space-lg);
    border-bottom: 1px solid var(--color-border);
  }

  > .journal-links {
    font-family: var(--font-mono);
    font-size: 0.8125rem;
    margin: 0;
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-md);
  }

  > .posts {
    list-style: none;
    padding: 0;
    margin: var(--space-2xl) 0 0;
  }

  > .posts > li {
    padding: var(--space-lg) 0;
    border-top: 1px solid var(--color-border);
  }

  > .posts .meta {
    font-family: var(--font-mono);
    font-size: 0.8125rem;
    color: var(--color-text-muted);
    margin: 0;
  }

  > .posts h2 {
    font-size: 1.375rem;
    line-height: 1.3;
    margin: var(--space-xs) 0;
  }

  > .posts p:not(.meta) {
    margin: 0;
    line-height: 1.6;
    color: var(--color-text-muted);
  }

  > .post-body table,
  > .post-body img,
  > .post-body .${MERMAID_DIAGRAM_CLASS} {
    position: relative;
    left: 50%;
    transform: translateX(-50%);
    min-width: 100%;
    max-width: min(${WIDE}, calc(100vw - 2 * var(--space-lg)));
  }

  > .post-body table {
    display: block;
    width: max-content;
    overflow-x: auto;
  }

  /* A diagram's drawing takes the width of its box: the box takes the wide width. */
  > .post-body .${MERMAID_DIAGRAM_CLASS} {
    width: min(${WIDE}, calc(100vw - 2 * var(--space-lg)));
  }

  > .post-body img {
    min-width: 0;
  }

  > .post-end {
    margin-top: var(--space-2xl);
    padding-top: var(--space-lg);
    border-top: 1px solid var(--color-border);
  }

  > .post-end h2 {
    font-family: var(--font-mono);
    font-size: 0.8125rem;
    font-weight: 400;
    text-transform: lowercase;
    color: var(--color-text-muted);
    margin: 0 0 var(--space-sm);
  }

  > .post-end ul {
    list-style: none;
    padding: 0;
    margin: 0 0 var(--space-xl);
  }

  > .post-end .share ul {
    font-family: var(--font-mono);
    font-size: 0.8125rem;
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-xs) var(--space-md);
  }

  > .post-end .share li {
    padding: 0;
  }

  > .post-end .share button {
    padding: 0;
    border: 0;
    background: none;
    color: var(--color-primary);
    font: inherit;
    cursor: pointer;

    &:hover {
      text-decoration: underline;
    }
  }

  > .post-end .share .copy-outcome {
    margin-left: var(--space-sm);
    color: var(--color-text-muted);

    &[data-state='failed'] {
      color: var(--color-error);
    }
  }

  > .post-end li {
    padding: var(--space-sm) 0;
  }

  > .post-end li p {
    margin: 0;
    line-height: 1.5;
    color: var(--color-text-muted);
    font-size: 0.9375rem;
  }

  > .post-end .author {
    margin: 0 0 var(--space-lg);
  }

  > .post-end .author p {
    margin: 0 0 var(--space-xs);
    line-height: 1.6;
    color: var(--color-text-muted);
    font-size: 0.9375rem;
  }

  > .post-end .site-links {
    font-family: var(--font-mono);
    font-size: 0.8125rem;
    margin: 0;
    display: flex;
    flex-wrap: wrap;
    gap: var(--space-md);
  }

  a {
    color: var(--color-primary);
    text-decoration: none;

    &:hover {
      text-decoration: underline;
    }
  }
`;
