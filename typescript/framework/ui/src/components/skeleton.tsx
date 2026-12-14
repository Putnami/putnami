import type { ComponentPropsWithoutRef, CSSProperties } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './skeleton.module.css';

/** Props for Skeleton, a placeholder block shaped like the content that is loading. */
export interface SkeletonProps extends Omit<ComponentPropsWithoutRef<'span'>, 'children'> {
  /** Width as a CSS length; a number is pixels. Defaults to the full width. */
  width?: string | number;
  /** Height as a CSS length; a number is pixels. Defaults to `1rem`. */
  height?: string | number;
  /** A round placeholder, such as an avatar's. */
  circle?: boolean;
}

/** Props for SkeletonText, a paragraph of skeleton lines. */
export interface SkeletonTextProps extends Omit<ComponentPropsWithoutRef<'span'>, 'children'> {
  /** Number of lines; the last one is shorter, as text tends to be. Defaults to 3. */
  lines?: number;
}

function toLength(value: string | number | undefined): string | undefined {
  return typeof value === 'number' ? `${value}px` : value;
}

/**
 * A placeholder block shaped like the content that is loading, so the layout does
 * not jump when it arrives. It is hidden from assistive technology: announce the
 * loading state once, on the region that loads, with `aria-busy`. Its shimmer stops
 * under `prefers-reduced-motion`.
 */
export const Skeleton = forwardRef<HTMLSpanElement, SkeletonProps>(function Skeleton(
  { width, height, circle = false, style, className, ...rest },
  ref,
) {
  // A circle needs a width: without one it takes the size of a line of text.
  const circleSize = circle ? (width ?? height ?? '1rem') : undefined;
  const size = {
    '--ui-skeleton-width': toLength(circle ? circleSize : width),
    '--ui-skeleton-height': toLength(height ?? circleSize),
  } as CSSProperties;
  // The size comes from inline custom properties, so the rules stay static: one class for every size, color mode and palette.
  return (
    <span
      ref={ref}
      {...rest}
      className={cx(styles['pui-skeleton'], className)}
      style={{ ...size, ...style }}
      data-shape={circle ? 'circle' : undefined}
      aria-hidden='true'
    />
  );
});

/** A paragraph of skeleton lines, hidden from assistive technology like `Skeleton`. */
export const SkeletonText = forwardRef<HTMLSpanElement, SkeletonTextProps>(function SkeletonText(
  { lines = 3, className, ...rest },
  ref,
) {
  const count = Math.max(1, Math.floor(lines));
  return (
    <span ref={ref} {...rest} className={cx(styles['pui-skeleton-lines'], className)} aria-hidden='true'>
      {Array.from({ length: count }, (_, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the lines are identical and never reorder.
        <Skeleton key={index} height='0.75rem' width={index === count - 1 && count > 1 ? '60%' : undefined} />
      ))}
    </span>
  );
});
