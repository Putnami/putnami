# The oracle

The oracle decides whether the migration is done: the app's own end-to-end
tests plus characterization tests written for the migration, green against
the Next.js app before the first change, then green against the Putnami app.

## Writing characterization tests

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
- Run it twice on Next.js: a test that fails once there is flaky on both
  sides, and says nothing about the migration.

## Running it on Putnami

- Against `putnami serve <name> --port <port>`, which answers on localhost
  at the port the tests expect, while you iterate; then against the
  production executable, `putnami build --projects <name> --types
  --compile`, started from the project folder with `NODE_ENV=production` and
  that port in `PORT`. Database
  migrations run before it starts, as the Next.js build script ran them.
- Run it three times in a row before you call it green.
- A test may change only when it pins a duration or a detail no user sees;
  say which and why in the commit.
