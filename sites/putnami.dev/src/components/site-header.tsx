import { Link, useT } from '@putnami/web';
import { FIRST_APP_PATH } from '../lib/first-run';
import { TOOLS } from '../lib/tools';
import { SITE_COLORS as C, PAGE_MAX_WIDTH } from '../theme';
import header from './site-header.messages';
import { PutnamiLogo } from './putnami-logo';

export const GITHUB_URL = 'https://github.com/putnami/putnami';

/** The list of posts. English only, like the docs: `/fr/blog` redirects here. */
export const BLOG_PATH = '/blog';

interface NavLink {
  label: string;
  to: string;
  /** Whether the link names the section of the page at `path`. */
  current: (path: string) => boolean;
}

const under = (prefix: string) => (path: string) => path === prefix || path.startsWith(`${prefix}/`);

/**
 * The surfaces, in the order of the design. A surface link takes its name
 * from `lib/tools.ts`, which also names the docs hub cards and the sidebar
 * sections, so the three never disagree. Labs is one link: the main
 * navigation names no page under /docs/labs other than its index
 * (`main-navigation-lists-supported-surfaces` in the spec), and Python is
 * listed in the docs, not here (`python-is-browseable-not-anchored`).
 */
export const NAV_LINKS: NavLink[] = [
  { label: TOOLS['ts'].short, to: '/typescript', current: under('/typescript') },
  { label: TOOLS['go'].short, to: '/go', current: under('/go') },
  { label: TOOLS['tooling'].short, to: '/cli', current: under('/cli') },
  {
    label: 'Docs',
    to: '/docs',
    current: (path) => under('/docs')(path) && !under('/docs/labs')(path) && !under(TOOLS['cloud'].href)(path),
  },
  { label: 'Labs', to: '/docs/labs', current: under('/docs/labs') },
  { label: TOOLS['cloud'].short, to: TOOLS['cloud'].href, current: under(TOOLS['cloud'].href) },
];

/** The GitHub mark (Octicons `mark-github`, MIT). The link around it carries the name. */
function GitHubMark() {
  return (
    <svg width='22' height='22' viewBox='0 0 16 16' fill='currentColor' aria-hidden='true' focusable='false'>
      <path d='M8 0c4.42 0 8 3.58 8 8a8.013 8.013 0 0 1-5.45 7.59c-.4.08-.55-.17-.55-.38 0-.27.01-1.13.01-2.2 0-.75-.25-1.23-.54-1.48 1.78-.2 3.65-.88 3.65-3.95 0-.88-.31-1.59-.82-2.15.08-.2.36-1.02-.08-2.12 0 0-.67-.22-2.2.82-.64-.18-1.32-.27-2-.27-.68 0-1.36.09-2 .27-1.53-1.03-2.2-.82-2.2-.82-.44 1.1-.16 1.92-.08 2.12-.51.56-.82 1.28-.82 2.15 0 3.06 1.86 3.75 3.64 3.95-.23.2-.44.55-.51 1.07-.46.21-1.61.55-2.33-.66-.15-.24-.6-.83-1.23-.82-.67.01-.27.38.01.53.34.19.73.9.82 1.13.16.45.68 1.31 2.69.94 0 .67.01 1.3.01 1.49 0 .21-.15.45-.55.38A7.995 7.995 0 0 1 0 8c0-4.42 3.58-8 8-8Z' />
    </svg>
  );
}

/**
 * The site header. It is static HTML with plain links: it ships no script,
 * scrolls with the page, and wraps its links on a narrow screen. It has the
 * one page width on every page, so it never moves.
 *
 * `path` is the locale-free path of the page.
 */
export function SiteHeader({ path }: { path: string }) {
  const t = useT(header);
  return (
    <header className='t-root' style={{ borderBottom: `1px solid ${C.border}`, background: C.bg }}>
      <nav
        aria-label={t.main()}
        style={{
          maxWidth: PAGE_MAX_WIDTH,
          margin: '0 auto',
          padding: '14px 24px',
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          gap: 28,
        }}
      >
        <Link to='/' aria-label={t.home()} style={{ color: C.white, display: 'flex' }}>
          <PutnamiLogo width={96} height={28} />
        </Link>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 22, flex: '1 1 auto', fontSize: 14, fontWeight: 500 }}>
          {NAV_LINKS.map((link) => (
            <Link
              key={link.to}
              to={link.to}
              className='t-navlink'
              aria-current={link.current(path) ? 'page' : undefined}
            >
              {link.label}
            </Link>
          ))}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 16, fontSize: 14 }}>
          {/* The blog sits with GitHub, outside the surfaces: it is not a product. */}
          <Link
            to={BLOG_PATH}
            className='t-navlink t-navlink-steady'
            aria-current={under(BLOG_PATH)(path) ? 'page' : undefined}
            style={{ fontWeight: 500 }}
          >
            Blog
          </Link>
          <a className='t-navlink' href={GITHUB_URL} aria-label='GitHub' title='GitHub' style={{ display: 'flex' }}>
            <GitHubMark />
          </a>
          <Link
            to={FIRST_APP_PATH}
            style={{
              background: C.accent,
              color: C.bg,
              textDecoration: 'none',
              fontWeight: 600,
              padding: '9px 16px',
            }}
          >
            {t.getStarted()}
          </Link>
        </div>
      </nav>
    </header>
  );
}
