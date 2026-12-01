import { Link, page, useLoaderData } from '@putnami/web';
import { Box, Breadcrumb, BreadcrumbItem, Flex, Grid, MarkdownRenderer, styled } from '@putnami/ui';
import { BASE_URL, PageMeta } from '../../../components/page-meta';
import { statusLabel, statusMeaning } from '../../../lib/support/catalog';
import { UNCLASSIFIED_LABEL } from '../../../lib/support/languages';
import { DOCS_STICKY_TOP } from '../../../theme';
import CopyMarkdownIsland from './copy-markdown.island';
import DocEnhancerIsland from './doc-enhancer.island';
import DocTocIsland from './doc-toc.island';
import { LabsIndex } from './labs-index';
import type { DocLoaderData, LabsBanner } from './loader';
import type { DocsCrumb } from '../../../lib/docs/navigation';

// Materialize every lock-pinned content bundle before enumerating doc paths.
// The web generate hook runs before the application generate hook, so doing
// this inside the static-path callback makes a cold build complete in one pass.
// Imported lazily via a variable specifier so the server-only filesystem code
// is never pulled into the client page bundle.
const STATIC_PATHS_SERVER_MODULE = '../../../lib/docs/static-paths.server';
async function docsStaticPaths(): Promise<Array<{ '*': string }>> {
  const { getMaterializedDocsPaths } = (await import(
    STATIC_PATHS_SERVER_MODULE
  )) as typeof import('../../../lib/docs/static-paths.server');
  return (await getMaterializedDocsPaths()).map((splat) => ({ '*': splat }));
}

function buildJsonLd(title: string, description: string, path: string[], crumbs: DocsCrumb[]) {
  const pageUrl = `${BASE_URL}/docs/${path.join('/')}`;

  // Only the steps a page answers: a folder without a page has no URL to give.
  const breadcrumbItems = [{ label: 'Docs', href: '/docs' }, ...crumbs]
    .filter((crumb) => crumb.href)
    .map((crumb, index) => ({
      '@type': 'ListItem',
      position: index + 1,
      name: crumb.label,
      item: `${BASE_URL}${crumb.href}`,
    }));

  return {
    '@context': 'https://schema.org',
    '@graph': [
      {
        '@type': 'Article',
        headline: title,
        description,
        url: pageUrl,
        publisher: { '@type': 'Organization', name: 'Putnami', url: BASE_URL },
      },
      {
        '@type': 'BreadcrumbList',
        itemListElement: breadcrumbItems,
      },
    ],
  };
}

// Pre-rendered at build (SSG) and revalidated on the cloud runtime: by TTL and
// when the `docs` tag is revalidated after a docs rebuild. Zero base JS — only
// the doc body (copy buttons, mermaid, code-group tabs) and the TOC scroll-spy
// hydrate as islands.
export default page()
  .static({ paths: docsStaticPaths, revalidate: { seconds: 3600 * 24, tags: ['docs'] } })
  .render(() => {
    const { html, toc, path, crumbs, title, description, labs, labsIndex } = useLoaderData<DocLoaderData>();

    // The Labs index is a designed page. The Markdown that renderLabsPage
    // writes stays its agent-readable form.
    if (labsIndex) {
      return (
        <main className='t-root'>
          <PageMeta
            title={`${title} — Putnami Docs`}
            description={description}
            url={`/docs/${path.join('/')}`}
            type='article'
            jsonLd={buildJsonLd(title, description, path, crumbs)}
          />
          <LabsIndex statuses={labsIndex} />
        </main>
      );
    }

    return (
      <Box as='main'>
        <PageMeta
          title={`${title} — Putnami Docs`}
          description={description}
          url={`/docs/${path.join('/')}`}
          type='article'
          jsonLd={buildJsonLd(title, description, path, crumbs)}
        />
        <Flex mb='lg' alignItems='center' justifyContent='space-between' gap='md' wrap='wrap'>
          <Breadcrumb>
            <BreadcrumbItem>
              <BreadcrumbLink to='/docs'>Docs</BreadcrumbLink>
            </BreadcrumbItem>
            {crumbs.map((crumb, index) => (
              <BreadcrumbItem key={`${index}-${crumb.label}`}>
                {index === crumbs.length - 1 ? (
                  <BreadcrumbCurrent>{crumb.label}</BreadcrumbCurrent>
                ) : crumb.href ? (
                  <BreadcrumbLink to={crumb.href}>{crumb.label}</BreadcrumbLink>
                ) : (
                  <BreadcrumbStep>{crumb.label}</BreadcrumbStep>
                )}
              </BreadcrumbItem>
            ))}
          </Breadcrumb>
          <CopyMarkdownIsland />
        </Flex>

        {labs ? <LabsNotice labs={labs} /> : null}

        <Grid columns={['1fr', '1fr', '1fr', '1fr 260px']} gap='2xl' alignItems='start'>
          {/* Doc body emitted once as static HTML; the enhancer island below
              attaches copy buttons / mermaid / code-group tabs in place. */}
          <MarkdownRenderer html={html} />
          {toc.length > 0 && (
            <TocRail>
              <DocTocIsland items={toc} />
            </TocRail>
          )}
        </Grid>
        <DocEnhancerIsland />
      </Box>
    );
  });

/**
 * The status line of a Labs page. Its words come from the catalog's labels, so
 * the page never states a status the catalog does not give.
 */
function LabsNotice({ labs }: { labs: LabsBanner }) {
  const label = labs.status ? statusLabel(labs.status) : UNCLASSIFIED_LABEL;
  return (
    <Notice role='note' data-labs-status={labs.extension ? (labs.status ?? 'unclassified') : 'several'}>
      <strong>Labs</strong>
      {labs.extension ? (
        <>
          {' · '}
          <strong>{label}</strong>: <code>{labs.extension}</code>. {labs.status
            ? statusMeaning(labs.status)
            : null}{' '}
        </>
      ) : (
        <>: this page lists surfaces that are not stable yet, each with its status. </>
      )}
      <Link to='/docs/support'>What each status means</Link>
    </Notice>
  );
}

const Notice = styled.p`
  margin: 0 0 var(--space-lg);
  padding: var(--space-sm) var(--space-md);
  border-left: 3px solid var(--color-primary);
  border-radius: 0 var(--radius-md) var(--radius-md) 0;
  background: color-mix(in srgb, var(--color-primary) 8%, transparent);
  font-size: var(--fs-sm);
  line-height: 1.6;
  color: var(--color-text);

  code {
    font-family: var(--font-mono);
    font-size: 0.9em;
  }

  a {
    color: var(--color-primary);
  }
`;

const BreadcrumbLink = styled(Link)`
  color: var(--color-text-muted);
  text-decoration: none;
  transition: color var(--transition-fast);

  &:hover {
    color: var(--color-text);
  }
`;

const BreadcrumbStep = styled.span`
  color: var(--color-text-muted);
`;

const BreadcrumbCurrent = styled.span`
  color: var(--color-text);
  font-weight: 500;
`;

/*
 * Sticky rail for the on-this-page TOC. The island host element is a plain
 * block only as tall as its content, so the TOC component's own sticky
 * positioning can never engage inside it — the rail owns stickiness (and
 * independent scrolling for long TOCs) and flattens the nav inside.
 * Hidden below the lg breakpoint, where the grid collapses to one column and
 * the TOC itself is display: none.
 */
const TocRail = styled.aside`
  display: none;

  @media (min-width: 1024px) {
    display: block;
    position: sticky;
    top: ${DOCS_STICKY_TOP}px;
    max-height: calc(100vh - ${DOCS_STICKY_TOP}px);
    overflow-y: auto;
    scrollbar-width: thin;
    padding-bottom: var(--space-lg);
  }

  & nav {
    position: static;
    margin-top: 0;
  }
`;
