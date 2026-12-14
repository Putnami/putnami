'use client';

import type { ComponentPropsWithoutRef, ReactNode } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './alert.module.css';
import tone from './tone.module.css';

type AlertStatus = 'info' | 'success' | 'warning' | 'error';
type AlertVariant = 'subtle' | 'solid' | 'left-accent' | 'top-accent';

/** Props for the Alert component, a contextual feedback message with status-based styling. */
export interface AlertProps extends Omit<ComponentPropsWithoutRef<'div'>, 'title'> {
  status?: AlertStatus;
  variant?: AlertVariant;
  title?: ReactNode;
  icon?: ReactNode;
  children?: ReactNode;
  /** Next steps under the message, such as links or buttons: they render in server markup, with no script. */
  actions?: ReactNode;
  onClose?: () => void;
}

// Default icons for each status
const defaultIcons: Record<AlertStatus, ReactNode> = {
  info: (
    <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
      <title>Info</title>
      <circle cx='12' cy='12' r='10' />
      <line x1='12' y1='16' x2='12' y2='12' />
      <line x1='12' y1='8' x2='12.01' y2='8' />
    </svg>
  ),
  success: (
    <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
      <title>Success</title>
      <path d='M22 11.08V12a10 10 0 1 1-5.93-9.14' />
      <polyline points='22 4 12 14.01 9 11.01' />
    </svg>
  ),
  warning: (
    <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
      <title>Warning</title>
      <path d='M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z' />
      <line x1='12' y1='9' x2='12' y2='13' />
      <line x1='12' y1='17' x2='12.01' y2='17' />
    </svg>
  ),
  error: (
    <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
      <title>Error</title>
      <circle cx='12' cy='12' r='10' />
      <line x1='15' y1='9' x2='9' y2='15' />
      <line x1='9' y1='9' x2='15' y2='15' />
    </svg>
  ),
};

const closeIcon = (
  <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Close</title>
    <line x1='18' y1='6' x2='6' y2='18' />
    <line x1='6' y1='6' x2='18' y2='18' />
  </svg>
);

/** Renders a contextual alert message with status icon, title, description, and optional close button. */
export const Alert = forwardRef<HTMLDivElement, AlertProps>(function Alert(
  { status = 'info', variant = 'subtle', title, icon, children, actions, onClose, className, ...rest },
  ref,
) {
  const displayIcon = icon === undefined ? defaultIcons[status] : icon;

  return (
    <div
      ref={ref}
      role='alert'
      {...rest}
      className={cx(styles['pui-alert'], tone['pui-tone'], className)}
      data-tone={status}
      data-variant={variant}
    >
      {!!displayIcon && <span className={styles['pui-alert-icon']}>{displayIcon}</span>}
      <div className={styles['pui-alert-content']}>
        {!!title && <div className={styles['pui-alert-title']}>{title}</div>}
        {!!children && <div className={styles['pui-alert-description']}>{children}</div>}
        {!!actions && <div className={styles['pui-alert-actions']}>{actions}</div>}
      </div>
      {!!onClose && (
        <button className={styles['pui-alert-close']} onClick={onClose} aria-label='Close alert' type='button'>
          {closeIcon}
        </button>
      )}
    </div>
  );
});
