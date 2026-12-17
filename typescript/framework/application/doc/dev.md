# Serve in development without the Putnami CLI

`putnami-dev` serves a project in development with Bun alone. It runs the
generate step (`putnami-generate`, see [generate](generate.md)), serves the
project under Bun's watch, and generates again after each change under `src/`,
so a new route file answers without a manual restart. An edit to an existing
file reloads the server through Bun's watch. It needs neither the Putnami CLI
nor a `putnami.workspace.json`.

It ships with `@putnami/application`, and the `typescript-server` and
`typescript-web` templates declare it as their `dev` script:

```json
{
  "scripts": {
    "dev": "putnami-dev"
  }
}
```

```bash
bun dev
```

It runs at dev time only. A production request never reaches it.

## What it does

1. Watches `src/`, then runs the generate step in `serve` mode, as
   `putnami serve` does.
2. Serves the project's serve entry in a child Bun process,
   `bun run --no-orphans --watch --port=<port> <entry>`, with `NODE_ENV=development`
   (unless set), `PORT` and `PUTNAMI_PROJECT_ROOT`. The port is the one you
   chose, or 0 when you chose 0 or the project has a development client (see
   below): the dev server never picks a port for the child. It reads the
   child's output, which it passes on, and learns the child's port from the
   child's own ready claim: the server endpoint of the `putnami.ready` record
   the HTTP server prints when it listens, which a Putnami application prints
   whatever its log level. A cycle reports the server started once the child
   claims it listens, on the port you chose when you chose one; a listener on
   the port never counts, as it can be another process. Before the first start
   on a port you chose, the dev server checks that nothing answers on it on the
   loopback (127.0.0.1 and ::1), and fails the start without starting the
   server when something does. A server that exits first, a port another
   process holds (`port N is in use by another process`, from that check or
   from the child), or no claim within 60 seconds is reported instead. A server whose modules throw keeps watching under Bun's
   watch: the next change ends the wait and runs a cycle.
3. A change waits 30 ms for the changes saved with it, and a file that came and
   went in that time (a tool's temporary file) is no change; a folder moved
   out of `src/` is. A change saved
   while a cycle runs runs one more cycle afterwards, unless the cycle listed
   its files with the same contents. FSEvents, on macOS, can report the
   writes made shortly before the watch opened this way. Editor scratch files
   (Vim swap and backup files, `4913`, Emacs `.#` locks, JetBrains safe writes,
   `.tmp`) are ignored.
4. Bun's watch reloads the server in place when a module it loaded changes:
   an edited source, or a generated route loader
   (`.api-application.gen.ts`, `.react-application.gen.tsx`,
   `.static.gen.ts`). A reload starts the whole application again, so it
   rereads every generated file it reads at start too.
5. Each change runs the generate step again while the server keeps running.
   When the step changed no file a running server reads, or changed a route
   loader the server already loaded (a new route file, a page whose bundle
   changed), Bun's watch serves the result, and the dev server restarts
   nothing; it waits for the reloaded server to claim its port again and stay
   up 500 ms (a port that refuses connections in that time holds the wait
   back), and when the reload exits instead (a deleted route a stale module
   still imports), it starts the server again. A reload on port 0 binds a new
   port: without a development client, the dev server prints
   `serving on port N` again. The route inventory
   (`.gen/http-routes.d/application.json`, `.gen/schema/http-routes.json`) has
   no runtime reader and never restarts the server. When the step changed
   other files Bun's watch cannot see, or created a loader the server never
   loaded, or no server listens, the dev server stops the server and starts
   it again. The step is deterministic, so an edit that changes no generated
   file costs Bun's one reload.

   Bun's watch can start its reload while the step still writes: a file the
   step writes after the route loader, such as a pre-rendered page or the
   static build version, may then be read at its previous content until the
   next change. A restart of the dev command, or the next save, reads it
   fresh.
6. When the step fails, it prints the error and the dev server restarts
   nothing; Bun's watch still reloads a module the step rewrote before it
   failed. The next change runs the step again, and restarts the server once
   it succeeds.
7. A restart stops the server with SIGTERM and kills it after 300 ms: a dev
   restart does not wait for open streams to drain. A server that exits on its
   own starts again after the next change, and a cycle that fails for any
   other reason is printed while the command keeps watching.

The serve entry is the one `putnami serve` serves: the `./serve` export of
`package.json`, a path or a condition map read as `default`, then `bun`, then
`node`. It needs Bun 1.4 or later, for `--no-orphans`.

The entry must start a Putnami application: the dev server serves the port the
application announces with its `putnami.ready` record on stdout, and nothing
else. An entry that calls `Bun.serve` itself prints no such record, so the
first cycle fails after 60 seconds.

## A development client with hot updates

Each generate hook receives `devClient: true` in its context, with the `serve`
mode. A hook that builds a browser client may then write a development client
instead (a `build` never does):
`.gen/putnami-dev/client.json` names an HTML file, whose module script is the
client, and the `src` of the page script it replaces. `@putnami/web` does, and
registers no production script (see its `doc/hot-updates.md`). A hook may also
list its stylesheets in `.gen/putnami-dev/stylesheets.json`, as `{ key: href }`
with a key that outlives the hashed name: after each cycle, the dev server
sends `stylesheet` with the new `href` and the `previous` one for each key
whose href changed.

When that file exists, `putnami-dev` opens a front on the port and serves the
server behind it on port 0: the front forwards only to the port the server
claimed, and follows each claim of a reload. With the front:

- each HTML page the server answers loads the client from Bun's own dev server
  (an HTML import with `development: { hmr: true }`) in place of the script it
  replaces, with `blob:` added to its `script-src`;
- every other request, and every WebSocket upgrade, reaches the server with
  the host the browser asked for; a request made while the server restarts
  waits for the new one. One window remains: when Bun's watch reloads the
  server on its own after a content edit, the old port is free until the
  reloaded server claims its new one, and a request made in that window can
  reach a process that binds that port first;
- `/_putnami/dev/events` is an events channel (server-sent events) to each open
  page: `server` each time the server logs that it is ready again, after a
  start or a restart; `error` when a changed source under `src/` does not
  parse, the generate step failed or the server failed to start or exited;
  `recovered` once that is fixed; `stylesheet` with the `href` of a changed
  stylesheet; and `reload`. `DevServer.broadcast(event)` sends one.
- an error carries what a framework mistake reports (`code`, `message`, `fix`,
  `docs`, `file` and `line`): the dev server transpiles each changed source to
  find the file and line of a syntax error, and reads the `File:`, `Fix:` and
  `Docs:` lines a mistake prints when the generate step or the server start
  fails. A page opened while an error stands receives it first.
- a page that loads no development client, such as a static page, gets a small
  script from `/_putnami/dev/page.js` that listens to the same channel: it
  reloads when the server answers again and shows each error;
- `server` waits while a source does not parse or the generate step failed, so
  a page keeps what it shows until the error is fixed; after a cycle that
  neither restarted nor reloaded the server, the dev server sends it once the
  server's claim stands, so the page revalidates all the same;
- a proxied request carries `X-Forwarded-For`, `X-Forwarded-Proto` and
  `X-Forwarded-Host`; a WebSocket upgrade opens the child's socket first and
  answers with the subprotocol the child chose.

A project without a development client is served as before, on the port.

## Options

| Option | Meaning |
|---|---|
| `--project <dir>` | Project directory. Default: the working directory. |
| `--port <n>` | Port to serve on, 0 for one the system picks: the command prints `serving on port N` with the port it bound. Default: `PORT`, else 3000. |
| `--entry <file>` | Serve entry, relative to the project. It must start a Putnami application, which announces that it serves with a `putnami.ready` record. |
| `--debug` | Pass `debug` to each hook and print its debug logs. Without it, the command prints the hooks' warnings and errors. |
| `-h`, `--help` | Show the help. |

It exits with 0 on SIGINT or SIGTERM, after it stopped the server, 1 when the
project has no serve entry or the Bun is older than 1.4, and 2 on a usage
error. A stop waits for a generate step that runs to end.

## A start without generated routes

A scanned `api()` or `react()` route folder needs its generated loader under
`.gen/`. When the folder holds a route file (a `get.ts`, `route.ts` and the
like, or a `page.tsx` or `layout.tsx`) and neither a preloaded module, a
registered loader (a packaged workload) nor the generated loader is there,
`start()` fails once the plugins have warmed up, before migrations run or any
plugin starts, with `MissingGeneratedRoutesError`, whose message names the
command that writes the loader, `bun run putnami-generate`, instead of serving
none of those routes. `prepare()` alone, which the migration command runs,
serves no route and does not fail. `putnami serve`, `putnami build` and
`putnami-dev` run the generate step first, so they never meet it.
