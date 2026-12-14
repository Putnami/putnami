'use client';

import { createContext, type ReactNode, useCallback, useContext, useState } from 'react';
import { cx } from '../class-names';
import styles from './toast.module.css';
import tone from './tone.module.css';

type ToastStatus = 'info' | 'success' | 'warning' | 'error';
type ToastPosition = 'top' | 'top-right' | 'top-left' | 'bottom' | 'bottom-right' | 'bottom-left';

/** Configuration for creating a toast notification with status styling and auto-dismiss. */
export interface ToastOptions {
  title?: string;
  description?: string;
  status?: ToastStatus;
  duration?: number;
  isClosable?: boolean;
  position?: ToastPosition;
}

interface Toast extends ToastOptions {
  id: string;
}

interface ToastContextValue {
  toast: (options: ToastOptions) => string;
  closeToast: (id: string) => void;
  closeAll: () => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

/** Returns the toast context for creating, closing, and managing toast notifications. */
export function useToast(): ToastContextValue {
  const context = useContext(ToastContext);
  if (!context) {
    throw new Error('useToast must be used within a ToastProvider');
  }
  return context;
}

const statusIcons: Record<ToastStatus, ReactNode> = {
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

let toastId = 0;
const generateId = () => `toast-${++toastId}`;

interface ToastProviderProps {
  children: ReactNode;
  defaultPosition?: ToastPosition;
}

/** Provides toast notification context and renders active toasts grouped by screen position. */
export function ToastProvider({ children, defaultPosition = 'top-right' }: ToastProviderProps) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const [exitingIds, setExitingIds] = useState<Set<string>>(new Set());

  const closeToast = useCallback((id: string) => {
    setExitingIds((prev) => new Set(prev).add(id));
    setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
      setExitingIds((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }, 200);
  }, []);

  const toast = useCallback(
    (options: ToastOptions) => {
      const id = generateId();
      const newToast: Toast = {
        id,
        status: 'info',
        duration: 5000,
        isClosable: true,
        position: defaultPosition,
        ...options,
      };

      setToasts((prev) => [...prev, newToast]);

      if (newToast.duration && newToast.duration > 0) {
        setTimeout(() => {
          closeToast(id);
        }, newToast.duration);
      }

      return id;
    },
    [defaultPosition, closeToast],
  );

  const closeAll = useCallback(() => {
    for (const t of toasts) {
      closeToast(t.id);
    }
  }, [toasts, closeToast]);

  // Group toasts by position
  const toastsByPosition = toasts.reduce(
    (acc, t) => {
      const pos = t.position || defaultPosition;
      if (!acc[pos]) acc[pos] = [];
      acc[pos].push(t);
      return acc;
    },
    {} as Record<ToastPosition, Toast[]>,
  );

  return (
    <ToastContext.Provider value={{ toast, closeToast, closeAll }}>
      {children}
      {Object.entries(toastsByPosition).map(([position, positionToasts]) => (
        <div key={position} className={styles['pui-toast-container']} data-position={position}>
          {positionToasts.map((t) => (
            <div
              key={t.id}
              className={cx(styles['pui-toast'], tone['pui-tone'])}
              data-tone={t.status || 'info'}
              data-exiting={exitingIds.has(t.id) ? '' : undefined}
              role='alert'
            >
              <span className={styles['pui-toast-icon']}>{statusIcons[t.status || 'info']}</span>
              <div className={styles['pui-toast-content']}>
                {!!t.title && <div className={styles['pui-toast-title']}>{t.title}</div>}
                {!!t.description && <div className={styles['pui-toast-description']}>{t.description}</div>}
              </div>
              {t.isClosable ? (
                <button
                  className={styles['pui-toast-close']}
                  onClick={() => closeToast(t.id)}
                  aria-label='Close'
                  type='button'
                >
                  {closeIcon}
                </button>
              ) : null}
            </div>
          ))}
        </div>
      ))}
    </ToastContext.Provider>
  );
}
