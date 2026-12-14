import { describe, expect, test } from 'bun:test';
import { Text } from '../../src/components/text';
import { render, renderBothModes } from './render';

describe('Text', () => {
  test('forwards correct structural element', () => {
    const htmlSpan = render(<Text>Default</Text>);
    expect(htmlSpan).toStartWith('<span');

    const htmlP = render(<Text as='p'>Paragraph</Text>);
    expect(htmlP).toStartWith('<p');

    const htmlStrong = render(<Text as='strong'>Bolded string</Text>);
    expect(htmlStrong).toStartWith('<strong');
  });

  test('applies structural styling properties appropriately', () => {
    const html = render(
      <Text truncate size='lg' weight='bold'>
        Label
      </Text>,
    );
    expect(html).toContain('Label');
  });

  test('emits the same class in both color modes, so the color tracks the mode', () => {
    const colors = [undefined, 'primary', 'secondary', 'disabled', 'error', 'success', 'warning', 'info'] as const;
    for (const color of colors) {
      const { light, dark } = renderBothModes(<Text color={color}>Body</Text>);
      expect(dark).toBe(light);
    }
  });

  test('keeps every named tone distinct', () => {
    const colors = ['primary', 'secondary', 'disabled', 'error', 'success', 'warning', 'info'] as const;
    const classes = colors.map((color) => render(<Text color={color}>Body</Text>));
    expect(new Set(classes).size).toBe(colors.length);
  });

  test('passes a custom color through untouched', () => {
    expect(render(<Text color='rebeccapurple'>Body</Text>)).not.toBe(render(<Text color='primary'>Body</Text>));
  });

  test('reads its size, weight and color from the theme custom properties', () => {
    const html = render(
      <Text size={['sm', 'lg']} weight='bold' color='error' align='center'>
        Body
      </Text>,
    );
    expect(html).toContain('class="pui-box pui-text pui-text-body"');
    expect(html).toContain('data-weight="bold"');
    expect(html).toContain('--ui-font-size:var(--fs-sm);--ui-font-size-sm:var(--fs-lg)');
    expect(html).toContain('text-align:center');
    expect(html).toContain('color:var(--color-error)');
    expect(render(<Text weight={'heavy' as 'bold'}>Body</Text>)).toContain('data-weight="regular"');
    expect(render(<Text size={'13px' as 'md'}>Body</Text>)).toContain('font-size:13px');
  });

  test('clamps its lines through a flag and a custom property, over the display and overflow props', () => {
    const html = render(
      <Text lineClamp={2} display='block' overflow='auto'>
        Body
      </Text>,
    );
    expect(html).toContain('data-line-clamp="true"');
    expect(html).toContain('--ui-line-clamp:2');
    expect(html).not.toContain('display:block');
    expect(html).not.toContain('overflow:auto');
    expect(render(<Text truncate>Body</Text>)).toContain('data-truncate="true"');
  });
});
