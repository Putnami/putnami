'use client';

import type { CSSProperties } from 'react';
import { useCallback, useEffect, useState } from 'react';
import { cx } from '../class-names';
import { Box, Flex } from '../layout';
import styles from './markdown-toc.module.css';

/** Represents a documentation topic with rendered HTML content and table of contents entries. */
export interface TopicDoc {
  content: string;
  toc: TocItem[];
}

/** Represents a single heading entry in a table of contents. */
export interface TocItem {
  level: number;
  id: string;
  text: string;
}

interface TocProps {
  items: TocItem[];
  className?: string;
}

const getIntersectingId = (entries: IntersectionObserverEntry[]): string | undefined => {
  const visibleEntries = entries.filter((entry) => entry.isIntersecting);
  if (visibleEntries.length === 0) {
    return undefined;
  }

  visibleEntries.sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top);
  return visibleEntries[0]?.target.id;
};

const observeItems = (items: TocItem[], observer: IntersectionObserver) => {
  for (const item of items) {
    const element = document.getElementById(item.id);
    if (element) {
      observer.observe(element);
    }
  }
};

const getInitialActiveId = (items: TocItem[]): string | undefined => {
  const viewportHeight = window.innerHeight;

  for (const item of items) {
    const rect = document.getElementById(item.id)?.getBoundingClientRect();
    if (rect && rect.top >= 0 && rect.top < viewportHeight * 0.5) {
      return item.id;
    }
  }

  return items[0]?.id;
};

/** Renders a sticky table of contents sidebar that highlights the currently visible section. */
export function MarkdownToc({ items, className = '' }: TocProps) {
  const [activeId, setActiveId] = useState<string>('');

  const handleIntersection = useCallback((entries: IntersectionObserverEntry[]) => {
    const nextActiveId = getIntersectingId(entries);
    if (nextActiveId) {
      setActiveId(nextActiveId);
    }
  }, []);

  useEffect(() => {
    if (items.length === 0) return;

    const observer = new IntersectionObserver(handleIntersection, {
      rootMargin: '-80px 0px -60% 0px', // Account for navbar and trigger when section is in upper portion
      threshold: 0,
    });

    observeItems(items, observer);

    return () => observer.disconnect();
  }, [items, handleIntersection]);

  useEffect(() => {
    if (items.length === 0 || activeId) {
      return;
    }

    const nextActiveId = getInitialActiveId(items);
    if (nextActiveId) {
      setActiveId(nextActiveId);
    }
  }, [items, activeId]);

  if (items.length === 0) {
    return null;
  }

  return (
    <Box as='nav' className={cx(styles['pui-markdown-toc'], className)} display={['none', 'none', 'none', 'block']}>
      <Box
        as='h3'
        mb='md'
        color='text.secondary'
        style={{
          fontSize: '0.75rem',
          fontWeight: 600,
          textTransform: 'uppercase',
          letterSpacing: '0.1em',
          color: 'var(--color-text-dim)',
          marginBottom: 'var(--space-md)',
        }}
      >
        On this page
      </Box>
      <Flex as='ul' direction='column' gap='xs' style={{ listStyle: 'none', padding: 0, margin: 0 }}>
        {items.map((item) => {
          const isActive = activeId === item.id;
          return (
            <Box
              as='li'
              key={`${item.id}-key`}
              className={styles['pui-markdown-toc-item']}
              data-active={isActive ? '' : undefined}
              style={
                {
                  '--ui-toc-depth': Math.max(item.level - 1, 0),
                  paddingLeft: item.level === 1 ? '0' : `calc(${item.level - 1} * var(--space-md))`,
                  fontWeight: item.level === 1 ? 500 : 'normal',
                } as CSSProperties
              }
            >
              <a className={styles['pui-markdown-toc-link']} href={`#${item.id}`}>
                {item.text}
              </a>
            </Box>
          );
        })}
      </Flex>
    </Box>
  );
}
