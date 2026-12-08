import type { ReactNode } from 'react';
import { Link, LocaleSwitcher, useT } from '@putnami/web';
import { FIRST_APP_PATH } from '../lib/first-run';
import { TOOLS } from '../lib/tools';
import { SITE_COLORS as C, PAGE_MAX_WIDTH } from '../theme';
import footer from './footer.messages';
import { BLOG_PATH, GITHUB_URL } from './site-header';

/** A footer link: a site path, or an absolute URL. */
interface FooterLink {
  label: string;
  to: string;
}

/** A column of the footer: a title over its links. */
interface FooterColumn {
  title: string;
  links: FooterLink[];
}

function FooterLinkItem({ link }: { link: FooterLink }) {
  return link.to.startsWith('http') ? (
    <a className='t-navlink' href={link.to}>
      {link.label}
    </a>
  ) : (
    <Link className='t-navlink' to={link.to}>
      {link.label}
    </Link>
  );
}

/**
 * The site footer: the same 3 columns on every page (Product, Docs,
 * Community, which also links the blog), then one line with the version,
 * the license, the privacy page and the language. It has the one page width,
 * so it never moves. The product names come from `lib/tools.ts`, like the
 * header's.
 *
 * `release` is the island that shows the latest Putnami version (see
 * app/release-version.island.tsx); the footer itself stays server-rendered.
 */
export const Footer = ({ release }: { release?: ReactNode }) => {
  const t = useT(footer);
  const columns: FooterColumn[] = [
    {
      title: t.product(),
      links: [
        { label: TOOLS['ts'].short, to: '/typescript' },
        { label: TOOLS['go'].short, to: '/go' },
        { label: TOOLS['tooling'].short, to: '/cli' },
        { label: TOOLS['cloud'].short, to: TOOLS['cloud'].href },
      ],
    },
    {
      title: t.docs(),
      links: [
        { label: t.getStarted(), to: FIRST_APP_PATH },
        { label: 'Labs', to: '/docs/labs' },
        { label: t.why(), to: '/docs/why' },
      ],
    },
    {
      title: t.community(),
      links: [
        { label: 'GitHub', to: GITHUB_URL },
        { label: 'Blog', to: BLOG_PATH },
      ],
    },
  ];
  return (
    <footer className='t-root' style={{ borderTop: `1px solid ${C.border}` }}>
      <div style={{ maxWidth: PAGE_MAX_WIDTH, margin: '0 auto', padding: '40px 24px 32px', fontSize: 14 }}>
        <div className='t-footer-cols'>
          {columns.map((column) => (
            <nav key={column.title} aria-label={column.title}>
              <div
                className='t-mono'
                style={{ fontSize: 12, color: C.muted, textTransform: 'lowercase', marginBottom: 14 }}
              >
                {column.title}
              </div>
              <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'grid', gap: 10 }}>
                {column.links.map((link) => (
                  <li key={link.to}>
                    <FooterLinkItem link={link} />
                  </li>
                ))}
              </ul>
            </nav>
          ))}
        </div>
        <div
          className='t-mono'
          style={{
            marginTop: 36,
            paddingTop: 20,
            borderTop: `1px solid ${C.border}`,
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            gap: '8px 20px',
            fontSize: 12,
            color: C.muted,
          }}
        >
          <span>
            {release}
            {t.licensedUnder()} {/* A file, not a page: a plain anchor, so no locale prefix is added. */}
            <a className='t-navlink' href='/LICENSE.md' target='_blank' rel='noopener noreferrer'>
              FSL-1.1-MIT
            </a>
          </span>
          {/* The site measures its own audience without cookies. That is exempt
              from consent, never from telling people about it. */}
          <Link className='t-navlink' to='/privacy'>
            {t.privacy()}
          </Link>
          <LocaleSwitcher label={t.language()}>
            {(locales) => (
              <nav aria-label={t.language()} style={{ display: 'flex', gap: 12 }}>
                {locales.map((locale) => (
                  <a
                    key={locale.locale}
                    className='t-locale'
                    href={locale.href}
                    hrefLang={locale.locale}
                    lang={locale.locale}
                    aria-current={locale.current ? 'page' : undefined}
                  >
                    {locale.label}
                  </a>
                ))}
              </nav>
            )}
          </LocaleSwitcher>
        </div>
      </div>
    </footer>
  );
};
