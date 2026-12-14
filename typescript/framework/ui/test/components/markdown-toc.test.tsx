import { describe, expect, test } from 'bun:test';
import { MarkdownToc } from '../../src/components/markdown-toc';
import { render } from './render';

describe('MarkdownToc', () => {
  test('renders empty when no items', () => {
    const html = render(<MarkdownToc items={[]} />);
    expect(html).toBe('');
  });

  test('renders list of headings mapped to anchors', () => {
    const items = [
      { id: 'intro', level: 1, text: 'Introduction' },
      { id: 'usage', level: 2, text: 'Usage' },
    ];

    const html = render(<MarkdownToc items={items} />);

    expect(html).toContain('On this page');
    expect(html).toContain('href="#intro"');
    expect(html).toContain('Introduction');
    expect(html).toContain('href="#usage"');
    expect(html).toContain('Usage');
  });
});

describe('MarkdownToc styling', () => {
  test('hides below the large breakpoint and indents each level through a custom property', () => {
    const html = render(
      <MarkdownToc
        className='mine'
        items={[
          { id: 'a', text: 'A', level: 1 },
          { id: 'b', text: 'B', level: 3 },
        ]}
      />,
    );
    expect(html).toContain('class="pui-box pui-markdown-toc mine"');
    expect(html).toContain('data-ui-display-lg=""');
    expect(html).toContain('--ui-toc-depth:0;padding-left:0');
    expect(html).toContain('--ui-toc-depth:2;padding-left:calc(2 * var(--space-md))');
    expect(html).toContain('class="pui-markdown-toc-link"');
    expect(html).not.toContain('data-active');
  });
});
