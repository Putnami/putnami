// The shell of the example pages, which wrap themselves in it. The example
// pages are the only files of this project that use @putnami/ui; README.md
// says how to remove this directory and the package together.

import { Container, Flex, Link, ThemeProvider, ThemeToggle } from '@putnami/ui';
import type { ReactNode } from 'react';

export function ExamplesShell({ children }: { children: ReactNode }) {
  return (
    <ThemeProvider>
      <Flex
        as='nav'
        align='center'
        px='lg'
        py='sm'
        style={{ borderBottom: '1px solid var(--color-border)', background: 'var(--color-surface)' }}
      >
        <Flex align='center' style={{ gap: 'var(--space-lg)' }}>
          <Link to='/about'>About</Link>
          <Link to='/guestbook'>Guestbook</Link>
        </Flex>
        <ThemeToggle style={{ marginLeft: 'auto' }} />
      </Flex>
      <Container py='xl'>{children}</Container>
    </ThemeProvider>
  );
}
