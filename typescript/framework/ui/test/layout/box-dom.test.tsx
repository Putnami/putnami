import { afterAll, afterEach, beforeAll, describe, expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { createRef } from 'react';
import { HStack } from '../../src/components/stack';
import { Text } from '../../src/components/text';
import { Box } from '../../src/layout/box';
import { Flex } from '../../src/layout/flex';
import { Grid } from '../../src/layout/grid';
import { ThemeProvider } from '../../src/theme/provider';
import { installDom, type Mounted, mount } from '../components/dom';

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

describe('Box in a browser', () => {
  test('forwards its ref to the element it renders, as Flex, Grid and Stack do', () => {
    const box = createRef<HTMLDivElement>();
    const flex = createRef<HTMLDivElement>();
    const grid = createRef<HTMLDivElement>();
    const stack = createRef<HTMLDivElement>();
    mounted = mount(
      <ThemeProvider colorMode='light'>
        <Box ref={box} as='section' p={[2, 4]} />
        <Flex ref={flex} gap={2} />
        <Grid ref={grid} columns={2} />
        <HStack ref={stack} />
      </ThemeProvider>,
    );
    expect(box.current?.tagName).toBe('SECTION');
    expect(box.current?.getAttribute('data-ui-padding-sm')).toBe('');
    expect(box.current?.style.getPropertyValue('--ui-padding-sm')).toBe('1rem');
    expect(flex.current?.style.gap).toBe('0.5rem');
    expect(grid.current?.style.display).toBe('grid');
    expect(stack.current?.style.flexDirection).toBe('row');
  });

  test('renders Text with its classes and inline size', () => {
    mounted = mount(
      <ThemeProvider colorMode='light'>
        <Text as='p' size='lg'>
          Body
        </Text>
      </ThemeProvider>,
    );
    const element = mounted.container.querySelector('p');
    expect(element?.className).toBe('pui-box pui-text pui-text-body');
    expect(element?.style.fontSize).toBe('var(--fs-lg)');
  });
});

describe('a responsive Box in a browser', () => {
  specTest(
    'applies the value of each breakpoint from its width up, through the rules of its stylesheet',
    {
      feature: 'typescript/ui-system',
      requirement: 'responsive-layout',
      check: 'a-responsive-value-applies-from-the-width-of-its-breakpoint',
    },
    () => {
      const css = readFileSync(join(import.meta.dir, '../../src/layout/box.module.css'), 'utf8');
      // The viewport widths around the first breakpoints, and the padding each one gets:
      // the spacing steps 1, 2, 3 and 4 of 0.25rem, which happy-dom computes in pixels.
      const cases = [
        { width: 500, padding: '4px' },
        { width: 640, padding: '8px' },
        { width: 767, padding: '8px' },
        { width: 768, padding: '12px' },
        { width: 1100, padding: '16px' },
      ];
      for (const { width, padding } of cases) {
        const viewport = installDom({ width });
        const style = document.createElement('style');
        style.textContent = css;
        document.head.appendChild(style);
        const box = createRef<HTMLDivElement>();
        const view = mount(
          <ThemeProvider colorMode='light'>
            <Box ref={box} p={[1, 2, 3, 4]} />
          </ThemeProvider>,
        );
        const computed = getComputedStyle(box.current as HTMLDivElement);
        expect({ width, padding: computed.paddingTop }).toEqual({ width, padding });
        expect({ width, padding: computed.paddingLeft }).toEqual({ width, padding });
        view.unmount();
        viewport.restore();
      }
    },
  );
});
