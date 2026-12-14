import type { ComponentPropsWithoutRef, ReactNode } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './empty-state.module.css';

type HeadingLevel = 2 | 3 | 4 | 5 | 6;

/** Props for EmptyState, what a view shows while it has nothing to show. */
export interface EmptyStateProps extends Omit<ComponentPropsWithoutRef<'div'>, 'title'> {
  /** What will fill the view. */
  title: ReactNode;
  /** How to get there, in a sentence. */
  description?: ReactNode;
  /** A decorative glyph above the title; it is hidden from assistive technology. */
  icon?: ReactNode;
  /** The next steps, such as links or buttons. */
  actions?: ReactNode;
  /** The heading level of the title, to fit the page's outline. Defaults to 2. */
  headingLevel?: HeadingLevel;
}

/**
 * What a view shows while it has nothing to show: what will fill it and how to get
 * there, never a blank page. Everything renders from server markup, so the actions
 * work without a script when they are links.
 */
export const EmptyState = forwardRef<HTMLDivElement, EmptyStateProps>(function EmptyState(
  { title, description, icon, actions, headingLevel = 2, children, className, ...rest },
  ref,
) {
  const Title = `h${headingLevel}` as const;
  return (
    <div ref={ref} {...rest} className={cx(styles['pui-empty-state'], className)}>
      {!!icon && (
        <div aria-hidden='true' className={styles['pui-empty-state-icon']}>
          {icon}
        </div>
      )}
      <Title className={styles['pui-empty-state-title']}>{title}</Title>
      {!!description && <p className={styles['pui-empty-state-description']}>{description}</p>}
      {children}
      {!!actions && <div className={styles['pui-empty-state-actions']}>{actions}</div>}
    </div>
  );
});
