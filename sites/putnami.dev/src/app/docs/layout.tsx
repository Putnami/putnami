import { layout, Outlet, useLoaderData, useLocation } from '@putnami/web';
import { Box, Flex } from '@putnami/ui';
import { Sidebar } from '../../components/sidebar';
import type { NavItem } from '../../lib/docs/navigation';
import { DOCS_SHELL_WIDTH, DOCS_STICKY_TOP } from '../../theme';
import SearchTriggerIsland from './search-trigger.island';

interface LoaderData {
  navItems: NavItem[];
}

export default layout().render(() => {
  const { navItems } = useLoaderData<LoaderData>();
  // The docs layout is part of the static prerender (it renders inside the
  // build-time StaticRouterProvider), so useLocation resolves to the page's own
  // URL and the active link is baked per static page. The sidebar ships
  // zero JS: no island is needed.
  const { pathname } = useLocation();

  // The /docs hub is the un-blobbed front door: tool cards, not a global tree.
  // It renders full-width; the scoped sidebar only appears once you're inside a
  // tool/section, where local wayfinding is what you actually need.
  const isHub = pathname === '/docs' || pathname === '/docs/';

  // The Labs index is a designed page: it sets its own width and sections.
  if (pathname === '/docs/labs' || pathname === '/docs/labs/') {
    return <Outlet />;
  }

  if (isHub) {
    return (
      <Box as='div' style={{ maxWidth: DOCS_SHELL_WIDTH, margin: '0 auto', padding: '32px 24px 64px' }}>
        <Outlet />
      </Box>
    );
  }

  return (
    <Box as='div' style={{ maxWidth: DOCS_SHELL_WIDTH, margin: '0 auto', padding: '24px 24px 64px' }}>
      <Box mb='lg'>
        <SearchTriggerIsland />
      </Box>
      {/* Below the md breakpoint the rail leaves too little room for the
          page, so the same tree folds into a native disclosure: it opens
          without a script. */}
      <details className='t-docs-tree'>
        <summary>Browse the docs</summary>
        <Sidebar navItems={navItems} currentPath={pathname} />
      </details>
      <Flex flex={1}>
        {/* Sticky rail: pinned near the top of the viewport, scrolling on its
            own when the tree is taller than the viewport instead of scrolling
            away with the page. */}
        <Box
          display={['none', 'none', 'block']}
          height='fit-content'
          position='sticky'
          style={{
            top: DOCS_STICKY_TOP,
            maxHeight: `calc(100vh - ${DOCS_STICKY_TOP}px)`,
            overflowY: 'auto',
            scrollbarWidth: 'thin',
            paddingBottom: 'var(--space-lg)',
            marginRight: 'var(--space-xl)',
          }}
        >
          <Sidebar navItems={navItems} currentPath={pathname} />
        </Box>
        <Box flex={1} className='t-docs-body' style={{ minWidth: 0 }}>
          <Outlet />
        </Box>
      </Flex>
    </Box>
  );
});
