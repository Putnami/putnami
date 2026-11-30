# Hot updates in development

Under `putnami-dev` (`bun dev`, see `@putnami/application`'s `doc/dev.md`), an
edit reaches the open page without a reload:

| Edit | What the open page does |
|---|---|
| A component module (every export a component) | Bun's dev server applies it with React Fast Refresh: state is kept. |
| A page, layout, error or not-found module | The development entry accepts it and refreshes the route's component: state is kept. |
| A loader, an action, an `api()` handler, any server module | The server restarts; once it answers, the page revalidates its loaders. |
| A new or removed route file | The route table changes: the page reloads, without hydrating twice. |
| A static page, or a page with islands only | It loads no development client: a small script reloads it once the server answers again, and shows each error. |
| A client module that does not build | Bun's overlay shows the file and line, alone; the next good edit clears it. A page opened meanwhile shows Bun's build error page, which reloads once fixed. |
| A server module that does not parse, a failed generate step, a server that fails to start | The page shows the error with its file and line, and the fix and documentation page a framework mistake names, until it is fixed. |

The client is served by Bun's own dev server, not by the production bundle
(see [ADR 0003](adr/0003-the-dev-client-is-served-by-bun-dev-server.md)). The
production build, and every production request, carry none of it.

## Keeping a page's state

React Fast Refresh keeps the state of a page or layout only when the project
resolves `react-refresh`, the runtime Bun's dev server then registers
components with. The `typescript-web` template declares it:

```json
{
  "devDependencies": {
    "react-refresh": "^0.18.0"
  }
}
```

Without it, an edited component module still updates in place, an edited page
or layout reloads the page, and generation warns once.

## Content Security Policy

Bun's dev server loads each update as a `blob:` module script. In development,
`putnami-dev` adds `blob:` to the `script-src` of each page it serves; the
production policy is unchanged.

## Stylesheets

Under `putnami-dev`, generation still builds the stylesheets the server links
(see [styling](styling.md)) and lists each one in
`.gen/putnami-dev/stylesheets.json`, under the module that loads it. After a
stylesheet edit, the dev server sends the open pages the new hashed `href` and
the `previous` one, and the page swaps that `<link rel="stylesheet">` alone,
keeping the old sheet until the new one loads: no reload and no flash. A
stylesheet that a component module imports is also applied at once by Bun's
dev server. `DevServer.broadcast({ type: 'stylesheet', href, previous })`
sends the same event from anything else that bundles stylesheets.
