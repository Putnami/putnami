import type { ReactNode } from 'react';
import { Link, LocaleSwitcher, useT } from '@putnami/web';
import { SITE_COLORS as C, DOCS_MAX_WIDTH, SITE_MAX_WIDTH } from '../theme';
import footer from './footer.messages';
import { GITHUB_URL } from './site-header';

/** A footer link: a site path, or an absolute URL. */
export interface FooterLink {
  label: string;
  to: string;
}

/** The label and the links of a footer. A page that names its own surface sets them. */
export interface FooterContent {
  label: string;
  links: FooterLink[];
}

// `release` is the island that shows the latest Putnami version (see
// app/release-version.island.tsx); the footer itself stays server-rendered.
export const Footer = ({
  release,
  content,
  wide = false,
}: {
  release?: ReactNode;
  /** The label and the links; the site-wide ones when absent. */
  content?: FooterContent;
  wide?: boolean;
}) => {
  const t = useT(footer);
  const label = content?.label ?? t.label();
  const links = content?.links ?? [
    { label: t.docs(), to: '/docs' },
    { label: 'Labs', to: '/docs/labs' },
    { label: t.why(), to: '/docs/why' },
    { label: t.telemetry(), to: '/docs/concepts/cli-telemetry' },
    { label: 'GitHub', to: GITHUB_URL },
  ];
  return (
    <footer className='t-root' style={{ borderTop: `1px solid ${C.border}` }}>
      <div
        style={{
          maxWidth: wide ? DOCS_MAX_WIDTH : SITE_MAX_WIDTH,
          margin: '0 auto',
          padding: '32px 24px',
          display: 'flex',
          flexWrap: 'wrap',
          gap: 24,
          alignItems: 'center',
          fontSize: 14,
          color: C.muted,
        }}
      >
        <span className='t-mono'>{label}</span>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 20, flex: '1 1 auto', justifyContent: 'flex-end' }}>
          {links.map((link) =>
            link.to.startsWith('http') ? (
              <a key={link.to} className='t-navlink' href={link.to}>
                {link.label}
              </a>
            ) : (
              <Link key={link.to} className='t-navlink' to={link.to}>
                {link.label}
              </Link>
            ),
          )}
        </div>
        <div
          className='t-mono'
          style={{
            flex: '1 1 100%',
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            gap: '8px 20px',
            fontSize: 12,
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
