# ADR 0002 — Format generated files before writing

- **Status**: accepted
- **Scope**: `@putnami/client` generation

## Context

The TypeScript renderer is deterministic, but `putnami lint` can rewrite its
output, so comparing a committed client with raw renderer output reports drift
when the contract has not changed.

## Decision

`generateProjectClients()` applies Biome's format and lint writer phases
before replacing client files. The formatter receives the final output path and
the provider's project or workspace configuration, so path overrides,
configuration inheritance and EditorConfig apply.

- Biome resolves from the provider's installed packages first, which reach
  the workspace's Biome, then from where `@putnami/client` is installed.
  `@putnami/client` declares no dependency on Biome: an application that uses
  a generated client installs no formatter binary. The last step, the Biome
  found from where `@putnami/client` is installed, resolves only a Biome that
  nothing declares or pins; it is kept as a development convenience for a
  client linked from outside the project tree, such as the in-repository test
  fixtures. Installed package paths are
  inspected before resolving the launcher, so a provider without dependencies
  cannot trigger runtime auto-installation.
- `generateTypeScriptClient()` stays a pure renderer for custom pipelines.
- Every file is formatted before any is written; a formatter failure leaves
  existing client files intact.
- Each Biome call sets `files.maxSize` one byte over the file, over the
  provider's own value, so Biome skips no generated file for its size. An
  empty answer for a file with content is a formatter failure.
- Error messages omit source and formatter diagnostics, which may contain
  provider data.
- The lint gate enforces remaining rule diagnostics, because Biome's stdin
  writer does not report them.

## Consequences

- Reproducibility depends on the formatter version and provider configuration
  as well as the contract. A configuration change can require regenerating
  committed clients.
- Generation needs installed dependencies, Biome installed in the provider's
  project or workspace, and a Biome configuration. The TypeScript extension
  installs both for a workspace whose projects lint with Biome.
- The `clientgen-ts` task keys its cache on `biome.json`, `.editorconfig` and
  `package.json` (project and workspace), so a formatting change moves the key.

## Amendment

Biome used to be a dependency of `@putnami/client`, its last resort when the
provider had none. It no longer is: `@putnami/client` declares no third-party
runtime dependency, and the provider's workspace already installs the Biome its
lint runs, the same one generation used before. The decision
`framework-packages-carry-no-third-party-runtime-dependency`, forthcoming in
the root `decisions/`, records the rule for the framework packages.
