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
are in. This project is TypeScript. The same CLI runs Go, Python, Java, Rust
and more.

## How long it takes

From an empty home directory to the first `200`, on an Apple M1 Pro with 32 GB
and macOS 26, over a 400 Mbit/s connection:

| Run | Install | `init` | `serve` ready | First `200` |
| --- | --- | --- | --- | --- |
| 1 | 3.6 s | 17.8 s | 1.7 s | 23.2 s |
| 2 | 3.3 s | 24.6 s | 1.5 s | 29.4 s |
| 3 | 3.5 s | 34.8 s | 1.7 s | 40.1 s |
| 4 | 3.2 s | 35.7 s | 1.8 s | 40.8 s |
| 5 | 3.7 s | 37.4 s | 2.3 s | 43.5 s |

The median is 40 s. Most of `init` downloads Bun and the starter's packages, so
the network sets most of the total. Each run used a new empty `HOME`, a `PATH`
of system directories only, and telemetry off.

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
- [Labs](/docs/labs): an existing repository, other languages, monorepo tools, and what else is not stable yet.
- [Python getting started](/docs/frameworks/python/getting-started): Experimental Python requires an explicit workspace opt-in: `putnami deps add @putnami/python`, then `putnami extensions install`.
