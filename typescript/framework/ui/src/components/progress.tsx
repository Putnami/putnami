'use client';

import { keyframes, styled } from '../emotion';
import { toneProperties } from './tone';

type ProgressSize = 'sm' | 'md' | 'lg';
type ProgressColorScheme = 'primary' | 'secondary' | 'success' | 'warning' | 'error' | 'info';

/** Props for the Progress component, a horizontal progress bar with animated fill. */
export interface ProgressProps {
  value?: number;
  max?: number;
  size?: ProgressSize;
  colorScheme?: ProgressColorScheme;
  isIndeterminate?: boolean;
  hasStripe?: boolean;
  isAnimated?: boolean;
  className?: string;
  'aria-label'?: string;
}

const indeterminateAnimation = keyframes`
  0% {
    left: -40%;
  }
  100% {
    left: 100%;
  }
`;

const stripeAnimation = keyframes`
  0% {
    background-position: 1rem 0;
  }
  100% {
    background-position: 0 0;
  }
`;

const ProgressTrack = styled.div`
  ${toneProperties}
  width: 100%;
  height: 8px;
  background: var(--color-surface-hover);
  border-radius: var(--radius-full);
  overflow: hidden;
  position: relative;

  &[data-size='sm'] {
    height: 4px;
  }

  &[data-size='lg'] {
    height: 12px;
  }
`;

/** The bar's width is the one value that varies per render: it comes as an inline style. */
const ProgressBar = styled.div`
  height: 100%;
  border-radius: inherit;
  transition: width 0.3s ease;
  background: var(--ui-tone);

  &[data-indeterminate] {
    position: absolute;
    width: 40%;
    animation: ${indeterminateAnimation} 1.2s ease-in-out infinite;
  }

  &[data-stripe] {
    background-image: linear-gradient(
      45deg,
      color-mix(in srgb, var(--ui-tone-contrast) 20%, transparent) 25%,
      transparent 25%,
      transparent 50%,
      color-mix(in srgb, var(--ui-tone-contrast) 20%, transparent) 50%,
      color-mix(in srgb, var(--ui-tone-contrast) 20%, transparent) 75%,
      transparent 75%,
      transparent
    );
    background-size: 1rem 1rem;
  }

  &[data-stripe][data-animated]:not([data-indeterminate]) {
    animation: ${stripeAnimation} 1s linear infinite;
  }

  @media (prefers-reduced-motion: reduce) {
    transition: none;

    &[data-stripe][data-animated]:not([data-indeterminate]) {
      animation: none;
    }
  }
`;

/** Renders a horizontal progress bar with optional stripe pattern and indeterminate animation. */
export function Progress({
  value = 0,
  max = 100,
  size = 'md',
  colorScheme = 'primary',
  isIndeterminate = false,
  hasStripe = false,
  isAnimated = false,
  className,
  'aria-label': ariaLabel,
}: ProgressProps) {
  const percentage = max > 0 ? Math.min(100, Math.max(0, (value / max) * 100)) : 0;

  return (
    <ProgressTrack
      className={className}
      data-tone={colorScheme}
      data-size={size}
      role='progressbar'
      aria-valuenow={isIndeterminate ? undefined : Math.round(percentage)}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-label={ariaLabel}
    >
      <ProgressBar
        style={isIndeterminate ? undefined : { width: `${percentage}%` }}
        data-indeterminate={isIndeterminate || undefined}
        data-stripe={hasStripe || undefined}
        data-animated={isAnimated || undefined}
      />
    </ProgressTrack>
  );
}
