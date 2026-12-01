import { countWord, StatusTag } from '../../../components/status-tag';
import {
  groupByStatus,
  LABS_LANGUAGES,
  LABS_PATH,
  LABS_SURFACES,
  LANGUAGE_VERBS,
  type TargetStatuses,
} from '../../../lib/support/labs';
import { MONOREPO_TOOLS } from '../../../lib/tools';
import { SITE_COLORS as C } from '../../../theme';

/** The catalog status of each extension the Labs index names, by extension id. */
export type LabsStatuses = TargetStatuses;

/**
 * The Labs index. It follows the terminal-first design; every status on it
 * comes from the reviewed catalog, and every surface links to its section.
 */
export function LabsIndex({ statuses }: { statuses: LabsStatuses }) {
  return (
    <>
      <section className='t-grid' style={{ borderBottom: `1px solid ${C.border}` }} data-labs-status='several'>
        <div
          style={{
            maxWidth: 1200,
            margin: '0 auto',
            padding: '80px 24px 72px',
            display: 'flex',
            flexWrap: 'wrap',
            gap: 48,
            alignItems: 'center',
          }}
        >
          <div style={{ flex: '1 1 420px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 22 }}>
            <div className='t-mono t-kicker' style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <span aria-hidden='true' style={{ width: 8, height: 8, background: C.accent }}></span>
              <span>putnami / labs</span>
            </div>
            <h1
              style={{
                margin: 0,
                fontSize: 'clamp(40px, 5.6vw, 68px)',
                lineHeight: 1.04,
                letterSpacing: '-0.03em',
                fontWeight: 700,
              }}
            >
              Works today.
              <br />
              Not <span style={{ color: C.accent }}>stable</span> yet.
            </h1>
            <p style={{ margin: 0, fontSize: 19, lineHeight: 1.6, color: C.textSoft, maxWidth: 540 }}>
              Labs holds what runs today but can change in a release, with no migration path. Each page shows its
              status. When a surface becomes stable, it leaves Labs.
            </p>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12 }}>
              <div
                className='t-mono'
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 12,
                  border: `1px solid ${C.border}`,
                  background: C.surface,
                  padding: '13px 16px',
                  fontSize: 14,
                }}
              >
                <span style={{ color: C.muted }}>$</span>
                <span>putnami init --extension python</span>
              </div>
              <a
                href='/docs/support'
                style={{
                  border: `1px solid ${C.border}`,
                  color: C.text,
                  textDecoration: 'none',
                  fontWeight: 600,
                  padding: '13px 18px',
                }}
              >
                Support status →
              </a>
            </div>
          </div>
          <div
            style={{
              flex: '1 1 520px',
              minWidth: 0,
              border: `1px solid ${C.border}`,
              background: C.raised,
              boxShadow: '0 30px 80px rgba(0,0,0,.45)',
            }}
          >
            <div
              className='t-mono'
              style={{ padding: '12px 20px', borderBottom: `1px solid ${C.border}`, fontSize: 12, color: C.muted }}
            >
              how a surface moves
            </div>
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'stretch', gap: 0 }}>
              <div
                style={{
                  flex: '1 1 140px',
                  minWidth: 0,
                  padding: '22px 20px',
                  borderRight: `1px solid ${C.border}`,
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <span className='t-mono t-st' style={{ alignSelf: 'flex-start' }}>
                  experimental
                </span>
                <span style={{ color: C.textSoft, fontSize: 14, lineHeight: 1.5 }}>It runs. Its shape can change.</span>
              </div>
              <div
                style={{
                  flex: '1 1 140px',
                  minWidth: 0,
                  padding: '22px 20px',
                  borderRight: `1px solid ${C.border}`,
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <span className='t-mono t-st t-pv' style={{ alignSelf: 'flex-start' }}>
                  preview
                </span>
                <span style={{ color: C.textSoft, fontSize: 14, lineHeight: 1.5 }}>
                  Usable. Each change is announced.
                </span>
              </div>
              <div
                style={{
                  flex: '1 1 140px',
                  minWidth: 0,
                  padding: '22px 20px',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 10,
                }}
              >
                <span className='t-mono t-st t-on' style={{ alignSelf: 'flex-start' }}>
                  stable
                </span>
                <span style={{ color: C.textSoft, fontSize: 14, lineHeight: 1.5 }}>It leaves Labs.</span>
              </div>
            </div>
            <div
              className='t-mono'
              style={{
                borderTop: `1px solid ${C.border}`,
                padding: '14px 20px',
                fontSize: 12.5,
                lineHeight: 1.8,
                color: C.muted,
              }}
            >
              <div>one step at a time, with the evidence in the pull request</div>
              <div>a step back can skip steps and is immediate</div>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '88px 24px 40px' }}>
        <div className='t-mono t-kicker' style={{ marginBottom: 14 }}>
          workflows
        </div>
        <h2 style={{ margin: '0 0 32px', fontSize: 'clamp(30px, 4vw, 42px)', letterSpacing: '-0.02em' }}>
          New ways to work with agents.
        </h2>
        <div
          style={{ display: 'flex', flexWrap: 'wrap', gap: 1, background: C.border, border: `1px solid ${C.border}` }}
        >
          {LABS_SURFACES.map((surface) => (
            <div key={surface.slug} className='t-card'>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 12 }}>
                <h3 style={{ margin: 0, minWidth: 0, fontSize: 19 }}>
                  <a href={`/docs/${LABS_PATH}/${surface.slug}`} style={{ color: C.text, textDecoration: 'none' }}>
                    {surface.name}
                  </a>
                </h3>
                <StatusTag status={statuses[surface.subject.id]} />
              </div>
              <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                {surface.subject.id}
              </span>
              <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.55, fontSize: 14.5 }}>{surface.summary}</p>
            </div>
          ))}
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'flex-start' }}>
          <div style={{ flex: '1 1 300px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>languages</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 42px)', lineHeight: 1.1, letterSpacing: '-0.02em' }}>
              {countWord(LABS_LANGUAGES.length)} more languages, same verbs.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              Each language extension runs the CLI verbs with its own toolchain, and ships the project as a container
              image.
            </p>
            <p style={{ margin: 0, color: C.muted, lineHeight: 1.6, fontSize: 15 }}>
              Not published yet: the extension loads from a source checkout. Python is the exception, with server and
              library templates.
            </p>
            <a href={`/docs/${LABS_PATH}/languages`} style={{ fontWeight: 600 }}>
              Every language and tool →
            </a>
          </div>
          <div
            style={{
              flex: '1 1 620px',
              minWidth: 0,
              border: `1px solid ${C.border}`,
              background: C.surface,
              padding: '8px 24px 18px',
              overflowX: 'auto',
            }}
          >
            <table className='t-mx t-mono'>
              <thead>
                <tr>
                  <th scope='col'>language</th>
                  <th scope='col'>lint</th>
                  <th scope='col'>test</th>
                  <th scope='col'>build</th>
                  <th scope='col'>serve</th>
                  <th scope='col'>image</th>
                  <th scope='col'>status</th>
                </tr>
              </thead>
              <tbody>
                {LABS_LANGUAGES.map((language) => (
                  <tr key={language.extension}>
                    <td>
                      <a href={language.href} style={{ color: C.text, textDecoration: 'none' }}>
                        {language.name}
                      </a>
                    </td>
                    {LANGUAGE_VERBS.map((verb) =>
                      language.verbs.includes(verb) ? (
                        <td key={verb} className='t-y'>
                          ■
                        </td>
                      ) : (
                        <td key={verb} className='t-n'>
                          ·
                        </td>
                      ),
                    )}
                    <td>
                      <StatusTag status={statuses[language.extension]} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
            <p className='t-mono' style={{ margin: '12px 0 0', fontSize: 12, color: C.muted }}>
              ■ the extension runs it · · no build step for this language
            </p>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'center' }}>
          <div style={{ flex: '1 1 380px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>your monorepo tool</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 42px)', lineHeight: 1.1, letterSpacing: '-0.02em' }}>
              Keep your build. Add Putnami on top.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6, fontSize: 17 }}>
              Putnami reads a repository that Bazel, moon, Nx, Pants, Rush or Turborepo already builds. One command
              adopts it.
            </p>
            <p style={{ margin: 0, color: C.muted, lineHeight: 1.6, fontSize: 15 }}>
              Not published yet: each integration loads from a source checkout.
            </p>
            <a
              href={`/docs/${LABS_PATH}/monorepo-tools/adopt-putnami-on-an-existing-monorepo`}
              style={{ fontWeight: 600 }}
            >
              Adopt Putnami on a monorepo →
            </a>
          </div>
          <div style={{ flex: '1 1 560px', minWidth: 0, border: `1px solid ${C.border}`, background: C.raised }}>
            <div
              className='t-mono'
              style={{
                display: 'flex',
                flexDirection: 'column',
                gap: 8,
                padding: '14px 20px',
                borderBottom: `1px solid ${C.border}`,
              }}
            >
              {groupByStatus(MONOREPO_TOOLS, statuses).map((group) => (
                <div
                  key={group.status ?? 'unclassified'}
                  style={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 8,
                  }}
                >
                  <span style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                    {group.targets.map((tool) => (
                      <a key={tool.extension} className='t-st' href={tool.href} style={{ textDecoration: 'none' }}>
                        {tool.name.toLowerCase()}
                      </a>
                    ))}
                  </span>
                  <StatusTag status={group.status} />
                </div>
              ))}
            </div>
            <div
              className='t-mono'
              style={{ padding: '18px 20px', fontSize: 13.5, lineHeight: 2, overflowX: 'auto', whiteSpace: 'pre' }}
            >
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami init --from nx\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami test --impacted\n'}
              <span className='t-c'>{'  # your targets, through the Putnami graph'}</span>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 96px' }}>
        <div
          style={{
            border: `1px solid ${C.border}`,
            background: C.surface,
            padding: 40,
            display: 'flex',
            flexWrap: 'wrap',
            gap: 36,
            alignItems: 'center',
          }}
        >
          <div style={{ flex: '1 1 340px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className='t-mono t-kicker'>try one</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(26px, 3.2vw, 34px)', letterSpacing: '-0.02em' }}>
              Try it. Tell us what breaks.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              Each issue shows what to fix before a surface moves to preview.
            </p>
            <a
              href='https://github.com/putnami/putnami/issues'
              style={{
                alignSelf: 'flex-start',
                background: C.accent,
                color: C.bg,
                textDecoration: 'none',
                fontWeight: 600,
                padding: '13px 20px',
              }}
            >
              Open an issue →
            </a>
          </div>
          <div
            className='t-mono'
            style={{
              flex: '1 1 520px',
              minWidth: 0,
              background: C.bg,
              border: `1px solid ${C.border}`,
              padding: '18px 20px',
              fontSize: 14,
              lineHeight: 2,
              overflowX: 'auto',
              whiteSpace: 'pre',
            }}
          >
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami init --extension python --project api\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami serve api\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami extensions install @putnami/contributor'}
          </div>
        </div>
      </section>
    </>
  );
}
