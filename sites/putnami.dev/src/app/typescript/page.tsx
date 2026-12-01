import { page } from '@putnami/web';
import { PageMeta } from '../../components/page-meta';
import { SITE_COLORS as C } from '../../theme';

/**
 * The TypeScript door. It follows the terminal-first design; its code panels
 * quote typescript/samples/13-fullstack-app. The page is in English only, like
 * the documentation it leads to.
 */
export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => (
    <main className='t-root'>
      <PageMeta
        title='Putnami for TypeScript — full-stack TypeScript, nothing left to wire'
        description='API, pages, data, auth, events and jobs in one Bun app, rendered with React and typed end to end.'
        url='/typescript'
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
              <span>putnami / typescript</span>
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
              Full-stack TypeScript.
              <br />
              Nothing left to <span style={{ color: C.accent }}>wire</span>.
            </h1>
            <p style={{ margin: 0, fontSize: 19, lineHeight: 1.6, color: C.textSoft, maxWidth: 540 }}>
              API, pages, data, auth, events and jobs in one app. It runs on Bun and renders pages with React. Built so
              a coding agent can write it, test it and run it.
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
                <span>bun create @putnami my-app</span>
              </div>
              <a
                href='/docs/frameworks/typescript'
                style={{
                  border: `1px solid ${C.border}`,
                  color: C.text,
                  textDecoration: 'none',
                  fontWeight: 600,
                  padding: '13px 18px',
                }}
              >
                Read the docs →
              </a>
            </div>
          </div>
          <div
            className='t-tabs'
            style={{
              flex: '1 1 520px',
              minWidth: 0,
              border: `1px solid ${C.border}`,
              background: C.raised,
              boxShadow: '0 30px 80px rgba(0,0,0,.45)',
            }}
          >
            <input type='radio' name='code' id='c-api' defaultChecked />
            <input type='radio' name='code' id='c-loader' />
            <input type='radio' name='code' id='c-page' />
            <div className='t-tabbar t-mono'>
              <label htmlFor='c-api'>tasks/api/get.ts</label>
              <label htmlFor='c-loader'>tasks/web/loader.ts</label>
              <label htmlFor='c-page'>tasks/web/page.tsx</label>
            </div>
            <div
              className='t-panel t-mono'
              style={{ padding: '20px 22px', fontSize: 13, lineHeight: 1.85, overflowX: 'auto', whiteSpace: 'pre' }}
              data-tab='1'
            >
              <span className='t-c'>{'// the API route'}</span>
              {'\n'}
              <span className='t-k'>{'export const'}</span>
              {' GET = '}
              <span className='t-f'>{'endpoint'}</span>
              {'()\n  .'}
              <span className='t-f'>{'query'}</span>
              {'({ projectId: '}
              <span className='t-f'>{'Optional'}</span>
              {'(String), limit: '}
              <span className='t-f'>{'Optional'}</span>
              {'(Number) })\n  .'}
              <span className='t-f'>{'inject'}</span>
              {'({ taskService: TaskService })\n  .'}
              <span className='t-f'>{'handle'}</span>
              {'('}
              <span className='t-k'>{'async'}</span>
              {' (ctx) => {\n    '}
              <span className='t-k'>{'const'}</span>
              {' { taskService } = ctx.deps;\n    '}
              <span className='t-k'>{'const'}</span>
              {' query = ctx.'}
              <span className='t-f'>{'queryParams'}</span>
              {'();\n    '}
              <span className='t-k'>{'if'}</span>
              {' (query.projectId) {\n      '}
              <span className='t-k'>{'return'}</span>
              {' { tasks: '}
              <span className='t-k'>{'await'}</span>
              {' taskService.'}
              <span className='t-f'>{'listTasks'}</span>
              {'(query.projectId) };\n    }\n    '}
              <span className='t-k'>{'return'}</span>
              {' { tasks: '}
              <span className='t-k'>{'await'}</span>
              {' taskService.'}
              <span className='t-f'>{'listRecentTasks'}</span>
              {'(query.limit ?? 100) };\n  });'}
            </div>
            <div
              className='t-panel t-mono'
              style={{ padding: '20px 22px', fontSize: 13, lineHeight: 1.85, overflowX: 'auto', whiteSpace: 'pre' }}
              data-tab='2'
            >
              <span className='t-c'>{'// the page data, on the server only'}</span>
              {'\n'}
              <span className='t-k'>{'export default'}</span> <span className='t-f'>{'loader'}</span>
              {'()\n  .'}
              <span className='t-f'>{'inject'}</span>
              {'({ taskService: TaskService, projectService: ProjectService })\n  .'}
              <span className='t-f'>{'handle'}</span>
              {'('}
              <span className='t-k'>{'async'}</span>
              {' ({ taskService, projectService }) => {\n    '}
              <span className='t-k'>{'const'}</span>
              {' [tasks, projects] = '}
              <span className='t-k'>{'await'}</span>
              {' Promise.'}
              <span className='t-f'>{'all'}</span>
              {'([\n      taskService.'}
              <span className='t-f'>{'listRecentTasks'}</span>
              {'(100),\n      projectService.'}
              <span className='t-f'>{'listProjects'}</span>
              {'(),\n    ]);\n    '}
              <span className='t-k'>{'const'}</span>
              {' projectNames = Object.'}
              <span className='t-f'>{'fromEntries'}</span>
              {'(\n      projects.'}
              <span className='t-f'>{'map'}</span>
              {'((project) => [project.id, project.name]),\n    );\n    '}
              <span className='t-k'>{'return'}</span>
              {' { tasks, projectNames };\n  });'}
            </div>
            <div
              className='t-panel t-mono'
              style={{ padding: '20px 22px', fontSize: 13, lineHeight: 1.85, overflowX: 'auto', whiteSpace: 'pre' }}
              data-tab='3'
            >
              <span className='t-c'>{'// the page, rendered on the server; … marks a cut'}</span>
              {'\n'}
              <span className='t-k'>{'export default function'}</span> <span className='t-f'>{'TasksBoardPage'}</span>
              {'() {\n  '}
              <span className='t-k'>{'const'}</span>
              {' { tasks, projectNames } = '}
              <span className='t-f'>{'useLoaderData'}</span>
              {'<{ tasks: Task[]; projectNames: Record<string, string> }>();\n  '}
              <span className='t-k'>{'return'}</span>
              {' (\n    …\n    <ul>\n      {tasks.'}
              <span className='t-f'>{'map'}</span>
              {
                '((task) => (\n        <li key={task.id}>\n          <strong>{task.title}</strong> … {projectNames[task.projectId] ?? task.projectId} …\n          <'
              }
              <span className='t-f'>{'Form'}</span>
              {' method='}
              <span className='t-s'>{"'post'"}</span>
              {'>\n            <'}
              <span className='t-f'>{'CsrfInput'}</span>
              {' />\n            <input type='}
              <span className='t-s'>{"'hidden'"}</span>
              {' name='}
              <span className='t-s'>{"'taskId'"}</span>
              {' value={task.id} />\n            <button type='}
              <span className='t-s'>{"'submit'"}</span>
              {'>{task.status.'}
              <span className='t-f'>{'replace'}</span>
              {'('}
              <span className='t-s'>{"'_'"}</span>
              {', '}
              <span className='t-s'>{"' '"}</span>
              {')}</button>\n          </'}
              <span className='t-f'>{'Form'}</span>
              {'>\n        </li>\n      ))}\n    </ul>\n  );\n}'}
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
              <span>one TaskService, injected in the API and the page</span>
              <span style={{ color: C.text }}>samples/13-fullstack-app</span>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '88px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'center' }}>
          <div style={{ flex: '1 1 380px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker' style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <span aria-hidden='true' style={{ width: 8, height: 8, background: C.accent }}></span>built for agents
            </div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 46px)', lineHeight: 1.08, letterSpacing: '-0.02em' }}>
              An agent writes it, tests it and runs it.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6, fontSize: 17 }}>
              Each package says how to use it. The workspace says what a change touches and what is already decided.
              Typed contracts turn a wrong guess into a build error, before it reaches production.
            </p>
            <p className='t-mono' style={{ margin: 0, fontSize: 12.5, color: C.muted, lineHeight: 1.6 }}>
              measured: typescript/dx-bench times what a coding agent pays to ship an app, in tokens, iterations and
              success.
            </p>
          </div>
          <div style={{ flex: '1 1 560px', minWidth: 0, border: `1px solid ${C.border}`, background: C.raised }}>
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
              <span style={{ marginLeft: 8 }}>agent session</span>
            </div>
            <div
              className='t-mono'
              style={{ padding: '18px 20px', fontSize: 13.5, lineHeight: 2, overflowX: 'auto', whiteSpace: 'pre' }}
            >
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami context pack --project web\n'}
              <span className='t-c'>{'  # the files and AI.md to read, with a token estimate'}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami test --impacted\n'}
              <span className='t-c'>{'  # only the projects the change touches'}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami build\n'}
              <span className='t-c'>{'  # a caller of a changed contract fails here'}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami serve web\n'}
              <span className='t-c'>{'  # serves web at http://localhost:3000'}</span>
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
              flex: '1 1 200px',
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
              In every framework package: the methods, one canonical example, the limits.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 200px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <span className='t-mono' style={{ color: C.accent, fontSize: 14 }}>
              AGENTS.md + skills
            </span>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              How to build, test and add code here. Skills install with the extensions.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 200px',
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
              Settled choices, one file each. An agent reads one before it changes it.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 200px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <span className='t-mono' style={{ color: C.accent, fontSize: 14 }}>
              typed contracts
            </span>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              A changed endpoint fails the build of every caller, Go or TypeScript.
            </p>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div className='t-mono t-kicker' style={{ marginBottom: 14 }}>
          on by default
        </div>
        <h2 style={{ margin: '0 0 32px', fontSize: 'clamp(30px, 4vw, 42px)', letterSpacing: '-0.02em' }}>
          Decided once, on for every page.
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
              gap: 16,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 20 }}>Secure</h3>
            <ul className='t-list'>
              <li>
                <span>CSP and security headers on every React route.</span>
              </li>
              <li>
                <span>A CSRF check on every action.</span>
              </li>
              <li>
                <span>
                  <code>.secure()</code> on a layout protects its pages and their data endpoints.
                </span>
              </li>
              <li>
                <span>Server data is escaped. No token reaches the HTML.</span>
              </li>
              <li>
                <span>The page cache keys on the user and the query.</span>
              </li>
            </ul>
          </div>
          <div
            style={{
              flex: '1 1 340px',
              minWidth: 0,
              background: C.bg,
              padding: 28,
              display: 'flex',
              flexDirection: 'column',
              gap: 16,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 20 }}>Designed</h3>
            <ul className='t-list'>
              <li>
                <span>
                  <code>@putnami/ui</code>: theme, dark mode, layout, forms, overlays.
                </span>
              </li>
              <li>
                <span>Theme styles rendered on the server.</span>
              </li>
              <li>
                <span>CSS Modules built in. Tailwind compiles at build when you add it.</span>
              </li>
              <li>
                <span>The build fails on a missing translation.</span>
              </li>
              <li>
                <span>
                  <code>putnami i18n translate</code> drafts the rest.
                </span>
              </li>
            </ul>
          </div>
          <div
            style={{
              flex: '1 1 340px',
              minWidth: 0,
              background: C.bg,
              padding: 28,
              display: 'flex',
              flexDirection: 'column',
              gap: 16,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 20 }}>Rendered your way</h3>
            <ul className='t-list'>
              <li>
                <span>Server rendering by default, Suspense streamed.</span>
              </li>
              <li>
                <span>
                  <code>.static()</code> renders a page at build.
                </span>
              </li>
              <li>
                <span>
                  <code>{'.static({ revalidate: 60 })'}</code> for incremental pages.
                </span>
              </li>
              <li>
                <span>Islands for the interactive parts.</span>
              </li>
              <li>
                <span>A failed hydration keeps the server HTML.</span>
              </li>
            </ul>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'flex-start' }}>
          <div style={{ flex: '1 1 340px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>polyglot</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 42px)', lineHeight: 1.1, letterSpacing: '-0.02em' }}>
              Talk to any service, in any language.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              A Putnami service publishes its contract as OpenAPI, and as Protobuf with the proto plugin. Go and
              TypeScript callers get a generated, typed client. Any other language reads the same contract.
            </p>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              An outside HTTP API extends the same client base, with retries, circuit breaker, tracing and auth.
            </p>
            <a href='/docs/frameworks/typescript/smart-client' style={{ fontWeight: 600 }}>
              Service clients →
            </a>
          </div>
          <div style={{ flex: '1 1 560px', minWidth: 0, border: `1px solid ${C.border}`, background: C.surface }}>
            <div
              className='t-mono'
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                flexWrap: 'wrap',
                gap: 8,
                padding: '14px 20px',
                borderBottom: `1px solid ${C.border}`,
                fontSize: 12.5,
                color: C.muted,
              }}
            >
              <span>
                your app · <span style={{ color: C.text }}>@putnami/client</span>
              </span>
              <span>calls</span>
            </div>
            <div style={{ display: 'flex', flexDirection: 'column' }}>
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: '8px 16px',
                  padding: '16px 20px',
                  borderBottom: `1px solid ${C.border}`,
                }}
              >
                <span
                  className='t-mono'
                  style={{
                    flex: '0 0 auto',
                    fontSize: 12,
                    border: `1px solid ${C.accent}`,
                    color: C.accent,
                    padding: '3px 8px',
                  }}
                >
                  go
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>A Putnami Go service</span>
                <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                  generated client · json or proto
                </span>
              </div>
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: '8px 16px',
                  padding: '16px 20px',
                  borderBottom: `1px solid ${C.border}`,
                }}
              >
                <span
                  className='t-mono'
                  style={{
                    flex: '0 0 auto',
                    fontSize: 12,
                    border: `1px solid ${C.accent}`,
                    color: C.accent,
                    padding: '3px 8px',
                  }}
                >
                  ts
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>A Putnami TypeScript service</span>
                <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                  generated client · sse, websocket
                </span>
              </div>
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: '8px 16px',
                  padding: '16px 20px',
                  borderBottom: `1px solid ${C.border}`,
                }}
              >
                <span
                  className='t-mono'
                  style={{
                    flex: '0 0 auto',
                    fontSize: 12,
                    border: `1px solid ${C.blue}`,
                    color: C.blue,
                    padding: '3px 8px',
                  }}
                >
                  openapi
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>Any OpenAPI service</span>
                <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                  third-party contract
                </span>
              </div>
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'center',
                  gap: '8px 16px',
                  padding: '16px 20px',
                }}
              >
                <span
                  className='t-mono'
                  style={{
                    flex: '0 0 auto',
                    fontSize: 12,
                    border: `1px solid ${C.blue}`,
                    color: C.blue,
                    padding: '3px 8px',
                  }}
                >
                  connect
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>Any Connect service</span>
                <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                  connect transport
                </span>
              </div>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div className='t-mono t-kicker' style={{ marginBottom: 14 }}>
          the rest of the app
        </div>
        <h2 style={{ margin: '0 0 28px', fontSize: 'clamp(28px, 3.4vw, 36px)', letterSpacing: '-0.02em' }}>
          The API lives next to the pages.
        </h2>
        <div
          style={{ display: 'flex', flexWrap: 'wrap', gap: 1, background: C.border, border: `1px solid ${C.border}` }}
        >
          <div
            style={{
              flex: '1 1 200px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 17 }}>API</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Validation, OpenAPI, typed errors, file uploads.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 200px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 17 }}>Data</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              PostgreSQL repositories, migrations, storage.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 200px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 17 }}>Auth</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Sessions, OAuth, signed cookies.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 200px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 17 }}>Realtime and jobs</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              WebSockets, SSE, events, recurring jobs.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 200px',
              minWidth: 0,
              background: C.bg,
              padding: 22,
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <h3 style={{ margin: 0, fontSize: 17 }}>Production</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Health checks, telemetry, logs, a graceful stop.
            </p>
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
              Bun alone is enough.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              Add the Putnami CLI when the app joins a workspace with other services.
            </p>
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
            {' bun create @putnami my-app\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' cd my-app && bun install && bun dev\n\n'}
            <span className='t-c'>{'# in a workspace: the app and the services it runs with'}</span>
            {'\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami compose my-app'}
          </div>
        </div>
      </section>
    </main>
  ));
