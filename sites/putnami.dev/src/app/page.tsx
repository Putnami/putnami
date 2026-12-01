import type { CSSProperties, ReactNode } from 'react';
import { Link, page, useT } from '@putnami/web';
import { PageMeta } from '../components/page-meta';
import {
  Cell,
  CellGrid,
  CodeBox,
  Heading,
  HeroBand,
  Kicker,
  PrimaryLink,
  Prompt,
  Section,
  TermWindow,
  Text,
} from '../design/blocks';
import { FIRST_RUN, INSTALL } from '../lib/first-run';
import { SITE_COLORS as C } from '../theme';
import CopyCommandIsland from './copy-command.island';
import home from './home.messages';

type HomeKey = keyof (typeof home)['definitions'];

/**
 * The output of `putnami serve webapp`, captured in the workspace that
 * `putnami init webapp` creates. Each line is the CLI's, without its colors.
 */
const SERVE_OUTPUT = [
  'webapp serve~generate done  279ms',
  'serve(webapp) ● [putnami] ⚡️ listening http://localhost:3000',
  'serve(webapp) ● [putnami] 🤖 ready',
];

/**
 * The three doors. A door name is a product name, so it is not translated;
 * its line is code.
 */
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

// Pre-rendered at build (SSG) and revalidated on the cloud runtime by TTL and
// when the `docs` tag is revalidated. The page ships zero base JS; only the
// copy button of the install command hydrates.
export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => {
    const t = useT(home);
    const text = (key: HomeKey) => (t[key] as () => string)();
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
              logo: {
                '@type': 'ImageObject',
                url: 'https://putnami.dev/assets/putnami-logo.png',
              },
            },
          }}
        />

        {/* Hero: the promise, the install command, then a real serve session */}
        <HeroBand
          inner={{
            padding: '88px 24px 72px',
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            textAlign: 'center',
            gap: 24,
          }}
        >
          <Kicker dot>{t.heroKicker()}</Kicker>
          <Heading
            as='h1'
            size='clamp(44px, 7vw, 84px)'
            style={{ lineHeight: 1.02, letterSpacing: '-0.03em', maxWidth: 900 }}
          >
            {t.heroTitle()}
            <br />
            <span style={{ color: C.accent }}>{t.heroTitleAccent()}</span>
          </Heading>
          <Text style={{ fontSize: 20, lineHeight: 1.55, maxWidth: 620 }}>{t.heroLede()}</Text>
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
            <PrimaryLink to='/docs/getting-started' style={{ fontSize: 16, padding: '14px 22px' }}>
              {t.getStarted()}
            </PrimaryLink>
            <div
              className='t-mono'
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 12,
                minWidth: 0,
                maxWidth: '100%',
                boxSizing: 'border-box',
                border: `1px solid ${C.border}`,
                background: C.surface,
                padding: '13px 16px',
                fontSize: 14,
                color: C.text,
              }}
            >
              <Prompt />
              <span style={{ minWidth: 0 }}>{INSTALL}</span>
              <CopyCommandIsland
                command={INSTALL}
                label={t.copyInstall()}
                copiedLabel={t.copied()}
                failedLabel={t.copyFailed()}
              />
            </div>
          </div>

          <TermWindow
            title='~/acme — zsh'
            centered
            style={{
              width: '100%',
              maxWidth: 880,
              boxSizing: 'border-box',
              marginTop: 40,
              textAlign: 'left',
              boxShadow: '0 30px 80px rgba(0,0,0,.45)',
            }}
          >
            <div
              className='t-mono'
              style={{
                padding: '22px 24px 26px',
                fontSize: 14,
                lineHeight: 2,
                whiteSpace: 'pre-wrap',
                overflowWrap: 'anywhere',
              }}
            >
              <div>
                <span style={{ color: C.muted }}>~/acme $</span>{' '}
                <code style={{ color: C.white, fontSize: 'inherit' }}>putnami serve webapp</code>
              </div>
              {SERVE_OUTPUT.map((line) => (
                <ServeLine key={line} line={line} />
              ))}
              <div style={{ marginTop: 6, color: C.muted }}>{t.serveNote()}</div>
            </div>
          </TermWindow>
        </HeroBand>

        {/* Two proofs: one command serves it, and a Go change breaks its TypeScript caller */}
        <Section padding='96px 24px 40px'>
          <Kicker style={{ marginBottom: 14 }}>{t.proofsKicker()}</Kicker>
          <Heading size={sectionHeading} style={{ margin: '0 0 40px', maxWidth: 720 }}>
            {t.proofsTitle()}
          </Heading>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 20 }}>
            <ProofCard kicker={t.proofServeKicker()} title={t.proofServeTitle()}>
              <Text>
                <code>putnami serve webapp</code> {t.proofServeText()}
              </Text>
              <CodeBox style={{ marginTop: 'auto', fontSize: 13, color: C.text }}>$ putnami serve webapp</CodeBox>
            </ProofCard>
            <ProofCard kicker={t.proofTypesKicker()} title={t.proofTypesTitle()}>
              <Text>{t.proofTypesText()}</Text>
              <CodeBox
                style={{ marginTop: 'auto', fontSize: 12.5, lineHeight: 1.8, overflowX: 'auto', whiteSpace: 'pre' }}
              >
                <div style={{ color: C.muted }}>service/service.go</div>
                <div style={{ color: C.red }}>{'- Price int64  `json:"price"`'}</div>
                <div style={{ color: C.green }}>{'+ Amount int64  `json:"amount"`'}</div>
                <div style={{ color: C.muted, marginTop: 6 }}>consumer-ts/src/api/consumed-items/get.ts:22</div>
                <div>
                  price: item.<span style={{ textDecoration: `underline wavy ${C.red}` }}>price</span> === undefined ?
                  undefined : item.price.toString(),
                </div>
                <div style={{ color: C.red }}>error: Property 'price' does not exist on type 'Item'.</div>
              </CodeBox>
            </ProofCard>
          </div>
        </Section>

        {/* Three doors */}
        <Section padding='56px 24px 40px'>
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

        {/* Runs anywhere: an image, a file of needs, the variables the host injects */}
        <Section padding='56px 24px 40px'>
          <Kicker style={{ marginBottom: 14 }}>{t.anywhereKicker()}</Kicker>
          <Heading size={sectionHeading} style={{ margin: '0 0 16px' }}>
            {t.anywhereTitle()}
          </Heading>
          <Text style={{ margin: '0 0 40px', fontSize: 17, maxWidth: 660 }}>{t.anywhereLede()}</Text>
          <CellGrid>
            <Cell basis='320px' padding={28} gap={14}>
              <AnywhereHead kicker={t.buildKicker()} title={t.buildTitle()} />
              <CodeBox background={C.surface} style={{ fontSize: 13, overflowX: 'auto', whiteSpace: 'nowrap' }}>
                <Prompt /> putnami package --projects api --docker
              </CodeBox>
              <Text style={{ fontSize: 15 }}>{t.buildText()}</Text>
            </Cell>
            <Cell basis='320px' padding={28} gap={14}>
              <AnywhereHead kicker={t.declareKicker()} title={t.declareTitle()} />
              <CodeBox
                background={C.surface}
                style={{ fontSize: 12.5, lineHeight: 1.8, whiteSpace: 'pre', overflowX: 'auto' }}
              >
                <span style={{ color: C.muted }}>infra/requirements.json</span>
                {'\n"databases": ['}
                <span className='t-s'>{'{ "name": "app", "engine": "postgres" }'}</span>
                {'],\n"secrets": ['}
                <span className='t-s'>"auth.signing.key"</span>
                {']\n…'}
              </CodeBox>
              <Text style={{ fontSize: 15 }}>{t.declareText()}</Text>
            </Cell>
            <Cell basis='320px' padding={28} gap={14}>
              <AnywhereHead kicker={t.runKicker()} title={t.runTitle()} />
              <CodeBox background={C.surface} style={{ fontSize: 12.5, lineHeight: 1.8, overflowX: 'auto' }}>
                <VariableRow name='DATABASE_BINDINGS' role={t.varDatabases()} />
                <VariableRow name='OTEL_EXPORTER_OTLP_ENDPOINT' role={t.varTelemetry()} />
                <VariableRow name='GET /livez · /readyz' role={t.varProbes()} />
              </CodeBox>
              <Text style={{ fontSize: 15 }}>{t.runText()}</Text>
            </Cell>
          </CellGrid>
        </Section>

        {/* Final call: the getting-started block, step by step */}
        <Section padding='72px 24px 96px'>
          <div
            style={{
              border: `1px solid ${C.border}`,
              background: C.surface,
              padding: 48,
              display: 'flex',
              flexWrap: 'wrap',
              gap: 40,
              alignItems: 'center',
            }}
          >
            <div style={{ flex: '1 1 340px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
              <Heading size='clamp(28px, 3.4vw, 38px)'>{t.ctaTitle()}</Heading>
              <Text>{t.ctaLede()}</Text>
              <PrimaryLink to='/docs/getting-started' style={{ alignSelf: 'flex-start', padding: '13px 20px' }}>
                {t.ctaButton()}
              </PrimaryLink>
            </div>
            <ol
              className='t-mono'
              style={{
                flex: '1 1 460px',
                minWidth: 0,
                margin: 0,
                padding: 0,
                listStyle: 'none',
                display: 'flex',
                flexDirection: 'column',
                gap: 10,
                fontSize: 13.5,
              }}
            >
              {FIRST_RUN.map((command, index) => (
                <li
                  key={command}
                  style={{
                    display: 'flex',
                    gap: 14,
                    background: C.bg,
                    border: `1px solid ${C.border}`,
                    padding: '12px 16px',
                    overflowX: 'auto',
                    whiteSpace: 'nowrap',
                  }}
                >
                  <span style={{ color: C.accent }}>{index + 1}</span>
                  <span>{command}</span>
                </li>
              ))}
            </ol>
          </div>
        </Section>
      </main>
    );
  });

/** A line of the serve output: the URL in blue, the rest as the CLI prints it. */
function ServeLine({ line }: { line: string }) {
  const url = /http:\/\/\S+/.exec(line);
  if (!url) return <div>{line}</div>;
  return (
    <div>
      {line.slice(0, url.index)}
      <span style={{ color: C.blue }}>{url[0]}</span>
    </div>
  );
}

function ProofCard({ kicker, title, children }: { kicker: string; title: string; children: ReactNode }) {
  return (
    <article
      style={{
        flex: '1 1 320px',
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
      <Heading as='h3' size='22px' style={{ letterSpacing: '-0.01em' }}>
        {title}
      </Heading>
      {children}
    </article>
  );
}

function AnywhereHead({ kicker, title }: { kicker: string; title: string }) {
  return (
    <>
      <div className='t-mono' style={{ fontSize: 13, color: C.accent }}>
        {kicker}
      </div>
      <Heading as='h3' size='20px' style={{ letterSpacing: '-0.01em' }}>
        {title}
      </Heading>
    </>
  );
}

const variableRow: CSSProperties = { display: 'flex', justifyContent: 'space-between', gap: 12 };

function VariableRow({ name, role }: { name: string; role: string }) {
  return (
    <div style={variableRow}>
      <span>{name}</span>
      <span style={{ color: C.muted }}>{role}</span>
    </div>
  );
}
