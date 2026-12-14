import { cssModuleLocalClassNames } from '../css-modules';
import { join } from 'node:path';
import { readFileSync } from 'node:fs';
import { describe, expect, test } from 'bun:test';
import { MarkdownContent } from '../../src/components/markdown-content';
import { render } from './render';

describe('MarkdownContent', () => {
  test('renders the element `as` names, a div by default, with its class before the caller class', () => {
    expect(render(<MarkdownContent className='mine'>x</MarkdownContent>)).toBe(
      '<div class="pui-markdown-content mine">x</div>',
    );
    expect(render(<MarkdownContent as='article'>x</MarkdownContent>)).toBe(
      '<article class="pui-markdown-content">x</article>',
    );
  });

  test('renders children successfully', () => {
    const html = render(
      <MarkdownContent>
        <h1>Heading 1</h1>
        <p>Paragraph</p>
      </MarkdownContent>,
    );

    expect(html).toContain('<h1>Heading 1</h1>');
    expect(html).toContain('<p>Paragraph</p>');
  });

  test('renders code blocks successfully', () => {
    const html = render(
      <MarkdownContent>
        <pre>
          <code>const value = 42;</code>
        </pre>
      </MarkdownContent>,
    );

    expect(html).toContain('<pre>');
    expect(html).toContain('const value = 42;');
  });
});

describe('MarkdownContent styling', () => {
  test("is a div with its own class, before the caller's, forwarding its props", () => {
    const html = render(
      <MarkdownContent className='prose' id='article'>
        <p>Body</p>
      </MarkdownContent>,
    );
    expect(html).toContain('<div id="article" class="pui-markdown-content prose"><p>Body</p></div>');
  });

  test('styles the HTML its renderer injects through global selectors, never through module classes', () => {
    const css = readFileSync(join(import.meta.dir, '../../src/components/markdown-content.module.css'), 'utf8');
    for (const name of [
      'code-wrapper',
      'copy-button',
      'code-group',
      'code-group-tab',
      'mermaid-diagram',
      'mermaid-error',
    ])
      expect(css).toContain(`.${name}`);
    expect(cssModuleLocalClassNames(css)).toEqual(['pui-markdown-content']);
  });
});
