import { describe, expect, test } from 'bun:test';
import { Breadcrumb, BreadcrumbItem, BreadcrumbLink } from '../../src/components/breadcrumb';
import { render } from './render';

describe('Breadcrumb', () => {
  test('renders navigation structure with separator', () => {
    const html = render(
      <Breadcrumb separator='/'>
        <BreadcrumbItem>
          <BreadcrumbLink href='/home'>Home</BreadcrumbLink>
        </BreadcrumbItem>
        <BreadcrumbItem isCurrentPage>
          <BreadcrumbLink isCurrentPage>Current</BreadcrumbLink>
        </BreadcrumbItem>
      </Breadcrumb>,
    );

    expect(html).toContain('aria-label="Breadcrumb"');
    expect(html).toContain('href="/home"');

    // The current page link should have aria-current
    expect(html).toContain('aria-current="page"');

    // Custom string separator
    expect(html).toContain('/');
  });
});

describe('Breadcrumb styling', () => {
  test('spaces its items inline and marks the current page link', () => {
    const html = render(
      <Breadcrumb spacing='1rem'>
        <BreadcrumbItem>
          <BreadcrumbLink href='/' className='mine'>
            Home
          </BreadcrumbLink>
        </BreadcrumbItem>
        <BreadcrumbItem>
          <BreadcrumbLink isCurrentPage>Page</BreadcrumbLink>
        </BreadcrumbItem>
      </Breadcrumb>,
    );
    expect(html).toContain('<ol class="pui-breadcrumb-list" style="gap:1rem">');
    expect(html).toContain('class="pui-breadcrumb-link mine"');
    expect(html).toMatch(/<a class="pui-breadcrumb-link" data-current="" aria-current="page"/);
    expect(html.match(/data-current/g)).toHaveLength(1);
  });
});
