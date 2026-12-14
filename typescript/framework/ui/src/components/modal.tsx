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
import styles from './modal.module.css';

type ModalSize = 'sm' | 'md' | 'lg' | 'xl' | 'full';

/** Props for the Modal component, a centered overlay dialog with backdrop. */
export interface ModalProps {
  isOpen: boolean;
  onClose: () => void;
  size?: ModalSize;
  closeOnOverlayClick?: boolean;
  closeOnEsc?: boolean;
  children?: ReactNode;
  className?: string;
}

/** Props for the ModalHeader section. */
export interface ModalHeaderProps extends ComponentPropsWithoutRef<'div'> {
  children?: ReactNode;
}

/** Props for the ModalBody section. */
export interface ModalBodyProps extends ComponentPropsWithoutRef<'div'> {
  children?: ReactNode;
}

/** Props for the ModalFooter section. */
export interface ModalFooterProps extends ComponentPropsWithoutRef<'div'> {
  children?: ReactNode;
}

/** Props for the ModalCloseButton control. */
export interface ModalCloseButtonProps extends ComponentPropsWithoutRef<'button'> {
  onClose: () => void;
}

const closeIcon = (
  <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Close</title>
    <line x1='18' y1='6' x2='6' y2='18' />
    <line x1='6' y1='6' x2='18' y2='18' />
  </svg>
);

/** Renders a centered modal dialog with overlay backdrop, keyboard and click dismissal. */
export function Modal({
  isOpen,
  onClose,
  size = 'md',
  closeOnOverlayClick = true,
  closeOnEsc = true,
  children,
  className,
}: ModalProps) {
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
      <div className={styles['pui-modal-overlay']} onClick={handleOverlayClick} />
      <div
        ref={containerRef}
        className={cx(styles['pui-modal'], className)}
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

/** Renders the header section of a Modal with a bottom border. */
export const ModalHeader = forwardRef<HTMLDivElement, ModalHeaderProps>(function ModalHeader(
  { children, className, ...rest },
  ref,
) {
  return (
    <div ref={ref} {...rest} className={cx(styles['pui-modal-header'], className)}>
      {children}
    </div>
  );
});

/** Renders the scrollable body section of a Modal. */
export const ModalBody = forwardRef<HTMLDivElement, ModalBodyProps>(function ModalBody(
  { children, className, ...rest },
  ref,
) {
  return (
    <div ref={ref} {...rest} className={cx(styles['pui-modal-body'], className)}>
      {children}
    </div>
  );
});

/** Renders the footer section of a Modal with a top border. */
export const ModalFooter = forwardRef<HTMLDivElement, ModalFooterProps>(function ModalFooter(
  { children, className, ...rest },
  ref,
) {
  return (
    <div ref={ref} {...rest} className={cx(styles['pui-modal-footer'], className)}>
      {children}
    </div>
  );
});

/** Renders a close button for the Modal. */
export const ModalCloseButton = forwardRef<HTMLButtonElement, ModalCloseButtonProps>(function ModalCloseButton(
  { onClose, onClick, className, ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type='button'
      aria-label='Close modal'
      {...rest}
      className={cx(styles['pui-modal-close'], className)}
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
