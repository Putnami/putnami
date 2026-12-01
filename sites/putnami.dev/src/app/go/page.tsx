import { page } from '@putnami/web';
import { PageMeta } from '../../components/page-meta';
import { SITE_COLORS as C } from '../../theme';

/**
 * The Go door. It follows the terminal-first design; its code panels quote
 * go/samples/service-to-service and go/templates/go-server. The page is in
 * English only, like the documentation it leads to.
 */
export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => (
    <main className='t-root'>
      <PageMeta
        title='Putnami for Go — Go services, declared once'
        description='One endpoint declaration gives the HTTP route and typed clients. Data, events, auth and telemetry come with it.'
        url='/go'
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
              <span>putnami / go</span>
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
              Go services.
              <br />
              Declared <span style={{ color: C.accent }}>once</span>.
            </h1>
            <p style={{ margin: 0, fontSize: 19, lineHeight: 1.6, color: C.textSoft, maxWidth: 540 }}>
              One endpoint declaration gives the HTTP route, typed clients and, with plugins, OpenAPI and gRPC. Data,
              events, auth and telemetry come with it. Built so a coding agent can write it, test it and run it.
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
                <span>putnami init --extension go --project api</span>
              </div>
              <a
                href='/docs/frameworks/go'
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
            <input type='radio' name='code' id='c-main' />
            <input type='radio' name='code' id='c-call' />
            <div className='t-tabbar t-mono'>
              <label htmlFor='c-api'>service/service.go</label>
              <label htmlFor='c-main'>go-server/main.go</label>
              <label htmlFor='c-call'>consumer/consumer.go</label>
            </div>
            <div
              className='t-panel t-mono'
              style={{ padding: '20px 22px', fontSize: 13, lineHeight: 1.85, overflowX: 'auto', whiteSpace: 'pre' }}
              data-tab='1'
            >
              <span className='t-c'>{'// declared once: route, input, output, errors'}</span>
              {'\napiPlugin := api.'}
              <span className='t-f'>{'New'}</span>
              {'(httpServer, '}
              <span className='t-f'>{'ClientContract'}</span>
              {'())\n\napiPlugin.'}
              <span className='t-f'>{'Register'}</span>
              {'(api.'}
              <span className='t-f'>{'Endpoint'}</span>
              {'('}
              <span className='t-s'>{'"GET"'}</span>
              {', '}
              <span className='t-s'>{'"/items/{id}"'}</span>
              {').\n    '}
              <span className='t-f'>{'Description'}</span>
              {'('}
              <span className='t-s'>{'"Get a single item by id"'}</span>
              {').\n    '}
              <span className='t-f'>{'Params'}</span>
              {'(api.'}
              <span className='t-f'>{'Type'}</span>
              {'['}
              <span className='t-t'>{'GetItemParams'}</span>
              {']()).\n    '}
              <span className='t-f'>{'Returns'}</span>
              {'(api.'}
              <span className='t-f'>{'Type'}</span>
              {'['}
              <span className='t-t'>{'Item'}</span>
              {']()).\n    '}
              <span className='t-f'>{'MayThrow'}</span>
              {'(perrors.CodeNotFound).\n    '}
              <span className='t-f'>{'Handle'}</span>
              {'(getItem))\n\napiPlugin.'}
              <span className='t-f'>{'Register'}</span>
              {'(api.'}
              <span className='t-f'>{'Endpoint'}</span>
              {'('}
              <span className='t-s'>{'"POST"'}</span>
              {', '}
              <span className='t-s'>{'"/items"'}</span>
              {').\n    '}
              <span className='t-f'>{'Body'}</span>
              {'(api.'}
              <span className='t-f'>{'Type'}</span>
              {'['}
              <span className='t-t'>{'CreateItemBody'}</span>
              {']()).\n    '}
              <span className='t-f'>{'ReturnsStatus'}</span>
              {'('}
              <span className='t-t'>{'201'}</span>
              {', '}
              <span className='t-s'>{'"Created"'}</span>
              {', api.'}
              <span className='t-f'>{'Type'}</span>
              {'['}
              <span className='t-t'>{'Item'}</span>
              {']()).\n    '}
              <span className='t-c'>{'// … the retry policy that its clients read'}</span>
              {'\n    '}
              <span className='t-f'>{'Handle'}</span>
              {'(createItem))'}
            </div>
            <div
              className='t-panel t-mono'
              style={{ padding: '20px 22px', fontSize: 13, lineHeight: 1.85, overflowX: 'auto', whiteSpace: 'pre' }}
              data-tab='2'
            >
              <span className='t-c'>{'// the composition root: main and its tests share it; … marks a cut'}</span>
              {'\n'}
              <span className='t-k'>{'func'}</span> <span className='t-f'>{'newApp'}</span>
              {'(cfg '}
              <span className='t-t'>{'ServerConfig'}</span>
              {') (*app.'}
              <span className='t-t'>{'Application'}</span>
              {', *http.'}
              <span className='t-t'>{'ServerPlugin'}</span>
              {') {\n    server := http.'}
              <span className='t-f'>{'NewServerPlugin'}</span>
              {'(http.'}
              <span className='t-t'>{'ServerConfig'}</span>
              {'{Port: cfg.Port})\n    server.'}
              <span className='t-f'>{'Use'}</span>
              {'(http.'}
              <span className='t-f'>{'Recovery'}</span>
              {'())\n    server.'}
              <span className='t-f'>{'Use'}</span>
              {'(http.'}
              <span className='t-f'>{'RequestID'}</span>
              {'())\n    server.'}
              <span className='t-f'>{'Use'}</span>
              {'(http.'}
              <span className='t-f'>{'Logging'}</span>
              {'(http.'}
              <span className='t-t'>{'LoggerOptions'}</span>
              {'{\n        Exclude: []'}
              <span className='t-k'>{'string'}</span>
              {'{'}
              <span className='t-s'>{'"/_/health"'}</span>
              {', '}
              <span className='t-s'>{'"/livez"'}</span>
              {', '}
              <span className='t-s'>{'"/healthz"'}</span>
              {', '}
              <span className='t-s'>{'"/readyz"'}</span>
              {'},\n    }))\n\n    …\n\n    a := app.'}
              <span className='t-f'>{'New'}</span>
              {'('}
              <span className='t-s'>{'"server"'}</span>
              {')\n    a.'}
              <span className='t-f'>{'Use'}</span>
              {'(server)\n    a.'}
              <span className='t-f'>{'Use'}</span>
              {'(platform.'}
              <span className='t-f'>{'NewPlugin'}</span>
              {'(platform.'}
              <span className='t-t'>{'Config'}</span>
              {'{})) '}
              <span className='t-c'>{'// /livez /healthz /readyz /version'}</span>
              {'\n    a.'}
              <span className='t-f'>{'Use'}</span>
              {'(http.'}
              <span className='t-f'>{'NewHealthPlugin'}</span>
              {'())\n    '}
              <span className='t-k'>{'return'}</span>
              {' a, server\n}'}
            </div>
            <div
              className='t-panel t-mono'
              style={{ padding: '20px 22px', fontSize: 13, lineHeight: 1.85, overflowX: 'auto', whiteSpace: 'pre' }}
              data-tab='3'
            >
              <span className='t-c'>{'// another service calls it: generated and typed,'}</span>
              {'\n'}
              <span className='t-c'>{'// no URL to format, no JSON to decode; … marks a cut'}</span>
              {'\n'}
              <span className='t-k'>{'func'}</span> <span className='t-f'>{'FetchItem'}</span>
              {'(…) (*itemsclient.'}
              <span className='t-t'>{'Item'}</span>
              {', '}
              <span className='t-k'>{'error'}</span>
              {') {\n    '}
              <span className='t-k'>{'return'}</span>
              {' items.'}
              <span className='t-f'>{'GetItems'}</span>
              {'(ctx, itemsclient.'}
              <span className='t-t'>{'GetItemsInput'}</span>
              {'{\n        Path: itemsclient.'}
              <span className='t-t'>{'GetItemsPath'}</span>
              {'{Id: id},\n    })\n}\n\n'}
              <span className='t-k'>{'func'}</span> <span className='t-f'>{'CreateItem'}</span>
              {'(…) (*itemsclient.'}
              <span className='t-t'>{'Item'}</span>
              {', '}
              <span className='t-k'>{'error'}</span>
              {') {\n    '}
              <span className='t-k'>{'return'}</span>
              {' items.'}
              <span className='t-f'>{'CreateItems'}</span>
              {'(ctx, itemsclient.'}
              <span className='t-t'>{'CreateItemsInput'}</span>
              {'{\n        Body: itemsclient.'}
              <span className='t-t'>{'CreateItemBody'}</span>
              {'{Name: name, Price: &price},\n    })\n}\n\n'}
              <span className='t-c'>{'// the binding adds the credential the provider declared'}</span>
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
              <span>one declaration → route, openapi, proto, clients</span>
              <span style={{ color: C.text }}>samples/service-to-service</span>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '88px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'center' }}>
          <div style={{ flex: '1 1 380px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker' style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <span aria-hidden='true' style={{ width: 8, height: 8, background: C.accent }}></span>one declaration
            </div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 46px)', lineHeight: 1.08, letterSpacing: '-0.02em' }}>
              Write the endpoint once. Every caller follows.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6, fontSize: 17 }}>
              The declaration holds the method, the path, the inputs, the outputs, the errors and the dependencies.
              Everything on the right comes from it, the OpenAPI and Protobuf rows through their plugins. Change it, and
              every caller that no longer fits fails its build.
            </p>
          </div>
          <div
            style={{
              flex: '1 1 560px',
              minWidth: 0,
              display: 'flex',
              flexWrap: 'wrap',
              gap: 0,
              border: `1px solid ${C.border}`,
              background: C.surface,
            }}
          >
            <div
              className='t-mono'
              style={{
                flex: '1 1 200px',
                minWidth: 0,
                padding: 22,
                borderRight: `1px solid ${C.border}`,
                display: 'flex',
                flexDirection: 'column',
                justifyContent: 'center',
                gap: 10,
                background: C.raised,
              }}
            >
              <span style={{ fontSize: 12, color: C.muted }}>you write</span>
              <span style={{ fontSize: 15, color: C.accent }}>api.Endpoint(…)</span>
              <span style={{ fontSize: 12, color: C.muted, lineHeight: 1.6 }}>
                plus <code>validate:</code> tags on your Go types
              </span>
            </div>
            <div style={{ flex: '2 1 320px', minWidth: 0, display: 'flex', flexDirection: 'column' }}>
              <div className='t-out'>
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.accent}`, color: C.accent }}>
                  http
                </span>
                <span style={{ flex: '1 1 160px', fontWeight: 600 }}>Route and validation</span>
                <span className='t-mono' style={{ fontSize: 12, color: C.muted }}>
                  400 with the failing fields
                </span>
              </div>
              <div className='t-out'>
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.accent}`, color: C.accent }}>
                  openapi
                </span>
                <span style={{ flex: '1 1 160px', fontWeight: 600 }}>The OpenAPI document</span>
                <span className='t-mono' style={{ fontSize: 12, color: C.muted }}>
                  schema/openapi.json
                </span>
              </div>
              <div className='t-out'>
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.accent}`, color: C.accent }}>
                  grpc
                </span>
                <span style={{ flex: '1 1 160px', fontWeight: 600 }}>Protobuf service and Connect</span>
                <span className='t-mono' style={{ fontSize: 12, color: C.muted }}>
                  grpc, or json over http/1.1
                </span>
              </div>
              <div className='t-out'>
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.blue}`, color: C.blue }}>
                  go
                </span>
                <span style={{ flex: '1 1 160px', fontWeight: 600 }}>A typed Go client</span>
                <span className='t-mono' style={{ fontSize: 12, color: C.muted }}>
                  generated at build
                </span>
              </div>
              <div className='t-out'>
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.blue}`, color: C.blue }}>
                  ts
                </span>
                <span style={{ flex: '1 1 160px', fontWeight: 600 }}>A typed TypeScript client</span>
                <span className='t-mono' style={{ fontSize: 12, color: C.muted }}>
                  generated at build
                </span>
              </div>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'center' }}>
          <div style={{ flex: '1 1 380px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>built for agents</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 42px)', lineHeight: 1.1, letterSpacing: '-0.02em' }}>
              An agent writes it, tests it and runs it.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6, fontSize: 17 }}>
              Each Go module says how to use it. The workspace says what a change touches and what is already decided. A
              typed contract turns a wrong guess into a build error.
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
              {' putnami context pack --project items\n'}
              <span className='t-c'>{"  # the project's agent-context document"}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami test --impacted\n'}
              <span className='t-c'>{'  # Go tests on a real Postgres that putnami test starts'}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami build\n'}
              <span className='t-c'>{'  # a caller of a changed contract fails here'}</span>
              {'\n'}
              <span style={{ color: C.muted }}>{'$'}</span>
              {' putnami serve items\n'}
              <span className='t-c'>{'  # serves items at http://localhost:3000'}</span>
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
              At the root of every Go module: the methods, one example, the limits.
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
              one composition root
            </span>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Tests build the service with the same function as main, so they cannot drift.
            </p>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 48, alignItems: 'flex-start' }}>
          <div style={{ flex: '1 1 300px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className='t-mono t-kicker'>what it saves</div>
            <h2 style={{ margin: 0, fontSize: 'clamp(30px, 4vw, 42px)', lineHeight: 1.1, letterSpacing: '-0.02em' }}>
              Less code to carry.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              The table lists what a hand-written service keeps in sync by hand, and what Putnami derives instead.
            </p>
          </div>
          <div style={{ flex: '1 1 620px', minWidth: 0, border: `1px solid ${C.border}`, background: C.surface }}>
            <div className='t-tabbar t-mono'>
              <div className='t-btab'>
                <span>code · against a hand-written service</span>
                <strong>7 things you stop writing</strong>
              </div>
            </div>
            <div style={{ padding: '8px 24px 22px' }}>
              <div style={{ overflowX: 'auto' }}>
                <table className='t-btable t-ctable t-mono'>
                  <thead>
                    <tr>
                      <th scope='col'>concern</th>
                      <th scope='col' style={{ textAlign: 'left' }}>
                        by hand
                      </th>
                      <th scope='col' style={{ textAlign: 'left' }}>
                        with putnami
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr>
                      <td>openapi document</td>
                      <td className='t-lo' style={{ textAlign: 'left' }}>
                        written, kept in sync
                      </td>
                      <td className='t-hi' style={{ textAlign: 'left' }}>
                        derived
                      </td>
                    </tr>
                    <tr>
                      <td>grpc service</td>
                      <td className='t-lo' style={{ textAlign: 'left' }}>
                        a second definition
                      </td>
                      <td className='t-hi' style={{ textAlign: 'left' }}>
                        same declaration
                      </td>
                    </tr>
                    <tr>
                      <td>typed clients</td>
                      <td className='t-lo' style={{ textAlign: 'left' }}>
                        one per caller
                      </td>
                      <td className='t-hi' style={{ textAlign: 'left' }}>
                        generated, go and ts
                      </td>
                    </tr>
                    <tr>
                      <td>input validation</td>
                      <td className='t-lo' style={{ textAlign: 'left' }}>
                        an if per field
                      </td>
                      <td className='t-hi' style={{ textAlign: 'left' }}>
                        validate: tags
                      </td>
                    </tr>
                    <tr>
                      <td>health probes</td>
                      <td className='t-lo' style={{ textAlign: 'left' }}>
                        handlers per service
                      </td>
                      <td className='t-hi' style={{ textAlign: 'left' }}>
                        one plugin
                      </td>
                    </tr>
                    <tr>
                      <td>service credentials</td>
                      <td className='t-lo' style={{ textAlign: 'left' }}>
                        headers set by the caller
                      </td>
                      <td className='t-hi' style={{ textAlign: 'left' }}>
                        injected by the binding
                      </td>
                    </tr>
                    <tr>
                      <td>test wiring</td>
                      <td className='t-lo' style={{ textAlign: 'left' }}>
                        a second graph
                      </td>
                      <td className='t-hi' style={{ textAlign: 'left' }}>
                        fork, override one
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p className='t-note'>
                The first six lines run in <code>go/samples/service-to-service</code>.
              </p>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div className='t-mono t-kicker' style={{ marginBottom: 14 }}>
          secure, operable, tested
        </div>
        <h2 style={{ margin: '0 0 32px', fontSize: 'clamp(30px, 4vw, 42px)', letterSpacing: '-0.02em' }}>
          Built in, one line each.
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
                <span>An identity resolver, then roles and scopes per route.</span>
              </li>
              <li>
                <span>
                  <code>MayThrow</code> declares each error in the contract and its clients.
                </span>
              </li>
              <li>
                <span>A rate limit middleware.</span>
              </li>
              <li>
                <span>Signing keys that rotate.</span>
              </li>
              <li>
                <span>A panic answers 500 and the service stays up.</span>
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
            <h3 style={{ margin: 0, fontSize: 20 }}>Operable</h3>
            <ul className='t-list'>
              <li>
                <span>
                  <code>/livez</code>, <code>/readyz</code>, <code>/version</code> from one plugin.
                </span>
              </li>
              <li>
                <span>Structured logs with a request ID.</span>
              </li>
              <li>
                <span>OpenTelemetry metrics, traces and logs.</span>
              </li>
              <li>
                <span>
                  A clean stop on <code>SIGTERM</code>.
                </span>
              </li>
              <li>
                <span>Context deadlines on every call.</span>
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
            <h3 style={{ margin: 0, fontSize: 20 }}>Tested</h3>
            <ul className='t-list'>
              <li>
                <span>Fork the container, override one dependency.</span>
              </li>
              <li>
                <span>
                  <code>putnami test</code> gives each run a real Postgres.
                </span>
              </li>
              <li>
                <span>Tests and main share one composition root.</span>
              </li>
              <li>
                <span>
                  Plain <code>go test</code> underneath.
                </span>
              </li>
              <li>
                <span>A changed contract fails its callers at build.</span>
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
              Your Go service publishes its contract as OpenAPI with the openapi plugin, and as Protobuf with the proto
              plugin. Go and TypeScript callers get a generated, typed client. Any other language reads the same
              contract.
            </p>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              Your own <code>.proto</code> services run on grpc-go, next to the declared ones.
            </p>
            <a href='/docs/frameworks/go' style={{ fontWeight: 600 }}>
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
                your service · <span style={{ color: C.text }}>go.putnami.dev</span>
              </span>
              <span>called by, and calls</span>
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
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.accent}`, color: C.accent }}>
                  ts
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>A Putnami TypeScript app</span>
                <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                  generated client · same contract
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
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.accent}`, color: C.accent }}>
                  go
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>Another Putnami Go service</span>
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
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.blue}`, color: C.blue }}>
                  grpc
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>Any gRPC service</span>
                <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                  grpc-go · any .proto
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
                <span className='t-mono t-tag' style={{ border: `1px solid ${C.blue}`, color: C.blue }}>
                  connect
                </span>
                <span style={{ flex: '1 1 200px', minWidth: 0, fontWeight: 600 }}>Browsers and REST callers</span>
                <span className='t-mono' style={{ fontSize: 12.5, color: C.muted }}>
                  json over http/1.1
                </span>
              </div>
            </div>
          </div>
        </div>
      </section>
      <section style={{ maxWidth: 1200, margin: '0 auto', padding: '72px 24px 40px' }}>
        <div className='t-mono t-kicker' style={{ marginBottom: 14 }}>
          the rest of the service
        </div>
        <h2 style={{ margin: '0 0 28px', fontSize: 'clamp(28px, 3.4vw, 36px)', letterSpacing: '-0.02em' }}>
          Explicit wiring, nothing hidden.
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
            <h3 style={{ margin: 0, fontSize: 17 }}>Data</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              A Postgres pool, SQL migrations, a unit of work.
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
            <h3 style={{ margin: 0, fontSize: 17 }}>Events</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Typed topics, broadcast or one consumer.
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
            <h3 style={{ margin: 0, fontSize: 17 }}>Storage and cache</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Files and a cache behind one interface each.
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
            <h3 style={{ margin: 0, fontSize: 17 }}>Config</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Typed structs from the environment, with defaults.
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
            <h3 style={{ margin: 0, fontSize: 17 }}>Bounded work</h3>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.5, fontSize: 14.5 }}>
              Parallel fan-out with a limit and a deadline.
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
              One command, then your loop.
            </h2>
            <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6 }}>
              The workspace, a <code>go-server</code> project and its tests. Add a TypeScript app next to it when you
              need one.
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
            {' putnami init --extension go --project api\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami test api\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami serve api\n\n'}
            <span className='t-c'>{'# every day: only what the change touches'}</span>
            {'\n'}
            <span style={{ color: C.muted }}>{'$'}</span>
            {' putnami lint,test,build --impacted'}
          </div>
        </div>
      </section>
    </main>
  ));
