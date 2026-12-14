import { describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { VisuallyHidden } from '../../src/components/visually-hidden';
import { render } from './render';

describe('VisuallyHidden', () => {
  specTest(
    'keeps its words in the accessibility tree',
    {
      feature: 'typescript/ui-system',
      requirement: 'script-free-rendering',
      check: 'visually-hidden-text-stays-in-the-accessibility-tree',
    },
    () => {
      const html = render(<VisuallyHidden>Build failed</VisuallyHidden>);
      expect(html).toMatch(/^<span class="[^"]+">Build failed<\/span>$/);
      expect(html).not.toContain('aria-hidden');
      expect(html).not.toContain('hidden=');
      expect(html).not.toContain('display:none');
    },
  );

  test('forwards DOM props', () => {
    expect(render(<VisuallyHidden id='status-words'>Done</VisuallyHidden>)).toContain('id="status-words"');
  });
});
