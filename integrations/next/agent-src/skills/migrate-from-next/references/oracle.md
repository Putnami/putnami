# The oracle

The oracle decides whether the migration is done: the app's own end-to-end
tests plus characterization tests written for the migration, green against
the Next.js app before the first change, then green against the Putnami app.

## Writing characterization tests

- Keep the suite at the repository root, where the adoption left the app's
  own Playwright or Cypress suite, never in the Next.js app's directory,
  which goes at the end of the migration. Run it with the root's script.
- Reach the app through HTTP and the browser only: no import of app code
  (it moves), no Next.js internals, no cookie names, no exact redirect
  status (any 3xx is a redirect) and no host in `Location` (compare the
  path and query).
- Cover what the plan lists: one test per route handler and method
  (status, content type, body shape, refusal without a session), per page
  (it renders, its main interaction), per server action (through the UI
  that calls it), the middleware's redirects, uploads and their size
  limits, streams (the client renders the whole stream, not only its first
  chunk).
- Read the database only to set up what no route can create.
- Pin what a user sees, not what the code does: when a Next.js behavior is
  invisible (a toast that never mounts), pin the visible outcome.
- Make the server command an environment variable of the test config, so
  the same suite runs against `next dev` and against the Putnami
  executable without a change.
- Stand in for external services (blob storage, model providers) with
  local fakes, so the suite runs without accounts.
- Run it against `next start`, the production build, before the move: a
  production server answers and hydrates faster than `next dev`, so a race the
  slow server hid shows there: a stop button gone before the test sees it, a
  focus set by a timer after the page opened. Fix the race on Next.js, or hold
  the answer back in the test, so that the faster Putnami server does not
  expose it as a failure of the migration.
- Run it twice on Next.js: a test that fails once there is flaky on both
  sides, and says nothing about the migration. Repeat the tests that submit a
  form, `--repeat-each 5` under Playwright: one submitted before hydration goes
  out as a plain form, on some runs only.
- Never wait for `networkidle`: `putnami serve` holds an event stream open on
  each page, so the wait never ends there. Wait for what the page shows.
- A state shown until the first byte of an answer, such as a stop button while
  a chat starts, may last too short to see once the server answers faster.
  Hold the answer back in the test, with `page.route` under Playwright.

## Running it on Putnami

- Against `putnami serve <name> --port <port>`, which answers on localhost
  at the port the tests expect, while you iterate; then against the
  production executable, `putnami build --projects <name> --types
  --compile`, started from the project folder with `NODE_ENV=production` and
  that port in `PORT`. Database
  migrations run before it starts, as the Next.js build script ran them.
- While routes move, neither app serves every URL: run the oracle against
  the Putnami app, with a temporary middleware that forwards to the Next.js
  app what no Putnami route answers ([During the move](#during-the-move)).
- Run it three times in a row before you call it green.
- A test may change only when it pins a duration or a detail no user sees;
  say which and why in the commit.

## During the move

A temporary middleware of the Putnami app forwards to the Next.js app,
started beside it, each request no Putnami route matches, or only the
project's catch-all not-found page, so one origin serves the whole app.
Delete it in the Finish step.

```ts
// src/lib/next-bridge.ts: temporary, until the Next.js app is gone
import { HttpResponse, type HttpMiddleware } from "@putnami/application";

const nextApp = process.env["NEXT_BRIDGE_URL"];

export const nextBridge: HttpMiddleware = async (ctx, next) => {
  const answer = await next();
  // no route matched, or only the catch-all not-found page did
  const unmatched = answer === undefined || (answer.status === 404 && (ctx.route ?? "").endsWith("*"));
  if (!nextApp || !unmatched) return answer;
  const url = new URL(ctx.req.url);
  const forwarded = await fetch(new URL(url.pathname + url.search, nextApp), {
    method: ctx.req.method,
    headers: ctx.req.headers,
    body: ["GET", "HEAD"].includes(ctx.req.method) ? undefined : await ctx.req.arrayBuffer(),
    redirect: "manual",
  });
  return HttpResponse.from(forwarded);
};
```

Register it first in `main.ts` with `http().use(nextBridge)`, start
`next start` on another port, and set `NEXT_BRIDGE_URL` to its origin.
