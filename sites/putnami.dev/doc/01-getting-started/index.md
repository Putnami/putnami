# Getting Started

From an empty directory, paste this block into your shell:

```bash
curl -fsSL https://putnami.dev/install.sh | bash
export PATH="$HOME/.putnami/bin:$PATH"
putnami init webapp
putnami serve webapp
```

Open the URL that `putnami serve` prints: a React web app, rendered on the
server, answers. The second line makes `putnami` reachable in the shell you
are in.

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

- In another empty directory, `putnami init api --template server` starts a TypeScript API instead, and `putnami init api --template go-server` a Go service.
- [TypeScript getting started](/docs/frameworks/typescript/getting-started) and [Go getting started](/docs/frameworks/go/getting-started) build on the starter.
- [Start from an existing repository](/docs/getting-started/existing-repository) brings Putnami to the repository you already have.
- [Languages and monorepo tools](/docs/languages) lists every language and build tool Putnami runs.
- [Python getting started](/docs/frameworks/python/getting-started): Experimental Python requires an explicit workspace opt-in: `putnami deps add @putnami/python`, then `putnami extensions install`.
