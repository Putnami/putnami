# Browser / server boundary

This page is for contributors to `@putnami/analytics`. An application author
needs none of it: the [AI.md](../../AI.md) quick reference covers the
application surface.

The package publishes two entries and they never share code:

| Export condition | Entry | Contains |
|------------------|-------|----------|
| `browser` (and any browser-like loader) | `src/index.browser.ts` → `src/client/**` | The tracker, `track`, `useTrack`, `data-track`, the session, the queue, the transport |
| `default` (bun/node, and the `bin/*` executables) | `src/index.ts` → `src/server/**` | The plugin, the ingest route, the page-view middleware, the sanitizer, the sink |

The boundary is enforced by the packaging tooling, not by convention: the
TypeScript extension partitions entrypoints by export condition and runs one
`bun build` per graph. Consequences when working in this package:

- Anything importing `node:crypto`, `@putnami/database`, or a server-only
  `@putnami/runtime` API must stay reachable only from `src/index.ts`. Adding
  such an import under `src/client/**` breaks the browser build loudly instead
  of shipping a broken bundle.
- `useTrack` is exported from **both** entries on purpose: a component that
  calls it also renders on the server, where it is a no-op.
- `test/entrypoints.test.ts` mirrors the published shape and fails if a server
  symbol becomes reachable from the browser entry closure.
- The browser tracker is a **build output**. `bin/generate.ts` bundles
  `src/client/entry.ts` into `.gen/<publicFolder>/analytics/analytics.<hash>.js.gz`
  and writes `.gen/http-routes.d/analytics.json`, then reports a complete
  route evaluation (`data.httpRoutes`) in its hook summary. Adding
  `"@putnami/analytics": "workspace:*"` to a project's `package.json` is what
  makes that pre-build hook run for it.
- The published package ships no `.ts` under `src/`. The entry is exported as
  `./tracker` (browser condition only) so packaging emits
  `src/client/entry.js`, and the hook bundles that file when the source is
  absent. `test/generate-hook.test.ts` covers the published shape; a hook that
  only knew the source path would break every npm consumer's build.

## How the bootstrap reaches the browser

Two paths, and which one runs depends on what produced the document.

| Document | Carries the bootstrap as | Written by |
|---|---|---|
| Server-rendered (`react()` renderer) | `window.__putnamiBootstrap.analytics` in the hydration script | The middleware writes the request slots; the renderer serializes them |
| Pre-rendered (`page().static()`), or any other HTML a handler returns as a string | `data-putnami-analytics` on an injected `<script type="module">` | The middleware, after `next()`, in `src/server/http/inject.ts` |

`@putnami/web` marks the request context (`markClientBootstrapEmitted`) when
its renderer emits the slots; the middleware injects only when that mark is
absent. Nothing is injected into a streamed body, into a response with no
`</body>` (counted as `analytics.page_view.tracker_not_injected`), or when no
tracker bundle was built. The injected id is the id the server row was written
under, so the browser enriches that row instead of minting a second view.

The attribute exists because a pre-rendered page has no CSP nonce: an inline
script would need `'unsafe-inline'`. The literal is duplicated in
`src/client/entry.ts` — nothing in the browser bundle may import from
`src/server/**` — and `test/static-page-tracker.test.ts` pins the two copies.
See [ADR 0005](../adr/0005-pre-rendered-pages-get-the-tracker-at-serve-time.md).
