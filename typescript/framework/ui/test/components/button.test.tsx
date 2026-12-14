import { describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { Button } from '../../src/components/button';
import { ButtonLink } from '../../src/components/button-link';
import { render } from './render';

describe('Button', () => {
  specTest(
    'loading state exposes aria-busy and disables interaction',
    {
      feature: 'typescript/ui-system',
      requirement: 'interactive-semantics',
      check: 'a-loading-control-exposes-busy-and-disables-interaction',
    },
    () => {
      const html = render(<Button loading>Submit</Button>);
      expect(html).toContain('aria-busy="true"');
      expect(html).toContain('aria-disabled="true"');
      expect(html).toContain('disabled=""');
    },
  );

  specTest(
    'disabled state sets accessibility attributes',
    {
      feature: 'typescript/ui-system',
      requirement: 'interactive-semantics',
      check: 'a-disabled-control-sets-its-accessibility-attributes',
    },
    () => {
      const html = render(<Button disabled>Submit</Button>);
      expect(html).toContain('aria-disabled="true"');
      expect(html).toContain('disabled=""');
    },
  );

  test('custom type is forwarded', () => {
    const html = render(<Button type='submit'>Submit</Button>);
    expect(html).toContain('type="submit"');
  });
});

describe('ButtonLink', () => {
  specTest(
    'renders an anchor with the look of a button',
    { feature: 'typescript/ui-system', requirement: 'script-free-rendering', check: 'a-link-button-renders-an-anchor' },
    () => {
      const html = render(
        <ButtonLink to='/deployments/new' variant='outline' colorScheme='success' size='sm' leftIcon={<svg />}>
          New deployment
        </ButtonLink>,
      );
      expect(html).toMatch(/^<a href="\/deployments\/new"/);
      expect(html).toContain('data-variant="outline"');
      expect(html).toContain('data-tone="success"');
      expect(html).toContain('data-size="sm"');
      expect(html).toContain('New deployment');
      expect(html).not.toContain('<button');
      expect(html).not.toContain('<script');
    },
  );

  test('shares its class with a button of any tone, size and variant', () => {
    const classOf = (html: string) => html.match(/class="([^"]+)"/)?.[1];
    const a = classOf(render(<ButtonLink to='/'>A</ButtonLink>));
    const b = classOf(
      render(
        <ButtonLink to='/' variant='ghost' colorScheme='error' size='lg' fullWidth rightIcon='→'>
          B
        </ButtonLink>,
      ),
    );
    expect(a).toBe(b);
    expect(classOf(render(<Button>A</Button>))).toBe(
      classOf(
        render(
          <Button variant='link' colorScheme='info' size='sm'>
            B
          </Button>,
        ),
      ),
    );
  });

  test('marks full width only when asked', () => {
    expect(
      render(
        <ButtonLink to='/' fullWidth>
          Wide
        </ButtonLink>,
      ),
    ).toContain('data-full-width="true"');
    expect(render(<ButtonLink to='/'>Narrow</ButtonLink>)).not.toContain('data-full-width');
  });
});

describe('Button module', () => {
  test('keeps the router out of a bundle that renders only Button', () => {
    const source = readFileSync(join(import.meta.dir, '../../src/components/button.tsx'), 'utf8');
    expect(source).not.toContain('@putnami/web');
    expect(source).not.toContain('button-link');
  });

  test('a link button is underlined at rest, not only by its tint', () => {
    const { buttonStyles } =
      require('../../src/components/button.styles') as typeof import('../../src/components/button.styles');
    const link = buttonStyles.styles.slice(buttonStyles.styles.indexOf("&[data-variant='link'] {"));
    expect(link.slice(0, link.indexOf('}'))).toContain('text-decoration: underline;');
  });
});
