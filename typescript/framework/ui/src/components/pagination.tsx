'use client';

import { useMemo } from 'react';
import { cx } from '../class-names';
import styles from './pagination.module.css';

type PaginationSize = 'sm' | 'md' | 'lg';

/** Props for the Pagination component, page navigation with previous/next and numbered page buttons. */
export interface PaginationProps {
  page: number;
  totalPages: number;
  onChange?: (page: number) => void;
  size?: PaginationSize;
  siblingCount?: number;
  showFirstLast?: boolean;
  className?: string;
}

const prevIcon = (
  <svg width='16' height='16' viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Previous</title>
    <polyline points='15 18 9 12 15 6' />
  </svg>
);

const nextIcon = (
  <svg width='16' height='16' viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Next</title>
    <polyline points='9 18 15 12 9 6' />
  </svg>
);

const firstIcon = (
  <svg width='16' height='16' viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>First</title>
    <polyline points='11 17 6 12 11 7' />
    <polyline points='18 17 13 12 18 7' />
  </svg>
);

const lastIcon = (
  <svg width='16' height='16' viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Last</title>
    <polyline points='13 17 18 12 13 7' />
    <polyline points='6 17 11 12 6 7' />
  </svg>
);

function usePagination(page: number, totalPages: number, siblingCount: number) {
  return useMemo(() => {
    const range = (start: number, end: number) => Array.from({ length: end - start + 1 }, (_, i) => start + i);

    const totalNumbers = siblingCount * 2 + 3; // siblings + current + first + last
    const totalBlocks = totalNumbers + 2; // + 2 for ellipses

    if (totalPages <= totalBlocks) {
      return range(1, totalPages);
    }

    const leftSiblingIndex = Math.max(page - siblingCount, 1);
    const rightSiblingIndex = Math.min(page + siblingCount, totalPages);

    const showLeftEllipsis = leftSiblingIndex > 2;
    const showRightEllipsis = rightSiblingIndex < totalPages - 1;

    if (!showLeftEllipsis && showRightEllipsis) {
      const leftRange = range(1, totalNumbers);
      return [...leftRange, 'ellipsis-right', totalPages];
    }

    if (showLeftEllipsis && !showRightEllipsis) {
      const rightRange = range(totalPages - totalNumbers + 1, totalPages);
      return [1, 'ellipsis-left', ...rightRange];
    }

    const middleRange = range(leftSiblingIndex, rightSiblingIndex);
    return [1, 'ellipsis-left', ...middleRange, 'ellipsis-right', totalPages];
  }, [page, totalPages, siblingCount]);
}

/** Renders page navigation controls with numbered buttons, ellipsis gaps, and prev/next arrows. */
export function Pagination({
  page,
  totalPages,
  onChange,
  size = 'md',
  siblingCount = 1,
  showFirstLast = false,
  className,
}: PaginationProps) {
  const pages = usePagination(page, totalPages, siblingCount);

  const handlePageChange = (newPage: number) => {
    if (newPage >= 1 && newPage <= totalPages && newPage !== page) {
      onChange?.(newPage);
    }
  };

  if (totalPages <= 1) {
    return null;
  }

  return (
    <nav className={cx(styles['pui-pagination'], className)} data-size={size} aria-label='Pagination'>
      {!!showFirstLast && (
        <button
          className={styles['pui-pagination-button']}
          data-disabled={page === 1 ? '' : undefined}
          disabled={page === 1}
          onClick={() => handlePageChange(1)}
          aria-label='First page'
          type='button'
        >
          {firstIcon}
        </button>
      )}

      <button
        className={styles['pui-pagination-button']}
        data-disabled={page === 1 ? '' : undefined}
        disabled={page === 1}
        onClick={() => handlePageChange(page - 1)}
        aria-label='Previous page'
        type='button'
      >
        {prevIcon}
      </button>

      {pages.map((p, _index) => {
        if (typeof p === 'string') {
          return (
            <span key={p} className={styles['pui-pagination-ellipsis']}>
              …
            </span>
          );
        }

        return (
          <button
            key={p}
            className={styles['pui-pagination-button']}
            data-active={p === page ? '' : undefined}
            onClick={() => handlePageChange(p)}
            aria-label={`Page ${p}`}
            aria-current={p === page ? 'page' : undefined}
            type='button'
          >
            {p}
          </button>
        );
      })}

      <button
        className={styles['pui-pagination-button']}
        data-disabled={page === totalPages ? '' : undefined}
        disabled={page === totalPages}
        onClick={() => handlePageChange(page + 1)}
        aria-label='Next page'
        type='button'
      >
        {nextIcon}
      </button>

      {!!showFirstLast && (
        <button
          className={styles['pui-pagination-button']}
          data-disabled={page === totalPages ? '' : undefined}
          disabled={page === totalPages}
          onClick={() => handlePageChange(totalPages)}
          aria-label='Last page'
          type='button'
        >
          {lastIcon}
        </button>
      )}
    </nav>
  );
}
