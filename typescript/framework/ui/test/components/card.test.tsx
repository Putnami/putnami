import { describe, expect, test } from 'bun:test';
import { Card, CardBody, CardFooter, CardHeader } from '../../src/components/card';
import { render } from './render';

describe('Card', () => {
  test('renders card subcomponents', () => {
    const html = render(
      <Card variant='outline'>
        <CardHeader>Header Content</CardHeader>
        <CardBody>Body Content</CardBody>
        <CardFooter>Footer Content</CardFooter>
      </Card>,
    );

    expect(html).toContain('Header Content');
    expect(html).toContain('Body Content');
    expect(html).toContain('Footer Content');
  });

  test('carries its variant as a data attribute and lets its Box props win over its own look', () => {
    const html = render(
      <Card variant='filled' p={4}>
        Body
      </Card>,
    );
    expect(html).toStartWith('<div data-variant="filled" class="pui-box pui-card" style="padding:1rem">');
    expect(render(<CardBody>Body</CardBody>)).toBe('<div class="pui-box pui-card-body">Body</div>');
  });
});
