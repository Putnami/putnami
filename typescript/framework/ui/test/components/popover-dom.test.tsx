import { afterAll, afterEach, beforeAll, describe, expect, mock, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { act } from 'react';
import {
  Popover,
  PopoverBody,
  PopoverCloseButton,
  PopoverHeader,
  type PopoverProps,
} from '../../src/components/popover';
import { click, fire, installDom, type Mounted, mount, pressKey, rerender, stubRects } from './dom';

let dom: ReturnType<typeof installDom>;
let mounted: Mounted | undefined;

beforeAll(() => {
  dom = installDom();
});

afterAll(() => {
  dom.restore();
});

afterEach(() => {
  mounted?.unmount();
  mounted = undefined;
});

const panel = (): HTMLElement | null => document.querySelector('[data-popover]');
const button = (): HTMLElement => document.querySelector('button#trigger') as HTMLElement;

const popoverElement = (props: Partial<PopoverProps> = {}, onTriggerClick = () => {}) => (
  <div>
    <Popover
      content={
        <div data-popover>
          <PopoverHeader>Title</PopoverHeader>
          <PopoverBody>Details</PopoverBody>
        </div>
      }
      {...props}
    >
      <button id='trigger' type='button' onClick={onTriggerClick}>
        Trigger
      </button>
    </Popover>
    <p id='outside'>Outside</p>
  </div>
);

function renderPopover(props: Partial<PopoverProps> = {}, onTriggerClick = () => {}) {
  mounted = mount(popoverElement(props, onTriggerClick));
}

describe('Popover in a DOM', () => {
  test('opens on the trigger click and toggles closed on the next one', () => {
    const onOpen = mock(() => {});
    const onClose = mock(() => {});
    const onTriggerClick = mock(() => {});
    renderPopover({ onOpen, onClose }, onTriggerClick);
    expect(panel()).toBeNull();

    click(button());
    expect(panel()?.textContent).toContain('Details');
    expect(onOpen).toHaveBeenCalledTimes(1);

    click(button());
    expect(panel()).toBeNull();
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onTriggerClick).toHaveBeenCalledTimes(2);
  });

  test('closes on a mousedown outside and not on one inside the panel or on the trigger', () => {
    const onClose = mock(() => {});
    renderPopover({ onClose, className: 'pop' });
    click(button());
    expect(panel()?.parentElement?.className).toContain('pop');

    fire(panel() as HTMLElement, 'mousedown', 'MouseEvent');
    fire(button(), 'mousedown', 'MouseEvent');
    expect(panel()).not.toBeNull();

    fire(document.getElementById('outside') as HTMLElement, 'mousedown', 'MouseEvent');
    expect(panel()).toBeNull();
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  test('stays open on an outside click when closeOnBlur is false', () => {
    renderPopover({ closeOnBlur: false });
    click(button());
    fire(document.getElementById('outside') as HTMLElement, 'mousedown', 'MouseEvent');
    expect(panel()).not.toBeNull();
  });

  specTest(
    'closes on Escape and ignores other keys',
    {
      feature: 'typescript/ui-system',
      requirement: 'keyboard-and-dismissal',
      check: 'a-popover-closes-on-escape',
    },
    () => {
      const onClose = mock(() => {});
      renderPopover({ onClose, closeOnBlur: false });
      click(button());
      pressKey('Enter');
      expect(panel()).not.toBeNull();

      pressKey('Escape');
      expect(panel()).toBeNull();
      expect(onClose).toHaveBeenCalledTimes(1);

      pressKey('Escape');
      expect(onClose).toHaveBeenCalledTimes(1);
    },
  );

  test('reports Escape to a controlled popover without closing it', () => {
    const onClose = mock(() => {});
    renderPopover({ isOpen: true, onClose });
    pressKey('Escape');
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(panel()).not.toBeNull();
  });

  test('follows the controlled isOpen and reports the intent without changing it', () => {
    const onOpen = mock(() => {});
    const onClose = mock(() => {});
    renderPopover({ isOpen: false, onOpen, onClose });

    click(button());
    expect(onOpen).toHaveBeenCalledTimes(1);
    expect(panel()).toBeNull();

    rerender(mounted as Mounted, popoverElement({ isOpen: true, onOpen, onClose }));
    expect(panel()).not.toBeNull();

    click(button());
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(panel()).not.toBeNull();

    fire(document.getElementById('outside') as HTMLElement, 'mousedown', 'MouseEvent');
    expect(onClose).toHaveBeenCalledTimes(2);
    expect(panel()).not.toBeNull();
  });

  test('opens on hover and closes when the pointer leaves the trigger', () => {
    const triggerEnter = mock(() => {});
    const triggerLeave = mock(() => {});
    mounted = mount(
      <Popover trigger='hover' content={<div data-popover>Details</div>}>
        <button id='trigger' type='button' onMouseEnter={triggerEnter} onMouseLeave={triggerLeave}>
          Trigger
        </button>
      </Popover>,
    );

    fire(button(), 'mouseover', 'MouseEvent');
    expect(panel()).not.toBeNull();
    expect(triggerEnter).toHaveBeenCalledTimes(1);

    fire(button(), 'mouseout', 'MouseEvent');
    expect(triggerLeave).toHaveBeenCalledTimes(1);
    expect(panel()).toBeNull();
  });

  test('closes when the pointer leaves the panel of a hover popover', () => {
    const onOpen = mock(() => {});
    mounted = mount(
      <Popover trigger='hover' onOpen={onOpen} content={<div data-popover>Details</div>}>
        <button id='trigger' type='button'>
          Trigger
        </button>
      </Popover>,
    );
    fire(button(), 'mouseover', 'MouseEvent');
    const container = panel()?.parentElement as HTMLElement;

    fire(container, 'mouseover', 'MouseEvent', { relatedTarget: document.body });
    expect(onOpen).toHaveBeenCalledTimes(2);
    expect(panel()).not.toBeNull();

    fire(container, 'mouseout', 'MouseEvent', { relatedTarget: document.body });
    expect(panel()).toBeNull();
  });

  test('does not toggle on click when it opens on hover', () => {
    renderPopover({ trigger: 'hover' });
    click(button());
    expect(panel()).toBeNull();
  });

  test('closes from its close button', () => {
    const onClick = mock(() => {});
    mounted = mount(
      <Popover
        content={
          <div data-popover>
            <PopoverCloseButton onClose={() => {}} onClick={onClick} />
          </div>
        }
      >
        <button id='trigger' type='button'>
          Trigger
        </button>
      </Popover>,
    );
    click(button());
    expect(panel()).not.toBeNull();
    click(document.querySelector('[aria-label="Close popover"]') as HTMLElement);
    expect(onClick).toHaveBeenCalledTimes(1);
  });

  test('runs the close handler of its close button unless the click was prevented', () => {
    const onClose = mock(() => {});
    mounted = mount(
      <div>
        <PopoverCloseButton id='plain' onClose={onClose} />
        <PopoverCloseButton id='prevented' onClose={onClose} onClick={(event) => event.preventDefault()} />
      </div>,
    );
    click(document.getElementById('plain') as HTMLElement);
    expect(onClose).toHaveBeenCalledTimes(1);
    click(document.getElementById('prevented') as HTMLElement);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  describe('positioning', () => {
    // The panel is the element that wraps the content; the trigger is the button.
    const rects = (box: { left: number; top: number }) => (element: HTMLElement) =>
      element.querySelector('[data-popover]') ? { width: 200, height: 100 } : { ...box, width: 60, height: 40 };
    const place = (props: Partial<PopoverProps>) => {
      renderPopover({ offset: 12, ...props });
      click(button());
      return ((panel() as HTMLElement).parentElement as HTMLElement).style;
    };

    test.each([
      ['top', '188px', '230px'],
      ['bottom', '352px', '230px'],
      ['left', '270px', '88px'],
      ['right', '270px', '372px'],
    ] as const)('places the %s popover beside the trigger', (placement, top, left) => {
      const restore = stubRects(rects({ left: 300, top: 300 }));
      try {
        const style = place({ placement });
        expect(style.top).toBe(top);
        expect(style.left).toBe(left);
      } finally {
        restore();
      }
    });

    test('keeps the popover inside the viewport', () => {
      let restore = stubRects(rects({ left: 0, top: 0 }));
      try {
        const style = place({ placement: 'top' });
        expect(style.top).toBe('8px');
        expect(style.left).toBe('8px');
      } finally {
        restore();
      }
      mounted?.unmount();

      restore = stubRects(rects({ left: 990, top: 750 }));
      try {
        const style = place({ placement: 'bottom' });
        expect(style.left).toBe('816px');
        expect(style.top).toBe('660px');
      } finally {
        restore();
      }
    });

    test('measures again on resize and scroll while open', () => {
      let left = 300;
      const restore = stubRects((element) =>
        element.querySelector('[data-popover]')
          ? { width: 200, height: 100 }
          : { left, top: 300, width: 60, height: 40 },
      );
      try {
        const style = place({ placement: 'bottom' });
        expect(style.left).toBe('230px');
        left = 400;
        act(() => {
          dom.window.dispatchEvent(new dom.window.Event('resize'));
        });
        expect(style.left).toBe('330px');
        left = 500;
        fire(document.body, 'scroll');
        expect(style.left).toBe('430px');
      } finally {
        restore();
      }
    });
  });
});
