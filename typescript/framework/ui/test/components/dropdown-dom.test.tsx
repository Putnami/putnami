import { afterAll, afterEach, beforeAll, describe, expect, mock, test } from 'bun:test';
import { act } from 'react';
import {
  Dropdown,
  DropdownDivider,
  DropdownItem,
  DropdownMenu,
  DropdownTrigger,
  type DropdownProps,
} from '../../src/components/dropdown';
import { click, fire, installDom, type Mounted, mount, pressKey, stubRects } from './dom';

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

const menuOf = (): HTMLElement | null => document.querySelector('[role="menu"]');
const trigger = (): HTMLElement => document.querySelector('button[aria-haspopup="menu"]') as HTMLElement;

function renderDropdown(props: Partial<DropdownProps> = {}, onSelect = () => {}, onTriggerClick = () => {}) {
  mounted = mount(
    <div>
      <Dropdown {...props}>
        <DropdownTrigger>
          <button type='button' onClick={onTriggerClick}>
            Open
          </button>
        </DropdownTrigger>
        <DropdownMenu className='custom-menu' minWidth='220px'>
          <DropdownItem onClick={onSelect} icon={<svg data-testid='icon' />}>
            Profile
          </DropdownItem>
          <DropdownDivider />
          <DropdownItem isDisabled onClick={onSelect}>
            Disabled
          </DropdownItem>
          <DropdownItem isDanger onClick={onSelect}>
            Delete
          </DropdownItem>
        </DropdownMenu>
      </Dropdown>
      <p id='outside'>Outside</p>
    </div>,
  );
}

describe('Dropdown in a DOM', () => {
  test('renders only its trigger until it is opened, and exposes the menu state on the trigger', () => {
    renderDropdown();
    expect(menuOf()).toBeNull();
    expect(trigger().getAttribute('aria-expanded')).toBe('false');
  });

  test('opens on the trigger click and closes on the next one', () => {
    const onTriggerClick = mock(() => {});
    renderDropdown({}, () => {}, onTriggerClick);

    click(trigger());
    expect(menuOf()).not.toBeNull();
    expect(menuOf()?.className).toContain('custom-menu');
    expect(menuOf()?.style.minWidth).toBe('220px');
    expect(trigger().getAttribute('aria-expanded')).toBe('true');
    expect(document.querySelectorAll('[role="menuitem"]')).toHaveLength(3);
    expect(document.querySelectorAll('[role="separator"]')).toHaveLength(1);
    expect(document.querySelector('[data-testid="icon"]')).not.toBeNull();

    click(trigger());
    expect(menuOf()).toBeNull();
    expect(onTriggerClick).toHaveBeenCalledTimes(2);
  });

  test('runs an item and closes the menu on select', () => {
    const onSelect = mock(() => {});
    renderDropdown({}, onSelect);
    click(trigger());

    click(document.querySelectorAll('[role="menuitem"]')[0] as HTMLElement);
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(menuOf()).toBeNull();
  });

  test('keeps the menu open on select when closeOnSelect is false', () => {
    const onSelect = mock(() => {});
    renderDropdown({ closeOnSelect: false }, onSelect);
    click(trigger());

    click(document.querySelectorAll('[role="menuitem"]')[2] as HTMLElement);
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(menuOf()).not.toBeNull();
  });

  test('does not run a disabled item', () => {
    const onSelect = mock(() => {});
    renderDropdown({}, onSelect);
    click(trigger());

    const disabled = document.querySelectorAll('[role="menuitem"]')[1] as HTMLButtonElement;
    expect(disabled.disabled).toBe(true);
    click(disabled);
    expect(onSelect).not.toHaveBeenCalled();
    expect(menuOf()).not.toBeNull();
  });

  test('closes on Escape and ignores other keys', () => {
    renderDropdown();
    click(trigger());

    pressKey('ArrowDown');
    expect(menuOf()).not.toBeNull();

    pressKey('Escape');
    expect(menuOf()).toBeNull();
  });

  test('closes on a mousedown outside and stays open for one inside the menu or on the trigger', () => {
    renderDropdown();
    click(trigger());

    fire(menuOf() as HTMLElement, 'mousedown', 'MouseEvent');
    fire(trigger(), 'mousedown', 'MouseEvent');
    expect(menuOf()).not.toBeNull();

    fire(document.getElementById('outside') as HTMLElement, 'mousedown', 'MouseEvent');
    expect(menuOf()).toBeNull();
  });

  test('stops listening to the document once closed', () => {
    renderDropdown();
    click(trigger());
    pressKey('Escape');
    expect(menuOf()).toBeNull();

    // Neither a key nor an outside click reopens or breaks a closed menu.
    pressKey('Escape');
    fire(document.body, 'mousedown', 'MouseEvent');
    expect(menuOf()).toBeNull();
  });

  test('renders nothing when it has no menu, and no trigger when it has none', () => {
    mounted = mount(
      <Dropdown>
        <DropdownTrigger>
          <button type='button'>Only trigger</button>
        </DropdownTrigger>
      </Dropdown>,
    );
    click(document.querySelector('button') as HTMLElement);
    expect(menuOf()).toBeNull();
    mounted.unmount();

    mounted = mount(
      <Dropdown>
        <DropdownMenu>
          <DropdownItem>Lonely</DropdownItem>
        </DropdownMenu>
      </Dropdown>,
    );
    expect(document.querySelector('button')).toBeNull();
  });

  test('finds its trigger and menu through fragments and skips conditional children', () => {
    mounted = mount(
      <Dropdown>
        <DropdownTrigger>
          <button type='button'>Open</button>
        </DropdownTrigger>
        <>
          {false}
          text
          <DropdownMenu>
            <DropdownItem>Item</DropdownItem>
          </DropdownMenu>
        </>
      </Dropdown>,
    );
    click(trigger());
    expect(menuOf()).not.toBeNull();
  });

  test('lets an item outside a dropdown run without a context', () => {
    const onClick = mock(() => {});
    mounted = mount(<DropdownItem onClick={onClick}>Standalone</DropdownItem>);
    click(document.querySelector('[role="menuitem"]') as HTMLElement);
    expect(onClick).toHaveBeenCalledTimes(1);
  });

  describe('positioning', () => {
    const rects = (element: HTMLElement) =>
      element.getAttribute('role') === 'menu'
        ? { width: 200, height: 100 }
        : { left: 300, top: 300, width: 80, height: 40 };

    test('places the menu under the start of the trigger', () => {
      const restore = stubRects(rects);
      try {
        renderDropdown({ placement: 'bottom-start', offset: 4 });
        click(trigger());
        expect(menuOf()?.style.top).toBe('344px');
        expect(menuOf()?.style.left).toBe('300px');
      } finally {
        restore();
      }
    });

    test('places the menu above the end of the trigger', () => {
      const restore = stubRects(rects);
      try {
        renderDropdown({ placement: 'top-end', offset: 4 });
        click(trigger());
        expect(menuOf()?.style.top).toBe('196px');
        expect(menuOf()?.style.left).toBe('180px');
      } finally {
        restore();
      }
    });

    test('keeps the menu inside the viewport', () => {
      const restore = stubRects((element) =>
        element.getAttribute('role') === 'menu'
          ? { width: 200, height: 100 }
          : { left: 950, top: 740, width: 60, height: 40 },
      );
      try {
        renderDropdown({ placement: 'bottom-start', offset: 4 });
        click(trigger());
        // Past the right edge: pulled back by the padding. Past the bottom: flipped above.
        expect(menuOf()?.style.left).toBe('816px');
        expect(menuOf()?.style.top).toBe('636px');
        mounted?.unmount();

        renderDropdown({ placement: 'top-start', offset: 4 });
        click(trigger());
        expect(menuOf()?.style.top).toBe('636px');
      } finally {
        restore();
      }
    });

    test('flips below the trigger when there is no room above, and clamps to the left edge', () => {
      const restore = stubRects((element) =>
        element.getAttribute('role') === 'menu'
          ? { width: 200, height: 100 }
          : { left: 0, top: 20, width: 60, height: 40 },
      );
      try {
        renderDropdown({ placement: 'top-end', offset: 4 });
        click(trigger());
        expect(menuOf()?.style.top).toBe('64px');
        expect(menuOf()?.style.left).toBe('8px');
      } finally {
        restore();
      }
    });

    test('measures again on resize and scroll while open, and stops after it closes', () => {
      let left = 300;
      const restore = stubRects((element) =>
        element.getAttribute('role') === 'menu'
          ? { width: 200, height: 100 }
          : { left, top: 300, width: 80, height: 40 },
      );
      try {
        renderDropdown();
        click(trigger());
        expect(menuOf()?.style.left).toBe('300px');

        left = 400;
        act(() => {
          dom.window.dispatchEvent(new dom.window.Event('resize'));
        });
        expect(menuOf()?.style.left).toBe('400px');

        left = 500;
        fire(document.body, 'scroll');
        expect(menuOf()?.style.left).toBe('500px');

        pressKey('Escape');
        expect(menuOf()).toBeNull();
      } finally {
        restore();
      }
    });
  });
});
