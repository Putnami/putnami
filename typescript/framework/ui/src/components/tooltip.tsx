'use client';

import {
  cloneElement,
  type ReactElement,
  type FocusEvent as ReactFocusEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
  type Ref,
  useCallback,
  useEffect,
  useRef,
  useState,
} from 'react';
import { createPortal } from 'react-dom';
import { cx } from '../class-names';
import styles from './tooltip.module.css';
import { createTooltipTimer, type TooltipTimer } from './tooltip-timing';

type TooltipPlacement = 'top' | 'bottom' | 'left' | 'right';

type TriggerChildProps = {
  onMouseEnter?: (event: ReactMouseEvent<HTMLElement>) => void;
  onMouseLeave?: (event: ReactMouseEvent<HTMLElement>) => void;
  onFocus?: (event: ReactFocusEvent<HTMLElement>) => void;
  onBlur?: (event: ReactFocusEvent<HTMLElement>) => void;
  ref?: Ref<HTMLElement>;
};

/** Props for the Tooltip component, a hover-triggered floating text label. */
export interface TooltipProps {
  label: ReactNode;
  placement?: TooltipPlacement;
  delay?: number;
  offset?: number;
  isDisabled?: boolean;
  children: ReactElement<TriggerChildProps>;
  className?: string;
}

/** Renders a floating tooltip label that appears on hover or focus of the trigger element. */
export function Tooltip({
  label,
  placement = 'top',
  delay = 200,
  offset = 8,
  isDisabled = false,
  children,
  className,
}: TooltipProps) {
  const [isVisible, setIsVisible] = useState(false);
  const [position, setPosition] = useState({ top: 0, left: 0 });
  const triggerRef = useRef<HTMLElement>(null);
  const tooltipRef = useRef<HTMLDivElement>(null);

  // Show/hide scheduling lives in a pure, unit-tested controller (tooltip-timing.ts).
  // `setIsVisible` is stable across renders, so the controller is created once.
  const timerRef = useRef<TooltipTimer | null>(null);
  if (timerRef.current === null) {
    timerRef.current = createTooltipTimer({
      onShow: () => setIsVisible(true),
      onHide: () => setIsVisible(false),
    });
  }

  const calculatePosition = useCallback(() => {
    if (!triggerRef.current || !tooltipRef.current) return;

    const triggerRect = triggerRef.current.getBoundingClientRect();
    const tooltipRect = tooltipRef.current.getBoundingClientRect();

    let top = 0;
    let left = 0;

    switch (placement) {
      case 'top':
        top = triggerRect.top - tooltipRect.height - offset;
        left = triggerRect.left + triggerRect.width / 2 - tooltipRect.width / 2;
        break;
      case 'bottom':
        top = triggerRect.bottom + offset;
        left = triggerRect.left + triggerRect.width / 2 - tooltipRect.width / 2;
        break;
      case 'left':
        top = triggerRect.top + triggerRect.height / 2 - tooltipRect.height / 2;
        left = triggerRect.left - tooltipRect.width - offset;
        break;
      case 'right':
        top = triggerRect.top + triggerRect.height / 2 - tooltipRect.height / 2;
        left = triggerRect.right + offset;
        break;
    }

    // Viewport boundary checks
    const padding = 8;
    if (left < padding) left = padding;
    if (left + tooltipRect.width > window.innerWidth - padding) {
      left = window.innerWidth - tooltipRect.width - padding;
    }
    if (top < padding) top = padding;
    if (top + tooltipRect.height > window.innerHeight - padding) {
      top = window.innerHeight - tooltipRect.height - padding;
    }

    setPosition({ top, left });
  }, [placement, offset]);

  useEffect(() => {
    if (isVisible) {
      calculatePosition();
      window.addEventListener('scroll', calculatePosition, true);
      window.addEventListener('resize', calculatePosition);

      return () => {
        window.removeEventListener('scroll', calculatePosition, true);
        window.removeEventListener('resize', calculatePosition);
      };
    }
    return undefined;
  }, [isVisible, calculatePosition]);

  const showTooltip = () => timerRef.current?.show(delay, isDisabled);
  const hideTooltip = () => timerRef.current?.hide();

  useEffect(() => () => timerRef.current?.cancel(), []);

  const trigger = cloneElement(children, {
    ref: triggerRef as Ref<HTMLElement>,
    onMouseEnter: (event: ReactMouseEvent<HTMLElement>) => {
      showTooltip();
      children.props.onMouseEnter?.(event);
    },
    onMouseLeave: (event: ReactMouseEvent<HTMLElement>) => {
      hideTooltip();
      children.props.onMouseLeave?.(event);
    },
    onFocus: (event: ReactFocusEvent<HTMLElement>) => {
      showTooltip();
      children.props.onFocus?.(event);
    },
    onBlur: (event: ReactFocusEvent<HTMLElement>) => {
      hideTooltip();
      children.props.onBlur?.(event);
    },
  });

  return (
    <>
      {trigger}
      {!!isVisible &&
        typeof document !== 'undefined' &&
        createPortal(
          <div
            ref={tooltipRef}
            className={cx(styles['pui-tooltip'], className)}
            data-placement={placement}
            role='tooltip'
            style={{ top: position.top, left: position.left }}
          >
            {label}
          </div>,
          document.body,
        )}
    </>
  );
}
