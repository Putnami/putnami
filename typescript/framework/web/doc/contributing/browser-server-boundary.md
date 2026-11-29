# Browser / server boundary

This page is for contributors to `@putnami/web`. An application author needs
none of it: the [AI.md](../../AI.md) quick reference covers the application
surface.

The package publishes two entries and they never share code:

| Export condition | Entry | Contains |
|------------------|-------|----------|
| `browser` (and any browser-like loader) | `src/index.browser.ts` → `src/client/**` | Client components, hooks, router, DOM document helper |
| `default` (bun/node, and the `bin/*` executables) | `src/index.ts` → `src/ssr/**` | SSR renderer, plugin, loaders/actions, static generation |

The boundary is enforced by the packaging tooling, not by convention: the
TypeScript extension partitions entrypoints by export condition and runs one
`bun build` per graph, so `--splitting` can only emit shared chunks *inside* a
graph. Server-only code therefore cannot land in a chunk the published browser
entry imports, even though `src/ssr/index.ts` legitimately re-exports client
components. The browser graph is built with bun's `browser` target, so the
`browser` export condition and the package.json `browser` field both apply.

Consequences when working in this package:

- Anything importing a server-only `@putnami/runtime` API (`useContext`,
  `runInContext`, `useLogger`, ...) must stay reachable only from
  `src/index.ts`. Adding such an import under `src/client/**` breaks the
  browser build loudly instead of shipping a broken bundle.
- The package.json `browser` map (`document.helper.ts` →
  `document.helper.browser.ts`) still matters in source/dev mode, where
  workspace consumers resolve `@putnami/web` to `src/*.ts` and run their own
  client build. It is a per-module redirect, not the containment mechanism.
- `test/entrypoints.test.ts` mirrors the published shape and fails if an SSR
  symbol or a server-only runtime import becomes reachable from the browser
  entry closure.
