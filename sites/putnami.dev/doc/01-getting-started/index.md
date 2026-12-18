# Getting started

From an empty directory, paste this block into your shell:

```bash
curl -fsSL https://putnami.dev/install.sh | bash
export PATH="$HOME/.putnami/bin:$PATH"
putnami init webapp
putnami serve webapp
```

The first line installs the `putnami` CLI under `~/.putnami`. The second line
makes `putnami` reachable in the shell you are in. `putnami init webapp`
creates a workspace with a web app named `webapp`, and `putnami serve webapp`
runs it.

Already on Bun and would rather skip the CLI for now?
`bun create @putnami my-app` creates a web app with Bun alone:
[TypeScript Getting Started](/docs/frameworks/typescript/getting-started)
takes you from there.

## See it

This is the same block, run in an empty directory named `hello`, from a new
home directory, and sped up. `…` marks output left out.

```recording
$ curl -fsSL https://putnami.dev/install.sh | bash
→ Downloading Putnami CLI...
…
✓ Downloaded
✓ Integrity verified (sha256:77e3b1c33518ce06689ade16f26d81f9604167b6cea187cc1bb879a70c3a1196)
…
✓ putnami 0.6.2
…
✨ Done
…
$ export PATH="$HOME/.putnami/bin:$PATH"
$ putnami init webapp
  …
  → Initializing workspace…
  ✓ Git repository initialized
  …
  ✓ @putnami/typescript@0.6.2
  …
  ✓ Installed bun 1.4.5 under the Putnami home
  …
  Created project webapp from template typescript-web (@putnami/typescript)
  …
  ✓ Workspace ready: hello
  …
$ putnami serve webapp
  …
  [watch] starting...
  …
  serve(webapp) ● [putnami] 🤖 ready
  system 87b37a1101251060: 1 member(s) (isolation none, primary run)
    index http://localhost:3000/
    /webapp  http://127.0.0.1:25796  ready in 77ms  (no injected configuration, watch)
      http://webapp.localhost:3000/

  open http://127.0.0.1:25796  or  http://webapp.localhost:3000/
  http://localhost:3000/ is an index of the members, not an app
--- browser http://webapp.localhost:3000/
Welcome to Putnami
Your React application is up and running.
```

Open `http://webapp.localhost:3000/`, the browser address on the `open` line
that `putnami serve` prints: a React web app, rendered on the server, answers.
A test runner or a script uses the other one, `http://127.0.0.1:25796`, since
Node does not resolve names under `.localhost`; `putnami serve webapp --port
3000` puts the app on `http://localhost:3000` instead of the index. `init` takes 8 s
to 29 s the first time, because it downloads Bun and the starter's packages.

This project is TypeScript. The same CLI runs Go, Python, Java, Rust and more.

## Change it

Keep `putnami serve` running. Open `webapp/src/app/page.tsx`, change the text
`Welcome to Putnami` to your own words, and save. The terminal shows the
restart:

```text
  [watch] restarting server...
    changed: webapp/src/app/page.tsx
  …
  serve(webapp) ● [putnami] 🤖 ready

  [watch] server restarted — open pages reload
```

The open page reloads by itself once the server serves again: it shows your
words.

## What you need

macOS and Linux, on `amd64` or `arm64`, with Bash, `curl`, `tar` and
`sha256sum` or `shasum`, and network access to `putnami.dev`, the artifact
registry and `https://npm.putnami.dev`. Putnami does not support Windows for now.

Bun is not a prerequisite: Putnami installs Bun under
`~/.putnami/toolchains/bun/bun-<version>/` when the machine holds none that
fits. The installer verifies every download, never asks for `sudo`, and writes
only under `~/.putnami`. The [CLI reference](/docs/tooling-&-workspace/cli)
covers versions, upgrades and every install option.

## Next

- [TypeScript](/docs/frameworks/typescript/getting-started): build on the starter you run now.
- [Go](/docs/frameworks/go/getting-started): `putnami init --extension go --project api` starts a Go service, in another empty directory.
- [Cloud](/docs/platform): deploy the workspace, with environments, build cache, CI and agents, as a hosted service.

[Labs](/docs/labs) covers an existing repository, other languages, monorepo
tools, and what else is not stable yet. [Python](/docs/frameworks/python/getting-started)
is experimental. Experimental Python requires an explicit workspace opt-in:
`putnami deps add @putnami/python`, then `putnami extensions install`.
