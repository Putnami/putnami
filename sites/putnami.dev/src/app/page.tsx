import type { ReactNode } from 'react';
import { Link, page, useLocale, useT } from '@putnami/web';
import { PageMeta } from '../components/page-meta';
import { CodeBox, Heading, HeroBand, Kicker, PrimaryLink, Prompt, Section, Text } from '../design/blocks';
import { FIRST_APP_PATH, INSTALL } from '../lib/first-run';
import { SITE_COLORS as C } from '../theme';
import CopyCommandIsland from './copy-command.island';
import { API_COMPARISON, ratioOf, SSR_BENCHMARK, summarize } from './home.benchmark';
import home from './home.messages';

type HomeKey = keyof (typeof home)['definitions'];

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
    line: '$ putnami init webapp',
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

// Pre-rendered at build. The page ships zero base JS; only the copy buttons hydrate.
export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => {
    const t = useT(home);
    const { locale } = useLocale();
    const text = (key: HomeKey) => (t[key] as () => string)();
    const integer = new Intl.NumberFormat(locale);
    const ratio = new Intl.NumberFormat(locale, { minimumFractionDigits: 1, maximumFractionDigits: 1 });
    const { subject, baseline, rows } = SSR_BENCHMARK;
    const summary = summarize(rows);
    const range = { min: ratio.format(summary.min), max: ratio.format(summary.max) };
    // The headline rounds the measured median down: it never claims more than the run measured.
    const headline = { median: integer.format(Math.floor(summary.median)) };
    const twoDecimals = new Intl.NumberFormat(locale, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
    const versions = {
      subject: `${subject.name} ${subject.version}`,
      subjectRuntime: subject.runtime,
      baseline: `${baseline.name} ${baseline.version}`,
      baselineRouter: baseline.router,
      baselineRuntime: baseline.runtime,
    };
    const install = <InstallCommand label={t.copyInstall()} copiedLabel={t.copied()} failedLabel={t.copyFailed()} />;

    return (
      <main className='t-root'>
        <PageMeta
          title={t.metaTitle(headline)}
          description={t.description(headline)}
          url='/'
          jsonLd={{
            '@context': 'https://schema.org',
            '@type': 'WebSite',
            name: 'Putnami',
            url: 'https://putnami.dev',
            description: t.description(headline),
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
            padding: '72px 24px 56px',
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
            size='clamp(40px, 7vw, 84px)'
            style={{ lineHeight: 1.02, letterSpacing: '-0.03em', maxWidth: 940 }}
          >
            {t.heroTitle()}
            <br />
            <span style={{ color: C.accent }}>{t.heroTitleAccent(headline)}</span>
          </Heading>
          <Text style={{ fontSize: 'clamp(17px, 2.2vw, 20px)', lineHeight: 1.55, maxWidth: 760 }}>
            {t.heroLede(range)}
          </Text>

          <div
            data-install
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              justifyContent: 'center',
              alignItems: 'stretch',
              gap: 12,
              marginTop: 8,
              maxWidth: '100%',
            }}
          >
            {install}
            <PrimaryLink to={FIRST_APP_PATH} style={{ fontSize: 16, padding: '14px 22px', alignSelf: 'center' }}>
              {t.getStarted()}
            </PrimaryLink>
          </div>
          <div className='t-mono' style={{ fontSize: 12.5, color: C.muted, marginTop: -8 }}>
            <span className='t-sr'>{t.installLabel()}: </span>
            {t.installNote()}
          </div>

          <p style={{ margin: '10px 0 0', fontSize: 13, color: C.muted, maxWidth: 760, lineHeight: 1.6 }}>
            {t.heroConditions(versions)}{' '}
            <a href={SSR_BENCHMARK.source} style={{ color: C.blue, fontWeight: 600, whiteSpace: 'nowrap' }}>
              {t.methodologyLink()}
            </a>
          </p>
        </HeroBand>

        <Section padding='88px 24px 48px'>
          <Kicker style={{ marginBottom: 14 }}>{t.benchmarkKicker()}</Kicker>
          <div id='comparison-title'>
            <Heading size={sectionHeading} style={{ margin: '0 0 16px', maxWidth: 820 }}>
              {t.benchmarkTitle(range)}
            </Heading>
          </div>
          <Text style={{ margin: '0 0 28px', fontSize: 17, maxWidth: 760 }}>{t.benchmarkLede()}</Text>

          <dl style={{ display: 'flex', flexWrap: 'wrap', gap: 12, margin: '0 0 28px' }} aria-label={t.statsLabel()}>
            <Stat label={t.medianLabel()} value={`${ratio.format(summary.median)}×`} accent />
            <Stat label={t.rangeLabel()} value={`${range.min}–${range.max}×`} />
            <Stat label={t.pagesLabel()} value={integer.format(rows.length)} />
          </dl>

          <figure aria-labelledby='comparison-title' style={{ margin: 0 }}>
            <div
              aria-hidden='true'
              data-bars
              style={{ border: `1px solid ${C.border}`, padding: '8px 20px', display: 'grid', gap: 0 }}
            >
              <Legend subject={subject.name} baseline={baseline.name} />
              {rows.map((row) => (
                <BarRow
                  key={row.page}
                  label={text(row.page)}
                  ratio={t.timesLess({ ratio: ratio.format(ratioOf(row)) })}
                  share={row.putnami / row.baseline}
                  subjectValue={t.microseconds({ value: integer.format(row.putnami) })}
                  baselineValue={t.microseconds({ value: integer.format(row.baseline) })}
                />
              ))}
            </div>
            <div className='t-sr'>
              <table>
                <caption>{t.comparisonCaption()}</caption>
                <thead>
                  <tr>
                    <th scope='col'>{t.pageColumn()}</th>
                    <th scope='col'>{subject.name}</th>
                    <th scope='col'>{baseline.name}</th>
                    <th scope='col'>{t.ratioColumn()}</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => (
                    <tr key={row.page}>
                      <th scope='row'>{text(row.page)}</th>
                      <td>{integer.format(row.putnami)}</td>
                      <td>{integer.format(row.baseline)}</td>
                      <td>{ratio.format(ratioOf(row))}×</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <figcaption style={{ color: C.muted, fontSize: 13, marginTop: 12 }}>{t.comparisonCaption()}</figcaption>
          </figure>

          <div
            id='methodology'
            style={{ borderLeft: `3px solid ${C.blue}`, background: C.surface, padding: '22px 26px', marginTop: 32 }}
          >
            <Heading as='h3' size='20px' style={{ marginBottom: 10 }}>
              {t.methodologyTitle()}
            </Heading>
            <Text style={{ maxWidth: 840, fontSize: 15 }}>{t.methodologyBody()}</Text>
            <Text style={{ maxWidth: 840, fontSize: 15, marginTop: 8 }}>
              {t.methodologyCoverage({ configurations: integer.format(SSR_BENCHMARK.configurations) })}
            </Text>
            <Text style={{ maxWidth: 840, fontSize: 15, marginTop: 8 }}>
              {t.methodologyVersions({
                subject: subject.name,
                subjectVersion: subject.version,
                subjectRuntime: subject.runtime,
                baseline: baseline.name,
                baselineVersion: baseline.version,
                baselineRouter: baseline.router,
                baselineRuntime: baseline.runtime,
              })}
            </Text>
            <Text style={{ maxWidth: 840, fontSize: 15, marginTop: 8 }}>
              <a href={SSR_BENCHMARK.source} style={{ color: C.blue, fontWeight: 600 }}>
                {t.methodologySource()}
              </a>
            </Text>
          </div>
        </Section>

        <Section padding='72px 24px 32px'>
          <Kicker style={{ marginBottom: 14 }}>{t.systemKicker()}</Kicker>
          <Heading size={sectionHeading} style={{ margin: '0 0 16px', maxWidth: 820 }}>
            {t.systemTitle()}
          </Heading>
          <Text style={{ margin: '0 0 32px', fontSize: 17, maxWidth: 760 }}>{t.systemLede()}</Text>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 20 }}>
            <Point
              title={t.pointApiTitle({ baseline: API_COMPARISON.baseline })}
              body={t.pointApiBody({
                routes: integer.format(API_COMPARISON.routes),
                totalRoutes: integer.format(API_COMPARISON.totalRoutes),
                min: twoDecimals.format(API_COMPARISON.minRatio),
                max: twoDecimals.format(API_COMPARISON.maxRatio),
                baseline: API_COMPARISON.baseline,
              })}
            />
            <Point title={t.pointContractTitle()} body={t.pointContractBody()} />
            <Point title={t.pointShipTitle()} body={t.pointShipBody()} />
          </div>
        </Section>

        <Section padding='40px 24px 32px'>
          <Heading as='h3' size='clamp(22px, 2.6vw, 28px)' style={{ margin: '0 0 20px' }}>
            {t.fullstackTitle()}
          </Heading>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 20 }}>
            <CodeCard label={t.pageLoader()} code={PAGE_LOADER} />
            <CodeCard label={t.apiRoute()} code={API_ROUTE} />
          </div>
          <div className='t-mono' style={{ marginTop: 16, color: C.accent, fontSize: 13 }}>
            {t.sharedService()}
          </div>
        </Section>

        <Section padding='40px 24px 48px'>
          <Heading as='h3' size='clamp(22px, 2.6vw, 28px)' style={{ margin: '0 0 20px' }}>
            {t.contractTitle()}
          </Heading>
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

        <Section padding='56px 24px 48px'>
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
                  flex: '1 1 280px',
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

        <Section padding='40px 24px 96px'>
          <div
            data-final-cta
            style={{
              border: `1px solid ${C.accent}`,
              background: C.surface,
              padding: 'clamp(24px, 5vw, 48px)',
              display: 'flex',
              flexDirection: 'column',
              alignItems: 'center',
              textAlign: 'center',
              gap: 16,
            }}
          >
            <Heading size='clamp(28px, 3.4vw, 38px)'>{t.ctaTitle()}</Heading>
            <Text>{t.ctaLede()}</Text>
            <div
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                justifyContent: 'center',
                gap: 12,
                marginTop: 8,
                maxWidth: '100%',
              }}
            >
              {install}
              <PrimaryLink to={FIRST_APP_PATH} style={{ fontSize: 16, padding: '14px 22px', alignSelf: 'center' }}>
                {t.getStarted()}
              </PrimaryLink>
            </div>
          </div>
        </Section>
      </main>
    );
  });

function InstallCommand({
  label,
  copiedLabel,
  failedLabel,
}: {
  label: string;
  copiedLabel: string;
  failedLabel: string;
}) {
  return (
    <div
      className='t-mono'
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: 12,
        maxWidth: '100%',
        boxSizing: 'border-box',
        border: `1px solid ${C.accent}`,
        background: C.bg,
        padding: '13px 16px',
        fontSize: 14,
        color: C.text,
        textAlign: 'left',
      }}
    >
      <Prompt />
      <code style={{ minWidth: 0, overflowWrap: 'anywhere' }}>{INSTALL}</code>
      <CopyCommandIsland command={INSTALL} label={label} copiedLabel={copiedLabel} failedLabel={failedLabel} />
    </div>
  );
}

function Stat({ label, value, accent = false }: { label: string; value: string; accent?: boolean }) {
  return (
    <div
      style={{
        flex: '1 1 100px',
        border: `1px solid ${C.border}`,
        background: C.surface,
        padding: 'clamp(12px, 2vw, 16px) clamp(12px, 2.5vw, 20px)',
        display: 'flex',
        flexDirection: 'column-reverse',
        gap: 4,
      }}
    >
      <dt className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
        {label}
      </dt>
      <dd
        style={{
          margin: 0,
          fontSize: 'clamp(22px, 4vw, 40px)',
          fontWeight: 700,
          letterSpacing: '-0.02em',
          color: accent ? C.accent : C.text,
        }}
      >
        {value}
      </dd>
    </div>
  );
}

function Legend({ subject, baseline }: { subject: string; baseline: string }) {
  const swatch = (color: string) => (
    <span style={{ display: 'inline-block', width: 10, height: 10, background: color, marginRight: 8 }} />
  );
  return (
    <div className='t-mono' style={{ display: 'flex', gap: 20, fontSize: 12.5, color: C.muted, padding: '10px 0' }}>
      <span>
        {swatch(C.accent)}
        {subject}
      </span>
      <span>
        {swatch(C.border)}
        {baseline}
      </span>
    </div>
  );
}

/**
 * One page of the comparison. Both bars share the row's scale: the baseline
 * bar spans the row, so the subject bar shows its share of the baseline's CPU.
 */
function BarRow({
  label,
  ratio,
  share,
  subjectValue,
  baselineValue,
}: {
  label: string;
  ratio: string;
  share: number;
  subjectValue: string;
  baselineValue: string;
}) {
  const bar = { height: 14, display: 'block' } as const;
  return (
    <div style={{ borderTop: `1px solid ${C.border}`, padding: '16px 0', display: 'grid', gap: 8 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', gap: 12, alignItems: 'baseline' }}>
        <span style={{ color: C.text, fontWeight: 600 }}>{label}</span>
        <span className='t-mono' style={{ color: C.accent, fontWeight: 600, whiteSpace: 'nowrap' }}>
          {ratio}
        </span>
      </div>
      <div className='t-mono' style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: 12 }}>
        <span style={{ ...bar, width: `${Math.max(share * 100, 1.5)}%`, background: C.accent }} />
        <span style={{ color: C.accent, whiteSpace: 'nowrap' }}>{subjectValue}</span>
      </div>
      <div className='t-mono' style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: 12 }}>
        <span style={{ ...bar, flex: 1, background: C.border }} />
        <span style={{ color: C.muted, whiteSpace: 'nowrap' }}>{baselineValue}</span>
      </div>
    </div>
  );
}

function Point({ title, body }: { title: string; body: string }) {
  return (
    <article
      style={{
        flex: '1 1 280px',
        minWidth: 0,
        border: `1px solid ${C.border}`,
        borderTop: `3px solid ${C.accent}`,
        background: C.surface,
        padding: 24,
        display: 'flex',
        flexDirection: 'column',
        gap: 10,
      }}
    >
      <Heading as='h3' size='19px' style={{ letterSpacing: '-0.01em' }}>
        {title}
      </Heading>
      <Text style={{ fontSize: 15 }}>{body}</Text>
    </article>
  );
}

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
