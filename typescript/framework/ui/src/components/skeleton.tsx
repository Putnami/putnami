import type { ComponentPropsWithoutRef, CSSProperties } from 'react';
import { forwardRef } from 'react';
import { styled } from '../emotion';
import { skeletonBlockStyles } from './skeleton.styles';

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

/**
 * The size comes from inline custom properties, so the rules stay static: one
 * class for every size, color mode and palette.
 */
const Block = styled.span(skeletonBlockStyles);

const Lines = styled.span`
  display: flex;
  flex-direction: column;
  gap: var(--space-xs);
`;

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
  { width, height, circle = false, style, ...rest },
  ref,
) {
  // A circle needs a width: without one it takes the size of a line of text.
  const circleSize = circle ? (width ?? height ?? '1rem') : undefined;
  const size = {
    '--ui-skeleton-width': toLength(circle ? circleSize : width),
    '--ui-skeleton-height': toLength(height ?? circleSize),
  } as CSSProperties;
  return (
    <Block
      ref={ref}
      {...rest}
      style={{ ...size, ...style }}
      data-shape={circle ? 'circle' : undefined}
      aria-hidden='true'
    />
  );
});

/** A paragraph of skeleton lines, hidden from assistive technology like `Skeleton`. */
export const SkeletonText = forwardRef<HTMLSpanElement, SkeletonTextProps>(function SkeletonText(
  { lines = 3, ...rest },
  ref,
) {
  const count = Math.max(1, Math.floor(lines));
  return (
    <Lines ref={ref} {...rest} aria-hidden='true'>
      {Array.from({ length: count }, (_, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the lines are identical and never reorder.
        <Skeleton key={index} height='0.75rem' width={index === count - 1 && count > 1 ? '60%' : undefined} />
      ))}
    </Lines>
  );
});
