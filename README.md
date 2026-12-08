<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="sites/putnami.dev/public/assets/putnami-logo-white.svg">
    <img src="sites/putnami.dev/public/assets/putnami-logo.svg" alt="Putnami" width="320">
  </picture>
</h1>

<h3 align="center">Build systems, not apps.</h3>

Keep every service in one repository, in Go, TypeScript, Python, Java, Rust
and more. One CLI builds, tests and runs them all. Between Go and TypeScript,
Putnami generates the typed clients, so a broken call fails the build.

**Status:** 0.5.0 is the latest release. Before 1.0, a release can break what
the one before it did, and its notes say what to change. A failure in the
[supported core](#supported-core) is a bug:
[report it](https://github.com/putnami/putnami/issues/new?template=bug_report.md).

## Run it

On macOS or Linux, `amd64` or `arm64`, from an empty directory:

```bash
curl -fsSL https://putnami.dev/install.sh | bash
export PATH="$HOME/.putnami/bin:$PATH"
putnami init webapp
putnami serve webapp
```

Open the URL that `putnami serve` prints: a React web app, rendered on the
server, answers.

You do not need Bun first. Putnami installs Bun under `~/.putnami` when the
machine has no version that fits. The installer checks each download and never
asks for `sudo`. [Getting started](https://putnami.dev/docs/getting-started)
covers what you need and what comes next.
[Installing the CLI](tooling/cli/doc/22-installing-the-cli.md) covers every
install option.

## A Go route, a typed TypeScript call

<table>
<tr><th>Go: the service declares its route</th><th>TypeScript: the generated client calls it</th></tr>
<tr>
<td>

```go
api.Endpoint("GET", "/items/{id}").
	Params(api.Type[GetItemParams]()).
	Returns(api.Type[Item]()).
	MayThrow(errors.CodeNotFound).
	Handle(getItem)
```

</td>
<td>

```ts
const items = app.context.get(ItemsClient);

const item = await items.getItems_Id({
  path: { id: '1' },
});
item.name; // string, from the Go type
```

</td>
</tr>
</table>

Putnami generates the TypeScript client from the Go service before each build,
test and serve. Change the route, and the TypeScript build fails where the call
no longer fits. The full example is
[`go/samples/service-to-service`](go/samples/service-to-service).

## One number

**40 s** from an empty home directory to a page that answers: install, `init`
and `serve`. It is the median of 5 runs on an Apple M1 Pro with macOS 26, from
23 s to 44 s. Most of the time goes to the first download of Bun and the
starter's packages.
[Getting started](https://putnami.dev/docs/getting-started#how-long-it-takes)
gives the method.

## What you get

- **TypeScript**: a Bun-first framework. Web pages and API routes live in one
  project, typed end to end.
  [TypeScript docs](https://putnami.dev/docs/frameworks/typescript)
- **Go**: services on `net/http`. A TypeScript front end calls them through
  generated, typed clients. [Go docs](https://putnami.dev/docs/frameworks/go)
- **CLI**: one CLI for every language in the repository. It builds and tests
  only what a change affects. With `--output=json`, a coding agent reads the
  result of each command that reports one.
  [CLI docs](https://putnami.dev/docs/tooling-&-workspace)
- **Other languages**: Python, Java, Rust and 5 more run under the same
  commands. [Labs](https://putnami.dev/docs/labs) gives the status of each.

## Documentation

All of it is at **https://putnami.dev**.

| I want to… | Go to |
|---|---|
| Run my first system | [Getting started](https://putnami.dev/docs/getting-started) |
| Build something specific | [Guides](https://putnami.dev/docs/how-to) |
| Look up an API or a command | [TypeScript](https://putnami.dev/docs/frameworks/typescript) · [Go](https://putnami.dev/docs/frameworks/go) · [CLI](https://putnami.dev/docs/tooling-&-workspace) |
| Try what is still experimental | [Labs](https://putnami.dev/docs/labs) |
| Know what I can depend on | [Support status](https://putnami.dev/docs/support) |
| Know why Putnami works this way | [Why Putnami](https://putnami.dev/docs/why) |

Every page offers **Copy as Markdown**, and `https://putnami.dev/llms.txt`
indexes the whole site for agents.

## First Public-Release Contract

The [`putnami.support.json`](putnami.support.json) catalog is the
machine-readable authority for each package's support status. The
[support status page](https://putnami.dev/docs/support) is generated from it.

### Supported core

The stable core is the Putnami CLI (`@putnami/cli`), Go support
(`@putnami/go`), and TypeScript support (`@putnami/typescript`), on these
targets:

| Operating system | amd64 | arm64 |
|---|---|---|
| macOS (`darwin`) | Supported | Supported |
| Linux | Supported | Supported |
| Windows | Suspended | Not supported |

`install.sh` refuses any other platform before it downloads anything. Windows
support is suspended since 2026-11-26 (decision
[`windows-support-is-suspended`](tooling/cli/decisions/windows-support-is-suspended.json)):
no Windows build is published, and `https://putnami.dev/install.ps1` installs
nothing. It comes back when users ask for it. Contributors to this repository
work on macOS or Linux.

Each release runs the commands of [Run it](#run-it) on the four supported
targets, with an empty home and no credentials, and sends a real HTTP request
to the starter. On Linux, it also runs them in an image that holds only Bash,
`curl`, `tar` and a SHA-256 tool. The installer checks each download against
the digest the registry advertises; that is not artifact signing.
[The release smoke](tooling/cli/doc/22-installing-the-cli.md#the-release-smoke)
lists what these checks cover and what they do not.

### Not covered

- Python (`@putnami/python`) is experimental: the extension and its templates
  only, never enabled by default, with no parity promise with Go or TypeScript.
- [Labs](https://putnami.dev/docs/labs) lists the other experimental surfaces,
  each with its status.
- Code in this repository is not stable until the support catalog says so.
  Support status is not feature maturity, which
  [`protocols/features`](protocols/features/README.md) defines.

### Versions and compatibility

Before v1.0.0, the stable core may change in breaking ways. Each breaking
release lists the changes you must make in its release notes or migration
documentation.
[Compatibility and Migration](tooling/cli/doc/21-compatibility-and-migration.md)
states, per file format, which versions the CLI reads and what migrates.
[ADR compatibility-budget](tooling/cli/doc/adr/compatibility-budget.md) records the
decision.

### Licensing

Putnami is licensed under [FSL-1.1-MIT](LICENSE.md), not MIT. In plain terms:
you can use Putnami for any purpose, including commercial production and
services you deliver to clients, except a commercial product that competes
with Putnami. Each release becomes MIT-licensed two years after its
publication, and nobody can revoke that. The license file controls; this
summary does not replace it. We intend to publish v1.0.0 under the MIT
License; that intent does not change the license that applies today.

### What is free

This repository is free and stays free: the CLI, the language extensions, the
frameworks, the protocols, and the templates. With it alone, you build, test,
and package a system, and you work on it with coding agents. The container
image it produces runs anywhere you deploy containers. The details are in
[What is free](https://putnami.dev/docs/concepts/what-is-free).

### Who decides

[GOVERNANCE.md](GOVERNANCE.md) records who approves a release, a support-status
change, or an exception. [RELEASING.md](RELEASING.md) covers the release
cadence, checklist, patch policy, and rollback. [RELEASE.md](RELEASE.md) holds
the release plan.

## Telemetry

The CLI records a small, closed set of anonymous usage signals and sends them to
`telemetry.putnami.dev`, whose receiver lives in this repository at
[`sites/telemetry.putnami.dev`](sites/telemetry.putnami.dev). It counts
interactive, CI and coding-agent runs, sends no identifier, and the first run on
a machine prints a one-line notice. `putnami telemetry off`, `DO_NOT_TRACK=1`,
or `PUTNAMI_TELEMETRY=off` turn it off. What is collected, stored, and for how
long is in
[CLI telemetry and your rights](https://putnami.dev/docs/concepts/cli-telemetry).

## Repository structure

| Directory | What it owns |
|---|---|
| `tooling/` | CLI, extension SDK, scaffold, client generator |
| `protocols/` | Wire contracts (schemas and fixtures) shared by frameworks, tooling, and platform |
| `typescript/` | TypeScript extension, frameworks, templates, and samples |
| `go/` | Go extension, frameworks, templates, and samples (`go.putnami.dev/*`) |
| `python/` | Experimental Python extension, templates, and samples |
| `sites/` | [`putnami.dev`](sites/putnami.dev) (documentation) and [`telemetry.putnami.dev`](sites/telemetry.putnami.dev) (CLI usage receiver) |

Each language directory has the same shape: `extension/`, `framework/`,
`templates/`, `samples/`. [CONTRIBUTING.md](CONTRIBUTING.md#repository-layout)
holds the full layout rules.

## Contributing

Contributions are welcome when they reinforce the system's constraints and
guarantees.

```bash
git clone https://github.com/putnami/putnami.git
cd putnami
./putnamiw install
```

Use `./putnamiw`, the committed wrapper, for every command. This repository
produces the CLI, so the wrapper builds it from the tree, and a globally
installed `putnami` is refused here. Building, testing, and linting need no
account and no credentials; see
[Contributor CI Without Putnami Cloud Credentials](CONTRIBUTING.md#contributor-ci-without-putnami-cloud-credentials).

Read [CONTRIBUTING.md](CONTRIBUTING.md) and
[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) first. Report a vulnerability through
[SECURITY.md](SECURITY.md), never in a public issue.

## License

[LICENSE.md](LICENSE.md) is the license in force: today, **FSL-1.1-MIT**. See
[Licensing](#licensing) for the intended change at v1.0.0.
