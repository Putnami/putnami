import { describe, expect, test } from 'bun:test';
import { Input } from '../../src/components/input';
import { render } from './render';

describe('Input', () => {
  test('renders with placeholder and defaults', () => {
    const html = render(<Input placeholder='Enter text' />);
    expect(html).toContain('placeholder="Enter text"');
  });

  test('handles invalid state aria mapping', () => {
    const html = render(<Input isInvalid />);
    expect(html).toContain('aria-invalid="true"');
  });

  test('handles disabled state', () => {
    const html = render(<Input isDisabled />);
    expect(html).toContain('disabled=""');
  });

  test('renders left and right elements', () => {
    const html = render(<Input leftElement={<span>Left</span>} rightElement={<span>Right</span>} />);
    expect(html).toContain('Left');
    expect(html).toContain('Right');
  });
});

describe('Input styling', () => {
  test("states and layout are data attributes of the wrapper, the class of the field is the caller's to extend", () => {
    const html = render(
      <Input size='lg' variant='flushed' fullWidth isInvalid isDisabled leftElement='L' className='mine' />,
    );
    expect(html).toContain('data-size="lg" data-variant="flushed" data-full-width="" data-invalid="" data-disabled=""');
    expect(html).toContain('data-has-left=""');
    expect(html).not.toContain('data-has-right');
    expect(html).toContain('class="pui-input-field mine"');
    expect(html).toContain('class="pui-input-element" data-position="left"');
    const plain = render(<Input />);
    expect(plain).toContain('data-size="md" data-variant="outline"');
    expect(plain).not.toMatch(/data-(full-width|invalid|disabled)/);
  });
});
