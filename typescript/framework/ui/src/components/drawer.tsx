'use client';

import {
  type ComponentPropsWithoutRef,
  forwardRef,
  type MouseEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useRef,
} from 'react';
import { createPortal } from 'react-dom';
import { cx } from '../class-names';
import { useFocusTrap } from '../hooks/use-focus-trap';
import styles from './drawer.module.css';

type DrawerPlacement = 'left' | 'right' | 'top' | 'bottom';
type DrawerSize = 'xs' | 'sm' | 'md' | 'lg' | 'xl' | 'full';

/** Props for the Drawer component, a slide-in panel from a screen edge. */
export interface DrawerProps {
  isOpen: boolean;
  onClose: () => void;
  placement?: DrawerPlacement;
  size?: DrawerSize;
  closeOnOverlayClick?: boolean;
  closeOnEsc?: boolean;
  children?: ReactNode;
  className?: string;
}

/** Props for the DrawerHeader section. */
export interface DrawerHeaderProps extends ComponentPropsWithoutRef<'div'> {
  children?: ReactNode;
}

/** Props for the DrawerBody section. */
export interface DrawerBodyProps extends ComponentPropsWithoutRef<'div'> {
  children?: ReactNode;
}

/** Props for the DrawerFooter section. */
export interface DrawerFooterProps extends ComponentPropsWithoutRef<'div'> {
  children?: ReactNode;
}

/** Props for the DrawerCloseButton control. */
export interface DrawerCloseButtonProps extends ComponentPropsWithoutRef<'button'> {
  onClose: () => void;
}

const closeIcon = (
  <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Close</title>
    <line x1='18' y1='6' x2='6' y2='18' />
    <line x1='6' y1='6' x2='18' y2='18' />
  </svg>
);

/** Renders a slide-in panel from a screen edge with overlay backdrop and keyboard/click dismissal. */
export function Drawer({
  isOpen,
  onClose,
  placement = 'right',
  size = 'md',
  closeOnOverlayClick = true,
  closeOnEsc = true,
  children,
  className,
}: DrawerProps) {
  const containerRef = useRef<HTMLDivElement>(null);

  const handleEsc = useCallback(
    (e: KeyboardEvent) => {
      if (closeOnEsc && e.key === 'Escape') {
        onClose();
      }
    },
    [closeOnEsc, onClose],
  );

  const handleOverlayClick = (e: MouseEvent) => {
    if (closeOnOverlayClick && e.target === e.currentTarget) {
      onClose();
    }
  };

  useEffect(() => {
    if (isOpen) {
      document.addEventListener('keydown', handleEsc);
      document.body.style.overflow = 'hidden';

      return () => {
        document.removeEventListener('keydown', handleEsc);
        document.body.style.overflow = '';
      };
    }
    return undefined;
  }, [isOpen, handleEsc]);

  // Honour the aria-modal="true" contract: contain Tab focus and restore it on close.
  useFocusTrap(containerRef, isOpen);

  if (!isOpen) return null;

  if (typeof document === 'undefined') return null;

  return createPortal(
    <>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: the backdrop click is a pointer shortcut; Escape and the close button are the keyboard dismissal */}
      {/* biome-ignore lint/a11y/useKeyWithClickEvents: the backdrop click is a pointer shortcut; Escape and the close button are the keyboard dismissal */}
      <div className={styles['pui-drawer-overlay']} onClick={handleOverlayClick} />
      <div
        ref={containerRef}
        className={cx(styles['pui-drawer'], className)}
        data-placement={placement}
        data-size={size}
        role='dialog'
        aria-modal='true'
      >
        {children}
      </div>
    </>,
    document.body,
  );
}

/** Renders the header section of a Drawer with a bottom border. */
export const DrawerHeader = forwardRef<HTMLDivElement, DrawerHeaderProps>(function DrawerHeader(
  { children, className, ...rest },
  ref,
) {
  return (
    <div ref={ref} {...rest} className={cx(styles['pui-drawer-header'], className)}>
      {children}
    </div>
  );
});

/** Renders the scrollable body section of a Drawer. */
export const DrawerBody = forwardRef<HTMLDivElement, DrawerBodyProps>(function DrawerBody(
  { children, className, ...rest },
  ref,
) {
  return (
    <div ref={ref} {...rest} className={cx(styles['pui-drawer-body'], className)}>
      {children}
    </div>
  );
});

/** Renders the footer section of a Drawer with a top border. */
export const DrawerFooter = forwardRef<HTMLDivElement, DrawerFooterProps>(function DrawerFooter(
  { children, className, ...rest },
  ref,
) {
  return (
    <div ref={ref} {...rest} className={cx(styles['pui-drawer-footer'], className)}>
      {children}
    </div>
  );
});

/** Renders a close button for the Drawer. */
export const DrawerCloseButton = forwardRef<HTMLButtonElement, DrawerCloseButtonProps>(function DrawerCloseButton(
  { onClose, onClick, className, ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type='button'
      aria-label='Close drawer'
      {...rest}
      className={cx(styles['pui-drawer-close'], className)}
      onClick={(event) => {
        onClick?.(event);
        if (!event.defaultPrevented) {
          onClose();
        }
      }}
    >
      {closeIcon}
    </button>
  );
});
