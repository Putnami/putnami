import { describe, expect, test } from 'bun:test';
import { Divider } from '../../src/components/divider';
import { render } from './render';

describe('Divider', () => {
  test('renders structural elements with semantic horizontal values', () => {
    const html = render(<Divider orientation='horizontal' variant='dashed' />);
    expect(html).toContain('aria-orientation="horizontal"');
  });

  test('renders vertical orientation', () => {
    const html = render(<Divider orientation='vertical' />);
    expect(html).toContain('aria-orientation="vertical"');
  });

  test('carries its variant as a data attribute and its thickness and color as custom properties', () => {
    const html = render(<Divider variant='dotted' thickness='2px' color='var(--color-primary)' className='mine' />);
    expect(html).toBe(
      '<hr class="pui-divider mine" style="--ui-divider-thickness:2px;--ui-divider-color:var(--color-primary)" data-variant="dotted" aria-orientation="horizontal"/>',
    );
  });
});
