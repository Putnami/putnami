import type { ReactNode } from 'react';
import { Children, isValidElement } from 'react';
import { cx } from '../class-names';
import styles from './breadcrumb.module.css';

/** Props for the Breadcrumb component, a navigation trail showing page hierarchy. */
export interface BreadcrumbProps {
  separator?: ReactNode;
  spacing?: string;
  children?: ReactNode;
  className?: string;
}

/** Props for an individual breadcrumb item wrapper. */
export interface BreadcrumbItemProps {
  isCurrentPage?: boolean;
  children?: ReactNode;
  className?: string;
}

/** Props for a breadcrumb link, with current-page styling when active. */
export interface BreadcrumbLinkProps {
  href?: string;
  isCurrentPage?: boolean;
  children?: ReactNode;
  className?: string;
  onClick?: () => void;
}

const defaultSeparator = (
  <svg
    width='16'
    height='16'
    viewBox='0 0 24 24'
    fill='none'
    stroke='currentColor'
    strokeWidth='2'
    strokeLinecap='round'
    strokeLinejoin='round'
    aria-hidden='true'
  >
    <title>Separator</title>
    <polyline points='9 18 15 12 9 6' />
  </svg>
);

/** Renders a breadcrumb navigation trail with separator icons between items. */
export function Breadcrumb({ separator = defaultSeparator, spacing = 'var(--space-xs)', children }: BreadcrumbProps) {
  const items = Children.toArray(children).filter(isValidElement);

  return (
    <nav className={styles['pui-breadcrumb']} aria-label='Breadcrumb'>
      <ol className={styles['pui-breadcrumb-list']} style={{ gap: spacing }}>
        {items.map((child, index) => {
          const itemKey = isValidElement(child) && child.key !== null ? String(child.key) : `crumb-${index}`;
          return (
            <li key={itemKey} className={styles['pui-breadcrumb-item']}>
              {child}
              {index < items.length - 1 ? (
                <span className={styles['pui-breadcrumb-separator']}>{separator}</span>
              ) : null}
            </li>
          );
        })}
      </ol>
    </nav>
  );
}

/** Renders a breadcrumb item wrapper. */
export function BreadcrumbItem({ children, className }: BreadcrumbItemProps) {
  return <span className={className}>{children}</span>;
}

/** Renders a breadcrumb link that becomes non-interactive when marking the current page. */
export function BreadcrumbLink({ href, isCurrentPage, children, className, onClick }: BreadcrumbLinkProps) {
  const ariaCurrent = isCurrentPage ? ('page' as const) : undefined;
  return (
    <a
      href={isCurrentPage ? undefined : (href ?? '')}
      className={cx(styles['pui-breadcrumb-link'], className)}
      data-current={isCurrentPage ? '' : undefined}
      onClick={onClick}
      aria-current={ariaCurrent}
    >
      {children}
    </a>
  );
}
