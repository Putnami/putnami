import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, jest, mock, test } from 'bun:test';
import { act } from 'react';
import { Tooltip, type TooltipProps } from '../../src/components/tooltip';
import { fire, installDom, type Mounted, mount, stubRects } from './dom';

let dom: ReturnType<typeof installDom>;
let mounted: Mounted | undefined;

beforeAll(() => {
  dom = installDom();
});

afterAll(() => {
  dom.restore();
});

beforeEach(() => {
  jest.useFakeTimers();
});

afterEach(() => {
  mounted?.unmount();
  mounted = undefined;
  jest.useRealTimers();
});

const tooltipOf = (): HTMLElement | null => document.querySelector('[role="tooltip"]');
const button = (): HTMLElement => document.querySelector('button') as HTMLElement;
const advance = (ms: number) =>
  act(() => {
    jest.advanceTimersByTime(ms);
  });
const hover = () => fire(button(), 'mouseover', 'MouseEvent');
const leave = () => fire(button(), 'mouseout', 'MouseEvent');
const focus = () => fire(button(), 'focusin', 'FocusEvent');
const blur = () => fire(button(), 'focusout', 'FocusEvent');

function renderTooltip(props: Partial<TooltipProps> = {}, handlers: Record<string, () => void> = {}) {
  mounted = mount(
    <Tooltip label='Hint' {...props}>
      <button type='button' {...handlers}>
        Trigger
      </button>
    </Tooltip>,
  );
}

describe('Tooltip in a DOM', () => {
  test('shows nothing until the trigger is hovered', () => {
    renderTooltip();
    expect(tooltipOf()).toBeNull();
  });

  test('shows after its delay on hover, and hides as soon as the pointer leaves', () => {
    renderTooltip({ delay: 300, className: 'tip' });

    hover();
    advance(299);
    expect(tooltipOf()).toBeNull();
    advance(1);
    expect(tooltipOf()?.textContent).toBe('Hint');
    expect(tooltipOf()?.className).toContain('tip');
    expect(tooltipOf()?.className).toBe('pui-tooltip tip');
    expect(tooltipOf()?.getAttribute('data-placement')).toBe('top');

    leave();
    expect(tooltipOf()).toBeNull();
  });

  test('shows after 200ms by default', () => {
    renderTooltip();
    hover();
    advance(199);
    expect(tooltipOf()).toBeNull();
    advance(1);
    expect(tooltipOf()).not.toBeNull();
  });

  test('does not show when the pointer leaves before the delay', () => {
    renderTooltip({ delay: 100 });
    hover();
    advance(50);
    leave();
    advance(500);
    expect(tooltipOf()).toBeNull();
  });

  test('shows on keyboard focus and hides on blur', () => {
    renderTooltip({ delay: 0 });
    focus();
    advance(0);
    expect(tooltipOf()).not.toBeNull();

    blur();
    expect(tooltipOf()).toBeNull();
  });

  test('never shows while disabled', () => {
    renderTooltip({ isDisabled: true, delay: 0 });
    hover();
    focus();
    advance(1000);
    expect(tooltipOf()).toBeNull();
  });

  test('calls the trigger own handlers too', () => {
    const handlers = {
      onMouseEnter: mock(() => {}),
      onMouseLeave: mock(() => {}),
      onFocus: mock(() => {}),
      onBlur: mock(() => {}),
    };
    renderTooltip({ delay: 0 }, handlers);

    hover();
    leave();
    focus();
    blur();
    for (const handler of Object.values(handlers)) expect(handler).toHaveBeenCalledTimes(1);
  });

  test('cancels a pending show when it unmounts', () => {
    renderTooltip({ delay: 100 });
    hover();
    mounted?.unmount();
    mounted = undefined;
    advance(1000);
    expect(tooltipOf()).toBeNull();
  });

  describe('positioning', () => {
    const show = (props: Partial<TooltipProps>) => {
      renderTooltip({ delay: 0, offset: 8, ...props });
      hover();
      advance(0);
    };
    const rects = (box: { left: number; top: number }) => (element: HTMLElement) =>
      element.getAttribute('role') === 'tooltip' ? { width: 100, height: 30 } : { ...box, width: 60, height: 40 };

    test.each([
      ['top', '262px', '300px'],
      ['bottom', '348px', '300px'],
      ['left', '305px', '212px'],
      ['right', '305px', '388px'],
    ] as const)('places the %s tooltip beside the trigger', (placement, top, left) => {
      const restore = stubRects(rects({ left: 320, top: 300 }));
      try {
        show({ placement });
        expect(tooltipOf()?.style.top).toBe(top);
        expect(tooltipOf()?.style.left).toBe(left);
      } finally {
        restore();
      }
    });

    test('keeps the tooltip inside the viewport on every edge', () => {
      let restore = stubRects(rects({ left: 0, top: 0 }));
      try {
        show({ placement: 'top' });
        expect(tooltipOf()?.style.top).toBe('8px');
        expect(tooltipOf()?.style.left).toBe('8px');
      } finally {
        restore();
      }
      mounted?.unmount();

      restore = stubRects(rects({ left: 990, top: 750 }));
      try {
        show({ placement: 'bottom' });
        expect(tooltipOf()?.style.left).toBe('916px');
        expect(tooltipOf()?.style.top).toBe('730px');
      } finally {
        restore();
      }
    });

    test('measures again on resize while visible', () => {
      let left = 320;
      const restore = stubRects((element) =>
        element.getAttribute('role') === 'tooltip'
          ? { width: 100, height: 30 }
          : { left, top: 300, width: 60, height: 40 },
      );
      try {
        show({ placement: 'top' });
        expect(tooltipOf()?.style.left).toBe('300px');
        left = 420;
        act(() => {
          dom.window.dispatchEvent(new dom.window.Event('resize'));
        });
        expect(tooltipOf()?.style.left).toBe('400px');
        left = 520;
        fire(document.body, 'scroll');
        expect(tooltipOf()?.style.left).toBe('500px');
      } finally {
        restore();
      }
    });
  });
});
