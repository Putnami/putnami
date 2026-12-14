import type { CSSProperties } from 'react';
import { cx } from '../class-names';
import styles from './divider.module.css';

type DividerOrientation = 'horizontal' | 'vertical';
type DividerVariant = 'solid' | 'dashed' | 'dotted';

/** Props for the Divider component, a horizontal or vertical separator line. */
export interface DividerProps {
  orientation?: DividerOrientation;
  variant?: DividerVariant;
  color?: string;
  thickness?: string;
  className?: string;
}

/** Renders a horizontal or vertical separator line with configurable style and thickness. */
export function Divider({
  orientation = 'horizontal',
  variant = 'solid',
  color,
  thickness = '1px',
  className,
}: DividerProps) {
  const line = { '--ui-divider-thickness': thickness, ...(color ? { '--ui-divider-color': color } : {}) };
  return (
    <hr
      className={cx(styles['pui-divider'], className)}
      style={line as CSSProperties}
      data-variant={variant}
      aria-orientation={orientation}
    />
  );
}
