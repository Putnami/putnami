import { css, keyframes } from '../emotion';

const shimmer = keyframes`
  from {
    background-position: 200% 0;
  }
  to {
    background-position: -200% 0;
  }
`;

/**
 * The rules of a skeleton block. They are static and read theme properties only;
 * the size comes from the inline `--ui-skeleton-width` and `--ui-skeleton-height`.
 * The shimmer runs only when the reader allows motion.
 */
export const skeletonBlockStyles = css`
  display: block;
  width: var(--ui-skeleton-width, 100%);
  height: var(--ui-skeleton-height, 1rem);
  border-radius: var(--radius-sm);
  background: linear-gradient(
    90deg,
    var(--color-surface-hover) 25%,
    color-mix(in srgb, var(--color-border) 60%, var(--color-surface-hover)) 37%,
    var(--color-surface-hover) 63%
  );
  background-size: 200% 100%;

  &[data-shape='circle'] {
    border-radius: 50%;
  }

  @media (prefers-reduced-motion: no-preference) {
    animation: ${shimmer} 1.4s ease-in-out infinite;
  }
`;
