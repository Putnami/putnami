import { PageMeta } from '../../components/page-meta';
import { countWord, StatusTag } from '../../components/status-tag';
import { groupByStatus, LABS_LANGUAGES, STACK_EXTENSIONS, type TargetStatuses } from '../../lib/support/labs';
import { LANGUAGES, MONOREPO_TOOLS, type RunTarget } from '../../lib/tools';
import { SITE_COLORS as C } from '../../theme';

/**
 * The kinds the language panel lists, in the order of the design: the core
 * languages, Python, the stack extensions and the monorepo tools.
 */
const PANEL_KINDS: readonly (readonly RunTarget[])[] = [
  LANGUAGES.filter((target) => !LABS_LANGUAGES.some((language) => language.extension === target.extension)),
  LABS_LANGUAGES.filter((language) => !STACK_EXTENSIONS.some((target) => target.extension === language.extension)),
  STACK_EXTENSIONS,
  MONOREPO_TOOLS,
];

/**
 * The CLI door. It follows the terminal-first design; the hero terminal
 * shows a real run of the released CLI on a workspace with two Go projects
 * and a TypeScript one. The page is in English only, like the documentation
 * it leads to. Each status comes from the reviewed catalog, through the
 * page's loader: each kind splits into one row per status.
 */
export function CliView({ statuses }: { statuses: TargetStatuses }) {
  const rows = PANEL_KINDS.flatMap((kind) => groupByStatus(kind, statuses));
  const stable = LANGUAGES.filter((target) => statuses[target.extension] === 'stable').length;
  return (
    <main className='t-root'>
      <PageMeta
        title='The Putnami CLI — one CLI, every language, any agent'
        description='The same verbs build, test, lint, serve and package every project of a polyglot repository, and run only what a change touches.'
        url='/cli'
      />
      <section className='t-grid' style={{ borderBottom: `1px solid ${C.border}` }}>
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
              <span>putnami / cli</span>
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
              One CLI.
              <br />
              Every language.
              <br />
              <span style={{ color: C.accent }}>Any agent.</span>
            </h1>
            <p style={{ margin: 0, fontSize: 19, lineHeight: 1.6, color: C.textSoft, maxWidth: 540 }}>
              The same verbs build, test, lint, serve and package every project of a polyglot repository. It runs only
              what a change touches, caches the rest, and with <code>--output=json</code> answers in JSON for your
              coding agent.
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
                  fontSize: 13.5,
                  overflowX: 'auto',
                  maxWidth: '100%',
                }}
              >
                <span style={{ color: C.muted }}>$</span>
                <span style={{ whiteSpace: 'nowrap' }}>curl -fsSL https://putnami.dev/install.sh | bash</span>
              </div>
            </div>
            <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
              macOS and Linux · amd64 and arm64 · no sudo
            </span>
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
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                padding: '10px 14px',
                borderBottom: `1px solid ${C.border}`,
                fontSize: 12,
                color: C.muted,
              }}
            >
              <span aria-hidden='true' style={{ width: 10, height: 10, border: `1px solid ${C.border}` }}></span>
              <span aria-hidden='true' style={{ width: 10, height: 10, border: `1px solid ${C.border}` }}></span>
              <span aria-hidden='true' style={{ width: 10, height: 10, border: `1px solid ${C.border}` }}></span>
              <span style={{ marginLeft: 8 }}>a polyglot repository</span>
            </div>
            <div
              className='t-mono'
              style={{ padding: '18px 20px', fontSize: 13, lineHeight: 1.95, overflowX: 'auto', whiteSpace: 'pre' }}
            >
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami lint,test,build --impacted\n  items build~tidy '}
              <span className='t-dim'>{'cached'}</span>
              {'\n  items build~compile '}
              <span className='t-ok'>{'done'}</span>
              {'  630ms\n  items test~test '}
              <span className='t-ok'>{'done'}</span>
              {'  1.3s\n  items lint~golangci-lint '}
              <span className='t-ok'>{'done'}</span>
              {'  2.6s\n  '}
              <span className='t-dim'>{'…'}</span>
              {'\n  '}
              <span className='t-c'>{'9 succeeded  3 cached  2 coalesced  21.4s'}</span>
              {'\n\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami projects why items web\n  A change to /items does not impact /web'}
            </div>
            <div
              className='t-mono'
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                gap: '8px 18px',
                borderTop: `1px solid ${C.border}`,
                padding: '12px 22px',
                fontSize: 12,
                color: C.muted,
              }}
            >
              <span>same verbs for go, typescript and python</span>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '88px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'flex-start' }}>
          <div style={{ flex: '1 1 320px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>same verbs</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 44px)', lineHeight: 1.08, letterSpacing: '-0.02em' }}>
              Learn the verbs once.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6, fontSize: 17 }}>
              Each language extension runs the verbs its own way: <code>go test</code>, <code>bun test</code>,{' '}
              <code>pytest</code>. You and your agent type the same command in every project.
            </p>
            <p style={{ margin: 0, color: C.muted, lineHeight: 1.6, fontSize: 15 }}>
              Several verbs run in one call: <code>putnami lint,test,build</code>.
            </p>
          </div>
          <div style={{ flex: '1 1 620px', minWidth: 0, overflowX: 'auto' }}>
            <table className='t-vt t-mono'>
              <thead>
                <tr>
                  <th scope='col'>verb</th>
                  <th scope='col'>what it does</th>
                  <th scope='col'>example</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td>init</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>
                    A workspace, or a project from a template.
                  </td>
                  <td>--extension go</td>
                </tr>
                <tr>
                  <td>serve</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>
                    Run the dev servers until you stop them.
                  </td>
                  <td>serve api</td>
                </tr>
                <tr>
                  <td>test</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>
                    Run the tests, with counts and coverage.
                  </td>
                  <td>--impacted</td>
                </tr>
                <tr>
                  <td>build</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>
                    Compile into runnable or shippable outputs.
                  </td>
                  <td>--projects a,b</td>
                </tr>
                <tr>
                  <td>lint</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>
                    Style and correctness findings, one per issue.
                  </td>
                  <td>--impacted</td>
                </tr>
                <tr>
                  <td>validate</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>
                    Check specs, contracts and compatibility rules.
                  </td>
                  <td>--impacted</td>
                </tr>
                <tr>
                  <td>package</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>Archives and container images.</td>
                  <td>--projects api</td>
                </tr>
                <tr>
                  <td>publish</td>
                  <td style={{ fontFamily: 'Inter, sans-serif', color: C.textSoft }}>
                    Push the packages to their registries.
                  </td>
                  <td>--projects api</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div className='t-mono t-kicker' style={{ marginBottom: 14 }}>
          only what changed
        </div>
        <h2 style={{ margin: '0 0 32px', fontSize: 'clamp(30px, 4vw, 42px)', letterSpacing: '-0.02em' }}>
          Run what the change touches. Reuse the rest.
        </h2>
        <div
          style={{ display: 'flex', flexWrap: 'wrap', gap: 1, background: C.border, border: `1px solid ${C.border}` }}
        >
          <div
            style={{
              flex: '1 1 340px',
              minWidth: 0,
              background: C.bg,
              padding: 28,
              display: 'flex',
              flexDirection: 'column',
              gap: 12,
            }}
          >
            <span className='t-mono' style={{ fontSize: 14, color: C.accent }}>
              --impacted
            </span>
            <h3 style={{ margin: 0, fontSize: 19 }}>Follows the graph</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.55, fontSize: 15 }}>
              The projects your change touches, and every project that depends on them, against the trunk. On a feature
              branch, it is the default.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 340px',
              minWidth: 0,
              background: C.bg,
              padding: 28,
              display: 'flex',
              flexDirection: 'column',
              gap: 12,
            }}
          >
            <span className='t-mono' style={{ fontSize: 14, color: C.accent }}>
              --projects a,b
            </span>
            <h3 style={{ margin: 0, fontSize: 19 }}>Exactly these</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.55, fontSize: 15 }}>
              The projects you name, and nothing that depends on them. The fast loop while you iterate.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 340px',
              minWidth: 0,
              background: C.bg,
              padding: 28,
              display: 'flex',
              flexDirection: 'column',
              gap: 12,
            }}
          >
            <span className='t-mono' style={{ fontSize: 14, color: C.accent }}>
              cache
            </span>
            <h3 style={{ margin: 0, fontSize: 19 }}>Keyed on content</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.55, fontSize: 15 }}>
              Sources, toolchain, parameters and upstream outputs, never the branch. Every worktree shares it. A rebase
              that changes nothing reruns nothing.
            </p>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'center' }}>
          <div style={{ flex: '1 1 380px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>built for agents</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 42px)', lineHeight: 1.1, letterSpacing: '-0.02em' }}>
              Your agent asks the CLI, not the file tree.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6, fontSize: 17 }}>
              Who owns a file, what depends on a project and which docs to read. Each answer is short, the same every
              time, and structured with <code>--output json</code> or <code>jsonl</code>.
            </p>
          </div>
          <div style={{ flex: '1 1 560px', minWidth: 0, border: `1px solid ${C.border}`, background: C.raised }}>
            <div
              className='t-mono'
              style={{ padding: '10px 14px', borderBottom: `1px solid ${C.border}`, fontSize: 12, color: C.muted }}
            >
              agent session
            </div>
            <div
              className='t-mono'
              style={{ padding: '18px 20px', fontSize: 13.5, lineHeight: 2, overflowX: 'auto', whiteSpace: 'pre' }}
            >
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami context map\n'}
              <span className='t-c'>{'  # projects, edges, endpoints, config keys'}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami context pack --project web\n'}
              <span className='t-c'>{'  # the AI.md files to read, with a token estimate'}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami projects owner go/items/api.go\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami projects deps items --dependents\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami test --impacted --json'}
            </div>
          </div>
        </div>
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            gap: 1,
            background: C.border,
            border: `1px solid ${C.border}`,
            marginTop: 40,
          }}
        >
          <div
            style={{
              flex: '1 1 220px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <span className='t-mono' style={{ color: C.accent, fontSize: 14 }}>
              AGENTS.md
            </span>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              init writes one short block. <code>context generate</code> keeps it current.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 220px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <span className='t-mono' style={{ color: C.accent, fontSize: 14 }}>
              AI.md
            </span>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Every framework package and Go module ships its API reference for agents.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 220px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <span className='t-mono' style={{ color: C.accent, fontSize: 14 }}>
              decisions/
            </span>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Settled choices, one file each. <code>validate</code> checks them with the SDD extension, in Labs.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 220px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <span className='t-mono' style={{ color: C.accent, fontSize: 14 }}>
              skills
            </span>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              For Claude Code and Codex, from one extension. <a href='/docs/labs'>In Labs</a>.
            </p>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'flex-start' }}>
          <div style={{ flex: '1 1 340px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>languages and tools</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 42px)', lineHeight: 1.1, letterSpacing: '-0.02em' }}>
              {countWord(stable)} stable today. More in Labs.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              Already on Bazel, Nx or Turborepo? <code>putnami init --from nx</code> reads your repository as it is. Not
              published yet: it loads from a source checkout.
            </p>
            <a href='/docs/labs' style={{ fontWeight: 600 }}>
              See Labs →
            </a>
          </div>
          <div style={{ flex: '1 1 560px', minWidth: 0, border: `1px solid ${C.border}`, background: C.surface }}>
            {rows.map((row, index) => (
              <div
                key={row.targets.map((target) => target.extension).join()}
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: '8px 16px',
                  padding: '16px 20px',
                  borderBottom: index < rows.length - 1 ? `1px solid ${C.border}` : undefined,
                }}
              >
                <span style={{ flex: '1 1 220px', minWidth: 0, fontWeight: 600 }}>
                  {row.targets.map((target) => target.name).join(', ')}
                </span>
                <StatusTag status={row.status} />
              </div>
            ))}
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
            <div className='t-mono t-kicker'>start</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(26px, 3.2vw, 34px)', letterSpacing: '-0.02em' }}>
              Install, then use it every day.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              Putnami brings Bun when you need it. Anonymous usage counts are on by default:{' '}
              <code>putnami telemetry off</code> or <code>DO_NOT_TRACK=1</code> stops them.
            </p>
            <a
              href='/docs/tooling-&-workspace/cli'
              style={{
                alignSelf: 'flex-start',
                background: C.accent,
                color: C.bg,
                textDecoration: 'none',
                fontWeight: 600,
                padding: '13px 20px',
              }}
            >
              CLI reference →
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
            {' curl -fsSL https://putnami.dev/install.sh | bash\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami init --extension go --project api\n\n'}
            <span className='t-c'>{'# every day'}</span>
            {'\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami lint,test,build --impacted'}
          </div>
        </div>
      </section>
    </main>
  );
}
