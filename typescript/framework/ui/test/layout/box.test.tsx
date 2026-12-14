import { describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import type React from 'react';
import { Box } from '../../src/layout/box';
import { render, renderBothModes } from '../components/render';

describe('Box', () => {
  test('writes the same inline style in both color modes for a tone shade, so the color follows the mode', () => {
    for (const bg of ['error.light', 'success.dark', 'secondary.light', 'error.500', 'primary.50', 'gray.200']) {
      const { light, dark } = renderBothModes(<Box bg={bg}>Content</Box>);
      expect({ bg, html: dark }).toEqual({ bg, html: light });
    }
  });

  test('writes the same inline style in both color modes for a text color', () => {
    const { light, dark } = renderBothModes(<Box color='warning.dark'>Content</Box>);
    expect(dark).toBe(light);
  });

  test('keeps a raw color value as written', () => {
    const { light } = renderBothModes(<Box bg='#123456'>Content</Box>);
    expect(light).toContain('Content');
  });

  test('gives different tokens different inline styles', () => {
    const { light: a } = renderBothModes(<Box bg='error.light'>Content</Box>);
    const { light: b } = renderBothModes(<Box bg='error.dark'>Content</Box>);
    expect(a).not.toBe(b);
  });
});

/** The inline style of the first element of `html`, property by property. */
function styleOf(html: string): Record<string, string> {
  const style = html.match(/style="([^"]*)"/)?.[1] ?? '';
  return Object.fromEntries(
    style
      .split(';')
      .filter(Boolean)
      .map((declaration) => {
        const colon = declaration.indexOf(':');
        return [declaration.slice(0, colon), declaration.slice(colon + 1)];
      }),
  );
}

/** The `data-ui-*` flags of the first element of `html`, in order. */
function flagsOf(html: string): string[] {
  const tag = html.slice(0, html.indexOf('>'));
  return [...tag.matchAll(/ (data-ui-[\w-]+)=""/g)].map(([, flag]) => flag as string);
}

const FEATURE = 'typescript/ui-system';

describe('Box responsive props', () => {
  specTest(
    'maps the first entry to the base and the later ones, in order, to the breakpoints',
    {
      feature: FEATURE,
      requirement: 'responsive-layout',
      check: 'box-maps-array-entries-to-the-base-and-the-breakpoints',
    },
    () => {
      const html = render(<Box p={['8px', '16px', '24px', '32px', '40px', '48px']}>x</Box>);
      expect(flagsOf(html)).toEqual([
        'data-ui-padding',
        'data-ui-padding-sm',
        'data-ui-padding-md',
        'data-ui-padding-lg',
        'data-ui-padding-xl',
        'data-ui-padding-xxl',
      ]);
      expect(styleOf(html)).toEqual({
        '--ui-padding': '8px',
        '--ui-padding-sm': '16px',
        '--ui-padding-md': '24px',
        '--ui-padding-lg': '32px',
        '--ui-padding-xl': '40px',
        '--ui-padding-xxl': '48px',
      });
    },
  );

  specTest(
    'skips a null entry',
    { feature: FEATURE, requirement: 'responsive-layout', check: 'box-skips-a-null-entry' },
    () => {
      const html = render(<Box width={['100%', null as unknown as string, '50%']}>x</Box>);
      expect(flagsOf(html)).toEqual(['data-ui-width', 'data-ui-width-md']);
      expect(styleOf(html)).toEqual({ '--ui-width': '100%', '--ui-width-md': '50%' });
    },
  );

  specTest(
    'ignores the entries past the last breakpoint',
    { feature: FEATURE, requirement: 'responsive-layout', check: 'box-ignores-entries-past-the-last-breakpoint' },
    () => {
      const html = render(<Box display={['none', 'block', 'block', 'block', 'block', 'flex', 'grid']}>x</Box>);
      expect(flagsOf(html)).toHaveLength(6);
      expect(styleOf(html)['--ui-display-xxl']).toBe('flex');
      expect(html).not.toContain('grid');
    },
  );

  test('writes a scalar as an inline declaration, with no flag', () => {
    const html = render(
      <Box m={4} px='lg' width='10rem' maxWidth={480} display='flex' zIndex={0} flex={1} flexShrink={0}>
        x
      </Box>,
    );
    expect(flagsOf(html)).toEqual([]);
    expect(styleOf(html)).toEqual({
      margin: '1rem',
      'padding-inline': '1.5rem',
      width: '10rem',
      'max-width': '480px',
      display: 'flex',
      'z-index': '0',
      flex: '1',
      'flex-shrink': '0',
    });
  });

  test('writes a number for a length in pixels, inline and in a responsive slot, and leaves a unitless number as is', () => {
    const html = render(
      <Box width={24} height={[16, 32]} top={8} fontSize={14} borderRadius={4} zIndex={2} flexGrow={1}>
        x
      </Box>,
    );
    expect(styleOf(html)).toEqual({
      width: '24px',
      '--ui-height': '16px',
      '--ui-height-sm': '32px',
      top: '8px',
      'font-size': '14px',
      'border-radius': '4px',
      'z-index': '2',
      'flex-grow': '1',
    });
  });

  test('resolves spacing, color and radius tokens against the theme', () => {
    const html = render(
      <Box p={[2, 'md']} bg='surface' color='text.secondary' borderRadius='md' border='1px solid'>
        x
      </Box>,
    );
    expect(styleOf(html)).toEqual({
      '--ui-padding': '0.5rem',
      '--ui-padding-sm': '1rem',
      'background-color': 'var(--color-surface)',
      color: 'var(--color-text-muted)',
      border: '1px solid',
      'border-radius': '0.375rem',
    });
  });

  test('skips a falsy scalar, as an unset prop', () => {
    expect(
      render(
        <Box m={0} p='' top={0}>
          x
        </Box>,
      ),
    ).toBe(render(<Box>x</Box>));
  });

  test('puts a value beside a responsive overlapping property in the base slot, so the stylesheet orders them', () => {
    const html = render(
      <Box m={2} mt={[1, 3]} p={4}>
        x
      </Box>,
    );
    expect(flagsOf(html)).toEqual(['data-ui-margin', 'data-ui-margin-top', 'data-ui-margin-top-sm']);
    expect(styleOf(html)).toEqual({
      '--ui-margin': '0.5rem',
      '--ui-margin-top': '0.25rem',
      '--ui-margin-top-sm': '0.75rem',
      padding: '1rem',
    });
  });
});

describe('Box element', () => {
  test('renders the element `as` names, with its class before the caller class and the caller style last', () => {
    const html = render(
      <Box as='section' className='mine' style={{ padding: '1px' }} p={4} title='s' aria-label='Section'>
        x
      </Box>,
    );
    expect(html).toStartWith('<section');
    expect(html).toContain('class="pui-box mine"');
    expect(html).toContain('title="s"');
    expect(html).toContain('aria-label="Section"');
    expect(styleOf(html)).toEqual({ padding: '1px' });
  });

  test('forwards the attributes an svg or a button takes, and keeps transient `$` props off the DOM', () => {
    const svg = render(<Box as='svg' viewBox='0 0 24 24' fill='none' {...{ $isActive: true }} />);
    expect(svg).toStartWith('<svg');
    expect(svg).toContain('viewBox="0 0 24 24"');
    expect(svg).toContain('fill="none"');
    expect(svg).not.toContain('isActive');
    expect(render(<Box as='button' type='button' />)).toContain('type="button"');
  });

  test('writes a single width and height as attributes too on an element they size, such as an img or an svg', () => {
    for (const tag of ['img', 'svg'] as const) {
      const html = render(<Box as={tag} width={24} height='16' />);
      expect(html).toStartWith(`<${tag}`);
      expect(html).toContain(' width="24"');
      expect(html).toContain(' height="16"');
      expect(styleOf(html)).toEqual({ width: '24px', height: '16' });
    }
    const responsive = render(<Box as='img' width={[24, 48]} />);
    expect(responsive).not.toContain(' width="');
    const div = render(<Box width={24} height={16} />);
    expect(div).not.toContain(' width="');
    expect(div).not.toContain(' height="');
  });

  test('renders a component `as` names with the class and style', () => {
    const Tag = ({ className, children }: { className?: string; children?: React.ReactNode }) => (
      <mark className={className}>{children}</mark>
    );
    expect(render(<Box as={Tag}>x</Box>)).toBe('<mark class="pui-box">x</mark>');
  });
});
