'use client';

import { cx } from '../class-names';
import styles from './progress.module.css';
import tone from './tone.module.css';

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
    <div
      className={cx(styles['pui-progress'], tone['pui-tone'], className)}
      data-tone={colorScheme}
      data-size={size}
      role='progressbar'
      aria-valuenow={isIndeterminate ? undefined : Math.round(percentage)}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-label={ariaLabel}
    >
      <div
        className={styles['pui-progress-bar']}
        style={isIndeterminate ? undefined : { width: `${percentage}%` }}
        data-indeterminate={isIndeterminate || undefined}
        data-stripe={hasStripe || undefined}
        data-animated={isAnimated || undefined}
      />
    </div>
  );
}
