# Authoring plugins and build producers

This page is for framework and plugin authors: how a plugin contributes
capabilities and what the build hooks emit. An application author needs none of it; the [AI.md](../../AI.md) quick
reference covers the application surface.

## Capability contributions

Plugins that require a complete provider set implement
`RequiredCapabilityContributor`. For example,
`requiredCapabilities: () => [{ name: 'sql', requires: ['datasource',
'migration', 'readiness'] }]` makes generation fail with a stable
`capabilities.missing_required_provider` diagnostic if any provider is absent.
Duplicate/conflicting logical providers fail with the corresponding
`capabilities.duplicate_provider` / `capabilities.conflicting_provider` code.
Every v2 contribution has the canonical identity
`(ownerProject, kind, subkind?, key)`; migration namespaces may therefore be
reused across kinds. Runtime-invalid names, provenance, enums, or empty
`requires` lists also fail structural validation before publication.

By default, `Application.build()` also emits `.gen/schema/capabilities.json` from composed
config, migration/infra, health/readiness, and lifecycle contributions. Plugins
with named lifecycle resources implement `LifecycleContributor` and return
`{ name, phase: 'starter' | 'stopper' }` entries.

The scheduler stamps the workload's transitive project graph into
`.gen/version.json` with resolved package versions, evidence paths,
`sourceRoot`/`sourceBinding`, and optional dependency capability-manifest paths.
The v2 producer validates that metadata, merges strict v2 dependency manifests
only within the stamped workspace root, and emits stable declaration and
artifact provenance without embedding resolved package versions or the volatile
source binding. Historical `provenance.version` and `packageVersions` values are
accepted on input; canonicalization removes their versions and migrates package
identity to the stable `packages` collection. This version-independent provider
keeps `package` requirements satisfiable. Indexers resolve package versions and
compute capability integrity from the selected build/revision; the scheduler
snapshot remains available for generated feature evidence. `CapabilityInventoryContributor`
supplies static route/OpenAPI/proto and discoverer metadata; OpenAPI/proto
entries are retained only when their actual artifacts exist. A complete legacy
stamp without source bindings emits only a protocol-v1 activation manifest and
no feature evidence, preserving bundled loader/config behavior across a rolling
CLI upgrade without inventing v2 provenance.

A stamp whose packages all carry `sourceBindingUnavailable: true` with an empty
`sourceBinding` comes from a workspace root Git does not manage. It means the
build makes no source claim: the producer emits the same v2 manifest as for a
bound stamp, writes no feature evidence, and removes stale scratch evidence.
Partial or malformed binding metadata still fails closed: a marked package that
carries a binding, a mix of marked and bound packages, an unmarked package
without a valid binding, and a package without `sourceRoot`.

## Features and their proofs

How an application declares a feature with `module(...).feature(...)`, widens
its composition and proves a requirement is application-author content: it is
in [Features](../features.md).

## Generated loaders and build hooks

Generated route-owning `api-loader`, `react-loader`, and `static-loader`
modules are emitted as `schemas` entries with `kind: 'route'` and
project-relative `path` values. Other generated server loaders are emitted as
`discoverers.kind: 'source'`; both forms identify their generated module in
`provenance.artifacts`. Each `api()` that scans a route folder, each
StaticPlugin without `skipLoading`, and each `events()` that scans a handler
folder exports its own loader: `<family>-loader` for the first of its family in
module-tree registration order, `<family>-<n>-loader` (a `source` discoverer) for
the others, and each plugin resolves only its own key in the packaged binary
(ADR 0006). A StaticPlugin at slot `n` stages its files under
`.gen/public/.static-<n>/`. The TypeScript extension reconciles the merged
exports of every pre-build hook into the manifest, so loaders the producer
never saw — such as `@putnami/web`'s `react-loader` — are included; conflicts
fail closed and the canonical v1/v2 manifest is atomically republished. This hook
declares `hooks.preBuild.order: 100` so it runs after every producer: it imports
the workload entry point, and that entry point is free to import a module
another extension generates into `.gen`. The extension uses only those manifest
entries to generate the packaged serve entrypoint's static module
registrations. The extension first normalizes v1 or v2 into that activation-only
view; feature evidence and declaration metadata cannot select or reorder
loaders, config registration, or startup. Loader imports and
`ConfigContributor` registration run before container construction, and every
manifest config path must correspond to a real registered `ConfigDefinition`;
the flattened manifest fields are not executable validators.

`bin/generate.ts` fails when an entry point cannot be imported, and when the
`app()` factory throws: an Application that was not evaluated has unknown
routes, not absent ones. The error names the entry point and the factory's
error, and the build fails with the committed `schema/http-routes.json`
unchanged. Keep `app()` evaluable without deploy-time values: read a secret
through a `Config` block and require it when the Application starts, for
example in a plugin `warmup`. The hook succeeds with no output when the module
exposes no Application, as a library does.

Every preBuild hook reports its route evaluation as `data.httpRoutes` in its
summary, and the TypeScript extension fails `build-generate`, naming the hook,
when the member is missing or malformed. Build it with the helpers beside
`writeHttpRoutesFragment` in `@putnami/application/http-routes`:
`completeHttpRoutesEvaluation()` returns `{"v":1,"state":"complete"}` once the
hook has evaluated its own framework-declared route contribution, with or
without a fragment, and `unavailableHttpRoutesEvaluation(reason)` returns
`{"v":1,"state":"unavailable","reason":"<reason>"}` and throws on a blank
reason. Set it in the hook's `HookResult.data`; `runHookCommand` adds no
default. `bin/generate.ts` returns the complete evaluation for an Application
and for a library; a factory error stays a hook error, with no summary. An
unavailable evaluation also fails `build-generate`, which keeps the committed
`schema/http-routes.json` and `infra/requirements.json`. A complete evaluation
does not cover routes registered only at runtime, such as OAuth routes
registered during application warmup.

A page route may carry `proves`, the `{ feature, requirement, at }` entries
the page proves. `readHttpRouteProves(value)` checks a declared list without a
route and returns `{ proves, errors }`; `isHttpPageRoute(route)` tells a page
route, the only kind that carries the member; `httpRouteAdmitsPath(route, at)`
tells whether the route's path admits a concrete path. The validator gives
each proves fixture of `go.putnami.dev/protocol/http-routes` the Go verdict
and code.

Both hook scripts activate the workload's complete config registry before they
read it, through the shared `bin/_activate-config.ts`: import every generated
`*-loader` (which runs the route handlers' `configToken()` calls), then walk the
plugin tree for `ConfigContributor` blocks. `bin/generate.ts` needs it because
its `.gen/infra/secrets.json` fragment is what `build-generate` reconciles into
the committed `infra/requirements.json` — the only task that ever writes that
file — and `bin/config-extract.ts` needs it because `schema/config.json` must
declare the same blocks. `build()` already imports the loaders itself (the
capability producer does it in `postGenerate`); the `ConfigContributor` walk is
what `bin/generate.ts` used to skip, which published a deployability manifest
short every secret a dependency declares while the config schema listed it, with
nothing failing. Manifests carry canonical names, never values.

The walk is probed, not called outright. `isApplicationLike` accepts any object
with `build`/`use`/`getPlugins`/`start`, so a workload bundling its own
`@putnami/application` can hand the hook a sibling-realm app that predates
`registerContributedConfigs()`. That shape is supported, and the preBuild hook
runs on every build, so an app without the method gets a warning naming the cause
and the remedy rather than a `TypeError` — its own and its loader-registered
config still land.

Non-scheduler callers can use
`app.build({ publishCapabilityManifest: false })` to run generation and import
generated loaders without mutating the scheduler-owned manifest. `createTestApp` uses this mode so test
execution cannot overwrite the extension-reconciled build artifact.

## Event trace convention

`event-trace.ts` holds the event trace convention `@putnami/events` applies:
`eventPublishAttributes()` writes the active span's `traceparent` and
`tracestate` into event attributes (`activeTelemetryContext()` reads that
span), `readEventTraceAttributes()` reads them back, and
`startEventConsumerSpan()` starts the `process <topic>` consumer span, a child
of that context or a new root. `startTelemetrySpan()` takes `kind: 'consumer'`,
a `remoteContext` parent and `newRoot`; `attachTelemetryContext(target, span,
{ correlate: false })` attaches a span and keeps the target's `traceId`. These
run without the telemetry plugin too: the spans are then recorded nowhere.
With `remoteHeaders`, a span whose parent came from outside
(`remoteParentOutside(headers)`: a `traceparent` with no `x-putnami-traceparent`
on its trace) takes a root decision when the sampler's parent policy is
`decide` (`telemetry.traces.parent`, or `trace-parent` in an export directive).
`kind: 'internal'` marks a step inside the service. A span's `within(step)`
runs an awaited step on the current context with the span as parent and
restores the previous parent; `run(action)` runs in a child context, for work
alongside siblings such as a client attempt. The HTTP plugin's session
middleware and the SSR renderer record their steps with `within()`.
