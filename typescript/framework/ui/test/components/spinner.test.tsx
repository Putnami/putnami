import { describe, expect, test } from 'bun:test';
import { Spinner } from '../../src/components/spinner';
import { render } from './render';

describe('Spinner', () => {
  test('renders with status role', () => {
    const html = render(<Spinner size='lg' />);
    expect(html).toContain('role="status"');
    expect(html).toContain('aria-label="Loading"');
  });

  test('forwards arbitrary DOM props (id, data-*) to the root element', () => {
    const html = render(<Spinner id='load-spinner' data-testid='spinner' />);
    expect(html).toContain('id="load-spinner"');
    expect(html).toContain('data-testid="spinner"');
  });

  test('fades in the text color unless it is given a color', () => {
    expect(render(<Spinner />)).not.toContain('data-color');
    const html = render(<Spinner color='var(--color-primary)' size='sm' />);
    expect(html).toContain('data-color=""');
    expect(html).toContain('--ui-spinner-color:var(--color-primary)');
    expect(html).toContain('data-size="sm"');
  });
});
