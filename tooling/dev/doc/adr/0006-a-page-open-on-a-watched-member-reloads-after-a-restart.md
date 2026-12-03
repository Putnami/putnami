# ADR 0006 — A page open on a watched member reloads after a restart

- **Status**: accepted
- **Date**: 2026-12-02
- **Scope**: `@putnami/dev` (`tooling/dev`): the proxy package's member
  address and `internal/compose`, which turns it on for watched members;
  `@putnami/cli` (`tooling/cli`): the line its watch loop prints after a
  restart; the extension SDK (`tooling/extension-sdk`): a `chromium` package
  that the browser test of `putnami serve` and `@putnami/contributor` share
- **Amends**: [ADR 0005](0005-putnami-serve-starts-the-whole-system.md) §7,
  where a member's address is for programs only: on a watched member it also
  adds the reload script to a browser's navigations
- **Decisions**: `a-page-reloads-through-the-member-address`, in this
  project's `decisions/`; `the-sdk-drives-a-headless-chromium`, in the
  extension SDK's `decisions/`

## Context

Under `putnami serve`, an edit restarts the member's serve step behind its
stable address, and the CLI's watch loop prints a line that tells the person
to reload the open page. The page itself does not change. Only `bun dev`
(`putnami-dev` of `@putnami/application`) pushes edits to an open page, and
only for TypeScript. A person who runs `putnami init webapp` and then
`putnami serve webapp` must see each edit in the open page, in every
language.

Every page a person opens under `putnami serve` reaches the member through
its address: through the front proxy on a primary run, or directly on a
secondary run, which opens no front. serve-up knows when the member serves
again: a typed `ready` claim with an endpoint sets the address's backend, a
`workload` claim says that the application finished its startup, and the end
of the serve step clears the backend.

## Decision

1. **The member address adds the script.** A watched member's address adds
   `<script type="module" src="/_putnami/serve/page.js">` at the end of each
   HTML document a browser navigates to: a request with
   `Sec-Fetch-Dest: document` whose response is `text/html`. The tag carries
   the nonce of the response's `Content-Security-Policy` when the policy
   names one; the policy itself is unchanged. The address drops the
   request's `Accept-Encoding` toward the serve step, so the body arrives
   uncompressed, and it streams the body through and adds the tag after its
   last byte: a streamed page keeps streaming. An HTML parser takes a tag
   after `</html>` into the body. The page it answers is not the serve
   step's representation, so the address also drops the request's
   validators (`If-None-Match`, `If-Modified-Since`) and the response's
   (`ETag`, `Last-Modified`), and answers `Cache-Control: no-store`: a
   reload never revalidates a page that carries a stale script.
2. **One events channel per address.** `/_putnami/serve/events` on the
   address is a server-sent events channel. It sends `{"type":"reload"}` to
   each open page each time the member serves again: after a restart, after
   a member that went down comes back, and at the first start. The script
   reloads the page on that event. The address counts those times, and the
   script's URL carries the run of the address and the count the page was
   served at: a channel opened after the member served again, or by a page
   another run served, sends `reload` at once, so neither a restart between
   the page and its channel nor a new `putnami serve` is lost. The channel
   lives in serve-up, so it stays open while the serve step restarts. The
   front proxy forwards it like any other request. A browser closes a
   channel for good when its answer is not the stream, such as the front's
   `503` while no `putnami serve` runs: the script then opens it again a
   second later.
3. **The member serves once its application started.** serve-up tells the
   address that the member serves again at a serve step's `workload` claim,
   which says that its application finished its startup. A member that never
   sent one, such as a server written without a Putnami framework, serves at
   its first `server` claim. A page reloaded at a listening port alone could
   show an application whose start hooks still run.
4. **A hidden page holds no channel.** The script closes its channel when
   its page is hidden and opens it again when the page shows, and the page
   then reloads if the member served again meanwhile. Over HTTP/1.1 a browser
   opens at most six connections to a host, and each open channel holds one:
   six tabs open on one member would stall every other request to it.
5. **A navigation to a down member waits for it.** A navigation the address
   cannot forward answers `503` with a short HTML page that carries the
   script, in place of the readiness envelope, so the page reloads once the
   member serves.
6. **Everything else passes unchanged.** A request without
   `Sec-Fetch-Dest: document`, a response that is not `text/html`, a `HEAD`,
   a response the serve step still compressed, and every request to an
   unwatched member's address pass byte for byte. A program, a readiness
   poller and `putnami qualify` send no `Sec-Fetch-Dest`.
7. **The restart line says open pages reload.** The CLI's watch loop prints
   `server restarted — open pages reload` once the new server is ready, when
   serve-up supervises the run. A serve run serve-up does not supervise, such
   as `putnami build,serve`, has no reloading address, and keeps
   `server restarted — reload any open page to see the change`.
8. **The browser tests share the SDK's driver.** The DevTools-pipe driver of
   `@putnami/contributor`'s screens moves to the extension SDK's `chromium`
   package. The end-to-end test of `putnami serve` drives a headless Chromium
   through it: an edit reloads the page it holds open. The address's own
   browser test opens more tabs on one member than a browser opens
   connections to a host. A host without a Chromium, such as the CI image,
   skips both; the headless tests of the address and of serve-up prove the
   requirement everywhere. The build workflow serves the head of its
   screenshots with `--no-watch`: an open channel holds a connection, and a
   capture waits for the network to be idle.

## Consequences

- Each language reloads the same way, with no code in the TypeScript, Go or
  Python frameworks.
- A document a browser opens through a watched address is not compressed.
  The serve step answers `127.0.0.1` only, so this costs no transfer time.
- A policy whose `script-src` allows neither `'self'` nor a nonce blocks the
  script, and a policy whose `connect-src` refuses `'self'` blocks the
  channel. The page then shows the edit after a manual reload, as before.
  Both frameworks' default policies allow both.
- A page opened on the serve step's own port, not on its address, gets no
  script.
- A page in a background tab reloads when it shows again, not at the
  restart.
- The path prefix `/_putnami/serve/` of a watched address is serve-up's; an
  application route under it is not reached through the address.

## Alternatives rejected

- **The `bun dev` front under `putnami serve`.** It keeps React state through
  hot updates, but serves TypeScript only: Go and Python pages would still
  need a manual reload.
- **A reload middleware in each framework.** Three implementations of one
  behavior, kept in step by hand, and none for a server written without a
  Putnami framework.
- **The front proxy alone.** A secondary run has no front, and its address
  is the one its start output names.
- **A rewritten `Content-Security-Policy`.** The nonce and `'self'` cover the
  default policies; a rewrite would loosen a policy the person wrote.
- **A WebSocket channel.** The Go standard library has no WebSocket server;
  server-sent events need none, and an `EventSource` reconnects by itself.
