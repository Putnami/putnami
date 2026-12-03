import type { ReactNode } from 'react';
import { Link, page, useLocale, useT } from '@putnami/web';
import { PageMeta } from '../components/page-meta';
import { CodeBox, Heading, HeroBand, Kicker, PrimaryLink, Prompt, Section, Text } from '../design/blocks';
import { SITE_COLORS as C } from '../theme';
import CopyCommandIsland from './copy-command.island';
import home from './home.messages';

type HomeKey = keyof (typeof home)['definitions'];

const START_COMMAND = 'bun create @putnami my-app';

const BENCHMARK_ROWS: readonly [HomeKey, number, number, number][] = [
  ['pageMinimal', 223, 2636, 11.8],
  ['pageTable100', 739, 6288, 8.5],
  ['pageTable1000', 3197, 36_183, 11.3],
  ['pageNested', 321, 3231, 10.1],
  ['pageStream', 477, 3182, 6.7],
];

const PAGE_LOADER = `export default loader()
  .params({ id: String })
  .inject({ projectService: ProjectService })
  .handle(async ({ projectService }, ctx) =>
    projectService.getProject(ctx.params.id));`;

const API_ROUTE = `export const GET = endpoint()
  .params({ id: String })
  .inject({ projectService: ProjectService })
  .handle(async (ctx) =>
    ctx.deps.projectService.getProject(ctx.params.id));`;

const DOORS: { name: string; to: string; color: string; line: string; desc: HomeKey; cta: HomeKey }[] = [
  {
    name: 'TypeScript',
    to: '/typescript',
    color: C.accent,
    line: '$ bun create @putnami my-app',
    desc: 'doorTypescript',
    cta: 'exploreTypescript',
  },
  {
    name: 'Go',
    to: '/go',
    color: C.blue,
    line: 'api.Endpoint("GET", "/items/{id}")',
    desc: 'doorGo',
    cta: 'exploreGo',
  },
  {
    name: 'CLI',
    to: '/cli',
    color: C.text,
    line: '$ putnami test --impacted',
    desc: 'doorCli',
    cta: 'exploreCli',
  },
];

const sectionHeading = 'clamp(30px, 4vw, 44px)';

// Pre-rendered at build. The page ships zero base JS; only the start-command copy button hydrates.
export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => {
    const t = useT(home);
    const { locale } = useLocale();
    const text = (key: HomeKey) => (t[key] as () => string)();
    const integer = new Intl.NumberFormat(locale);
    const ratio = new Intl.NumberFormat(locale, { minimumFractionDigits: 1, maximumFractionDigits: 1 });
    return (
      <main className='t-root'>
        <PageMeta
          title={t.metaTitle()}
          description={t.description()}
          url='/'
          jsonLd={{
            '@context': 'https://schema.org',
            '@type': 'WebSite',
            name: 'Putnami',
            url: 'https://putnami.dev',
            description: t.description(),
            publisher: {
              '@type': 'Organization',
              name: 'Putnami',
              url: 'https://putnami.dev',
              logo: { '@type': 'ImageObject', url: 'https://putnami.dev/assets/putnami-logo.png' },
            },
          }}
        />

        <HeroBand
          inner={{
            padding: '80px 24px 64px',
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            textAlign: 'center',
            gap: 22,
          }}
        >
          <Kicker dot>{t.heroKicker()}</Kicker>
          <Heading
            as='h1'
            size='clamp(44px, 7vw, 84px)'
            style={{ lineHeight: 1.02, letterSpacing: '-0.03em', maxWidth: 940 }}
          >
            {t.heroTitle()}
            <br />
            <span style={{ color: C.accent }}>{t.heroTitleAccent()}</span>
          </Heading>
          <Text style={{ fontSize: 20, lineHeight: 1.55, maxWidth: 790 }}>{t.heroLede()}</Text>

          <ul
            className='t-mono'
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              justifyContent: 'center',
              gap: 8,
              margin: '4px 0 0',
              padding: 0,
              listStyle: 'none',
              maxWidth: 940,
              fontSize: 12.5,
              color: C.textSoft,
            }}
          >
            {[t.runtimeCondition(), t.baselineCondition(), t.methodCondition()].map((condition) => (
              <li
                key={condition}
                style={{ border: `1px solid ${C.border}`, background: C.surface, padding: '9px 12px' }}
              >
                {condition}
              </li>
            ))}
          </ul>
          <Text style={{ fontSize: 14, color: C.muted }}>{t.claimScope()}</Text>

          <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'center', gap: 12, marginTop: 6 }}>
            <div
              className='t-mono'
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 12,
                maxWidth: '100%',
                border: `1px solid ${C.accent}`,
                background: C.surface,
                padding: '13px 16px',
                fontSize: 14,
                color: C.text,
              }}
            >
              <Prompt />
              <code style={{ minWidth: 0, overflowWrap: 'anywhere' }}>{START_COMMAND}</code>
              <CopyCommandIsland
                command={START_COMMAND}
                label={t.copyStart()}
                copiedLabel={t.copied()}
                failedLabel={t.copyFailed()}
              />
            </div>
            <PrimaryLink
              to='/docs/frameworks/typescript/getting-started'
              style={{ fontSize: 16, padding: '14px 22px' }}
            >
              {t.getStarted()}
            </PrimaryLink>
          </div>
          <a href='#methodology' style={{ color: C.blue, fontWeight: 600 }}>
            {t.methodologyLink()}
          </a>
        </HeroBand>

        <Section padding='88px 24px 48px'>
          <Kicker style={{ marginBottom: 14 }}>{t.benchmarkKicker()}</Kicker>
          <div id='comparison-title'>
            <Heading size={sectionHeading} style={{ margin: '0 0 16px', maxWidth: 760 }}>
              {t.benchmarkTitle()}
            </Heading>
          </div>
          <Text style={{ margin: '0 0 32px', fontSize: 17, maxWidth: 760 }}>{t.benchmarkLede()}</Text>
          <figure aria-labelledby='comparison-title' style={{ margin: 0 }}>
            <div style={{ border: `1px solid ${C.border}`, padding: '8px 12px 4px' }}>
              <table className='t-btable t-mono' style={{ tableLayout: 'fixed' }}>
                <caption className='t-sr'>{t.comparisonCaption()}</caption>
                <colgroup>
                  <col style={{ width: '34%' }} />
                  <col style={{ width: '22%' }} />
                  <col style={{ width: '22%' }} />
                  <col style={{ width: '22%' }} />
                </colgroup>
                <thead>
                  <tr>
                    <th scope='col'>{t.pageColumn()}</th>
                    <th scope='col' className='t-hi'>
                      {t.putnamiColumn()}
                    </th>
                    <th scope='col'>{t.nextColumn()}</th>
                    <th scope='col'>{t.ratioColumn()}</th>
                  </tr>
                </thead>
                <tbody>
                  {BENCHMARK_ROWS.map(([label, putnamiCpu, nextCpu, ratioValue]) => (
                    <tr key={label}>
                      <th scope='row'>{text(label)}</th>
                      <td className='t-hi'>{integer.format(putnamiCpu)}</td>
                      <td className='t-lo'>{integer.format(nextCpu)}</td>
                      <td>{ratio.format(ratioValue)}×</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <figcaption style={{ color: C.muted, fontSize: 13, marginTop: 12 }}>{t.comparisonCaption()}</figcaption>
          </figure>
        </Section>

        <div id='methodology'>
          <Section padding='48px 24px 64px'>
            <div style={{ borderLeft: `3px solid ${C.blue}`, background: C.surface, padding: '28px 30px' }}>
              <Kicker style={{ marginBottom: 12 }}>{t.methodologyKicker()}</Kicker>
              <Heading size='clamp(26px, 3.2vw, 36px)' style={{ marginBottom: 16 }}>
                {t.methodologyTitle()}
              </Heading>
              <Text style={{ maxWidth: 840 }}>{t.methodologyBody()}</Text>
              <Text style={{ maxWidth: 840, marginTop: 8 }}>{t.methodologyRounds()}</Text>
              <Text style={{ maxWidth: 840, marginTop: 8 }}>{t.methodologyCoverage()}</Text>
            </div>
          </Section>
        </div>

        <Section padding='72px 24px 48px'>
          <Kicker style={{ marginBottom: 14 }}>{t.fullstackKicker()}</Kicker>
          <Heading size={sectionHeading} style={{ margin: '0 0 16px', maxWidth: 760 }}>
            {t.fullstackTitle()}
          </Heading>
          <Text style={{ margin: '0 0 36px', fontSize: 17, maxWidth: 760 }}>{t.fullstackLede()}</Text>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 20 }}>
            <CodeCard label={t.pageLoader()} code={PAGE_LOADER} />
            <CodeCard label={t.apiRoute()} code={API_ROUTE} />
          </div>
          <div className='t-mono' style={{ marginTop: 16, color: C.accent, fontSize: 13 }}>
            {t.sharedService()}
          </div>
        </Section>

        <Section padding='72px 24px 48px'>
          <Kicker style={{ marginBottom: 14 }}>{t.systemKicker()}</Kicker>
          <Heading size={sectionHeading} style={{ margin: '0 0 16px', maxWidth: 760 }}>
            {t.systemTitle()}
          </Heading>
          <Text style={{ margin: '0 0 36px', fontSize: 17, maxWidth: 760 }}>{t.systemLede()}</Text>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 20 }}>
            <ProofCard kicker={t.goService()} title='service/service.go'>
              <CodeBox style={{ fontSize: 13, lineHeight: 1.9, overflowX: 'auto', whiteSpace: 'pre' }}>
                <div style={{ color: C.red }}>{'- Price int64  `json:"price"`'}</div>
                <div style={{ color: C.green }}>{'+ Amount int64 `json:"amount"`'}</div>
              </CodeBox>
            </ProofCard>
            <ProofCard kicker={t.typescriptCaller()} title='consumer-ts · putnami build'>
              <CodeBox style={{ fontSize: 13, lineHeight: 1.9, overflowX: 'auto', whiteSpace: 'pre-wrap' }}>
                <div>
                  price: item.<span style={{ textDecoration: `underline wavy ${C.red}` }}>price</span>
                </div>
                <div style={{ color: C.red }}>error: Property 'price' does not exist on type 'Item'.</div>
              </CodeBox>
            </ProofCard>
          </div>
        </Section>

        <Section padding='72px 24px 48px'>
          <Kicker style={{ marginBottom: 14 }}>{t.doorsKicker()}</Kicker>
          <Heading size={sectionHeading} style={{ margin: '0 0 40px' }}>
            {t.doorsTitle()}
          </Heading>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 20 }}>
            {DOORS.map((door) => (
              <Link
                key={door.name}
                to={door.to}
                data-door={door.name}
                style={{
                  flex: '1 1 320px',
                  minWidth: 0,
                  textDecoration: 'none',
                  color: C.text,
                  border: `1px solid ${C.border}`,
                  borderTop: `3px solid ${door.color}`,
                  padding: 28,
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 14,
                  background: C.bg,
                }}
              >
                <span className='t-mono' style={{ fontSize: 13, color: C.muted }}>
                  putnami / {door.name.toLowerCase()}
                </span>
                <span style={{ fontSize: 30, fontWeight: 700, letterSpacing: '-0.02em' }}>{door.name}</span>
                <span style={{ color: C.textSoft, lineHeight: 1.6 }}>{text(door.desc)}</span>
                <span className='t-mono' style={{ fontSize: 13, color: C.muted, marginTop: 8 }}>
                  {door.line}
                </span>
                <span style={{ color: door.color, fontWeight: 600, marginTop: 'auto' }}>{text(door.cta)}</span>
              </Link>
            ))}
          </div>
        </Section>

        <Section padding='56px 24px 40px'>
          <div style={{ border: `1px solid ${C.border}`, background: C.surface, padding: 32 }}>
            <Kicker style={{ marginBottom: 12 }}>{t.deployKicker()}</Kicker>
            <Heading size='clamp(26px, 3.2vw, 36px)' style={{ marginBottom: 14 }}>
              {t.deployTitle()}
            </Heading>
            <Text style={{ maxWidth: 800 }}>{t.deployLede()}</Text>
          </div>
        </Section>

        <Section padding='56px 24px 96px'>
          <div
            style={{
              border: `1px solid ${C.border}`,
              background: C.surface,
              padding: 48,
              display: 'flex',
              flexWrap: 'wrap',
              gap: 28,
              alignItems: 'center',
              justifyContent: 'space-between',
            }}
          >
            <div style={{ flex: '1 1 420px', minWidth: 0 }}>
              <Heading size='clamp(28px, 3.4vw, 38px)'>{t.ctaTitle()}</Heading>
              <Text style={{ marginTop: 12 }}>{t.ctaLede()}</Text>
            </div>
            <PrimaryLink to='/docs/frameworks/typescript/getting-started' style={{ padding: '13px 20px' }}>
              {t.ctaButton()}
            </PrimaryLink>
          </div>
        </Section>
      </main>
    );
  });

function CodeCard({ label, code }: { label: string; code: string }) {
  return (
    <article style={{ flex: '1 1 420px', minWidth: 0 }}>
      <div className='t-mono' style={{ color: C.accent, fontSize: 13, marginBottom: 10 }}>
        {label}
      </div>
      <CodeBox style={{ height: '100%', boxSizing: 'border-box' }}>
        <pre style={{ margin: 0, fontSize: 12.5, lineHeight: 1.8, whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
          <code>{code}</code>
        </pre>
      </CodeBox>
    </article>
  );
}

function ProofCard({ kicker, title, children }: { kicker: string; title: string; children: ReactNode }) {
  return (
    <article
      style={{
        flex: '1 1 420px',
        minWidth: 0,
        border: `1px solid ${C.border}`,
        background: C.surface,
        padding: 28,
        display: 'flex',
        flexDirection: 'column',
        gap: 16,
      }}
    >
      <div className='t-mono' style={{ fontSize: 13, color: C.accent }}>
        {kicker}
      </div>
      <Heading as='h3' size='20px' style={{ letterSpacing: '-0.01em' }}>
        {title}
      </Heading>
      {children}
    </article>
  );
}
