import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, jest, spyOn, test } from 'bun:test';
import { act } from 'react';
import { ToastProvider, type ToastOptions, useToast } from '../../src/components/toast';
import { click, installDom, type Mounted, mount } from './dom';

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

type Api = ReturnType<typeof useToast>;

/** Mounts a provider and returns a getter of the toast API a child received. */
function renderProvider(defaultPosition?: 'top' | 'bottom-left') {
  let api: Api | undefined;
  function Probe() {
    api = useToast();
    return null;
  }
  mounted = mount(
    <ToastProvider defaultPosition={defaultPosition}>
      <Probe />
    </ToastProvider>,
  );
  return {
    toast: (options: ToastOptions) => {
      let id = '';
      act(() => {
        id = (api as Api).toast(options);
      });
      return id;
    },
    closeToast: (id: string) =>
      act(() => {
        (api as Api).closeToast(id);
      }),
    closeAll: () =>
      act(() => {
        (api as Api).closeAll();
      }),
  };
}

const alerts = (): HTMLElement[] => [...document.querySelectorAll<HTMLElement>('[role="alert"]')];
const advance = (ms: number) =>
  act(() => {
    jest.advanceTimersByTime(ms);
  });

describe('Toast in a DOM', () => {
  test('renders nothing until a toast is added', () => {
    renderProvider();
    expect(alerts()).toHaveLength(0);
  });

  test('adds a toast with its title, description and status', () => {
    const { toast } = renderProvider();
    const id = toast({ title: 'Saved', description: 'Your changes are live', status: 'success' });

    expect(id).toMatch(/^toast-\d+$/);
    expect(alerts()).toHaveLength(1);
    expect(alerts()[0]?.textContent).toContain('Saved');
    expect(alerts()[0]?.textContent).toContain('Your changes are live');
    expect(alerts()[0]?.getAttribute('data-tone')).toBe('success');
  });

  test('groups toasts by screen position, and flags a leaving toast for its exit animation', () => {
    const { toast } = renderProvider();
    toast({ title: 'Here', duration: 1000 });
    toast({ title: 'There', position: 'bottom-left', duration: 0 });

    const containers = [...document.querySelectorAll<HTMLElement>('.pui-toast-container')];
    expect(containers.map((container) => container.getAttribute('data-position'))).toEqual([
      'top-right',
      'bottom-left',
    ]);
    expect(alerts().map((alert) => alert.className)).toEqual(['pui-toast pui-tone', 'pui-toast pui-tone']);
    expect(alerts()[0]?.hasAttribute('data-exiting')).toBe(false);

    advance(1000);
    expect(alerts()[0]?.hasAttribute('data-exiting')).toBe(true);
    expect(alerts()[1]?.hasAttribute('data-exiting')).toBe(false);
  });

  test('defaults to an info toast and omits an empty title or description', () => {
    const { toast } = renderProvider();
    toast({ title: 'Only a title' });

    expect(alerts()[0]?.getAttribute('data-tone')).toBe('info');
    expect(alerts()[0]?.textContent).toBe('InfoOnly a titleClose');
  });

  test('gives every status its own icon', () => {
    const { toast } = renderProvider();
    for (const status of ['info', 'success', 'warning', 'error'] as const) toast({ status, duration: 0 });
    const icons = alerts().map((alert) => alert.querySelector('title')?.textContent);
    expect(icons).toEqual(['Info', 'Success', 'Warning', 'Error']);
  });

  test('dismisses itself after its duration, through the exit animation', () => {
    const { toast } = renderProvider();
    toast({ title: 'Soon gone', duration: 1000 });

    advance(999);
    expect(alerts()).toHaveLength(1);

    advance(1);
    // The toast is leaving but still rendered until the exit animation ends.
    expect(alerts()).toHaveLength(1);

    advance(200);
    expect(alerts()).toHaveLength(0);
  });

  test('dismisses after five seconds by default', () => {
    const { toast } = renderProvider();
    toast({ title: 'Default' });
    advance(4999);
    expect(alerts()).toHaveLength(1);
    advance(1 + 200);
    expect(alerts()).toHaveLength(0);
  });

  test('stays until closed when its duration is zero', () => {
    const { toast } = renderProvider();
    toast({ title: 'Sticky', duration: 0 });
    advance(60_000);
    expect(alerts()).toHaveLength(1);
  });

  test('closes from its close button', () => {
    const { toast } = renderProvider();
    toast({ title: 'Closable', duration: 0 });

    click(document.querySelector('[aria-label="Close"]') as HTMLElement);
    advance(200);
    expect(alerts()).toHaveLength(0);
  });

  test('has no close button when it is not closable', () => {
    const { toast } = renderProvider();
    toast({ title: 'Locked', duration: 0, isClosable: false });
    expect(document.querySelector('[aria-label="Close"]')).toBeNull();
  });

  test('closes one toast by id and leaves the others', () => {
    const { toast, closeToast } = renderProvider();
    const first = toast({ title: 'First', duration: 0 });
    toast({ title: 'Second', duration: 0 });

    closeToast(first);
    advance(200);
    expect(alerts().map((alert) => alert.textContent)).toEqual([expect.stringContaining('Second')]);
  });

  test('closes every toast at once', () => {
    const { toast, closeAll } = renderProvider();
    toast({ title: 'One', duration: 0 });
    toast({ title: 'Two', duration: 0, position: 'bottom-left' });
    expect(alerts()).toHaveLength(2);

    closeAll();
    advance(200);
    expect(alerts()).toHaveLength(0);
  });

  test('groups toasts by position, with the provider default for those that name none', () => {
    const { toast } = renderProvider('bottom-left');
    toast({ title: 'Default place', duration: 0 });
    toast({ title: 'Also default', duration: 0 });
    toast({ title: 'Elsewhere', duration: 0, position: 'top' });

    const containers = new Set(alerts().map((alert) => alert.parentElement));
    expect(containers.size).toBe(2);
    expect([...containers].map((container) => container?.querySelectorAll('[role="alert"]').length).sort()).toEqual([
      1, 2,
    ]);
  });

  test('renders a toast in each of the six positions', () => {
    const { toast } = renderProvider();
    for (const position of ['top', 'top-right', 'top-left', 'bottom', 'bottom-right', 'bottom-left'] as const) {
      toast({ title: position, duration: 0, position });
    }
    expect(new Set(alerts().map((alert) => alert.parentElement)).size).toBe(6);
  });

  test('throws when a component uses the toast outside a provider', () => {
    function Orphan() {
      useToast();
      return null;
    }
    // React logs the error it rethrows.
    const logged = spyOn(console, 'error').mockImplementation(() => {});
    try {
      expect(() => {
        mounted = mount(<Orphan />);
      }).toThrow('useToast must be used within a ToastProvider');
    } finally {
      logged.mockRestore();
    }
  });
});
