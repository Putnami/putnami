# ADR 0003 — Serve the development client with Bun's dev server

- **Status**: accepted
- **Scope**: `@putnami/web` (`typescript/framework/web`), with the dev server of `@putnami/application`

## Context

In development an edit to a page, layout or component must reach the open
browser in under a second, keep React state, and fall back to a full reload
when it cannot be applied. The production client is one `bun build
--production --splitting` bundle with hashed names, rebuilt whole by the
generate step: no module has a stable id, and nothing in the browser can swap
one. Two ways reach the outcome:

1. a development build of our own, unminified with stable module ids, plus a
   module registry, an update socket, the React Fast Refresh transform and
   runtime, and an error overlay, all written and kept here;
2. Bun's own dev server: `Bun.serve` with an HTML import and
   `development: { hmr: true }` bundles the client per module, serves it with
   an update socket, applies the React Fast Refresh transform, and shows build
   errors with their file and line in the page.

## Decision

- **Bun's dev server serves the development client.** `putnami-dev` owns the
  port the browser opens: it serves the client entry a generate hook wrote for
  development through an HTML import with hot updates, and proxies every other
  request to the served child. A probe on Bun 1.4 applied a component edit in
  about 30 ms and kept its `useState` value.
- **The generated development entry accepts what Fast Refresh cannot.** A page
  or layout module exports a builder object, not a component, so Bun's
  boundary check would reload the page. The entry accepts the updates of each
  page, layout, error and not-found module it imports, registers the new
  component under the module's id, and asks React Fast Refresh to apply it.
  Anything else, such as a new route that rewrites the entry, reloads.
- **The production client is untouched.** Generation writes the development
  entry only when `putnami-dev` asks for it in `serve` mode. It still runs the
  client build for the stylesheets the server links and the CSS Module names
  it adopts, but registers none of its scripts; the hot update runtime lives
  in a `.dev.*` module that the production bundle check refuses.

## Consequences

- An edit reaches the open page as a module transform, not a bundle rebuild;
  the client build that generation still runs for stylesheets happens beside
  it, and a stylesheet it changes is swapped in the page once the server
  serves it.
- The development client depends on Bun's dev server behavior (the HTML
  import, `import.meta.hot.accept` with a dependency, its `react-refresh`
  integration). `test/client/hot-update.browser.test.ts` runs the three
  together in a headless Chromium, so a Bun upgrade that changes them fails
  it. The CI image has no Chromium, so this test is not one of the
  requirement's checks: the headless checks prove the requirement in CI, and
  the local gate of a host with a Chromium (`putnami test --projects
  @putnami/web`) also runs the browser test. Without a Chromium it is skipped,
  never passed, and a missing browser never fails a gate.
- A request to the project goes through one more local hop in development.
