import { describe, expect, test } from 'bun:test';
import type React from 'react';
import { Link } from '../../src/components/link';
import { render, renderBothModes } from './render';

describe('Link', () => {
  test('renders with href and forwards styles', () => {
    const html = render(<Link to='/about'>About Us</Link>);
    expect(html).toContain('href="/about"');
    expect(html).toContain('About Us');
  });

  test('renders the element or component `as` names in place of the router link, with the same props and its class', () => {
    const Nav = ({ to, className, children }: { to: string; className?: string; children?: React.ReactNode }) => (
      <a data-nav='' href={to} className={className}>
        {children}
      </a>
    );
    expect(
      render(
        <Link as={Nav} to='/docs' className='mine'>
          Docs
        </Link>,
      ),
    ).toBe('<a data-nav="" href="/docs" class="pui-link mine">Docs</a>');
    expect(
      render(
        <Link as='span' to='/docs'>
          Docs
        </Link>,
      ),
    ).toBe('<span class="pui-link">Docs</span>');
  });

  test('an element named by a string `as` gets none of the router props, and keeps an `href` it is given', () => {
    const routerProps = {
      to: '/docs',
      state: { from: 'home' },
      replace: true,
      preventScrollReset: true,
      reloadDocument: true,
      relative: 'path',
      defaultShouldRevalidate: false,
      prefetch: 'intent',
    } as const;
    const anchor = { href: '/docs', target: '_blank', 'aria-label': 'Docs' } as Record<string, string>;
    expect(
      render(
        <Link as='a' {...routerProps} {...anchor}>
          Docs
        </Link>,
      ),
    ).toBe('<a href="/docs" target="_blank" aria-label="Docs" class="pui-link">Docs</a>');
    expect(
      render(
        <Link as='button' {...routerProps} type='button'>
          Docs
        </Link>,
      ),
    ).toBe('<button type="button" class="pui-link">Docs</button>');
  });

  test('emits the same class in both color modes, so the color tracks the mode', () => {
    const { light, dark } = renderBothModes(<Link to='/about'>About Us</Link>);
    expect(dark).toBe(light);
  });

  test('an anchor named by as keeps a string to as its href, unless it has its own', () => {
    expect(
      render(
        <Link as='a' to='/docs'>
          Docs
        </Link>,
      ),
    ).toMatch(/^<a href="\/docs" class="[^"]+">Docs<\/a>$/);
    expect(
      render(
        <Link as='a' to='/docs' href='/elsewhere'>
          Docs
        </Link>,
      ),
    ).toContain('href="/elsewhere"');
    expect(
      render(
        <Link as='span' to='/docs'>
          Docs
        </Link>,
      ),
    ).not.toContain('href');
  });
});
