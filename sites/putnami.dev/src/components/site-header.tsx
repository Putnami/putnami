import { Link, useT } from '@putnami/web';
import { SITE_COLORS as C, DOCS_MAX_WIDTH, SITE_MAX_WIDTH } from '../theme';
import header from './site-header.messages';
import { PutnamiLogo } from './putnami-logo';

export const GITHUB_URL = 'https://github.com/putnami/putnami';

interface NavLink {
  label: string;
  to: string;
  /** Whether the link names the section of the page at `path`. */
  current: (path: string) => boolean;
}

const under = (prefix: string) => (path: string) => path === prefix || path.startsWith(`${prefix}/`);

/**
 * The surfaces, in the order of the design. Labs is one link: the main
 * navigation names no page under /docs/labs other than its index
 * (`main-navigation-lists-supported-surfaces` in the spec), and Python is
 * listed in the docs, not here (`python-is-browseable-not-anchored`).
 */
const NAV_LINKS: NavLink[] = [
  { label: 'TypeScript', to: '/typescript', current: under('/typescript') },
  { label: 'Go', to: '/go', current: under('/go') },
  { label: 'CLI', to: '/cli', current: under('/cli') },
  {
    label: 'Docs',
    to: '/docs',
    current: (path) => under('/docs')(path) && !under('/docs/labs')(path) && !under('/docs/platform')(path),
  },
  { label: 'Labs', to: '/docs/labs', current: under('/docs/labs') },
  { label: 'Cloud', to: '/docs/platform', current: under('/docs/platform') },
];

/**
 * The site header. It is static HTML with plain links: it ships no script,
 * scrolls with the page, and wraps its links on a narrow screen.
 *
 * `path` is the locale-free path of the page; `wide` aligns the header with
 * the wider documentation shell.
 */
export function SiteHeader({ path, wide = false }: { path: string; wide?: boolean }) {
  const t = useT(header);
  return (
    <header className='t-root' style={{ borderBottom: `1px solid ${C.border}`, background: C.bg }}>
      <nav
        aria-label={t.main()}
        style={{
          maxWidth: wide ? DOCS_MAX_WIDTH : SITE_MAX_WIDTH,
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
          <a className='t-navlink' href={GITHUB_URL}>
            GitHub
          </a>
          <Link
            to='/docs/getting-started'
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
