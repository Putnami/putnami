# Features

Declare a product outcome once with `module(...).feature(...)`, then compose its
API, event, migration, data, DI, and generated-client registrations normally.
The build derives `.gen/design/graph.json` from those native registrations; do
not repeat their identities, source paths, artifacts, or feature associations in
wrapper plugins. The [full-stack sample](../../../samples/13-fullstack-app) shows
the complete route/event/data vertical, and the
[capabilities sample](../../../samples/14-capabilities/src/main.ts) proves that
Capability Manifest v2 retains precise provenance under the same scope.

A feature normally covers its declaring module and everything below it. When the
real composition is wider, pass a second design-time argument instead of adding a
wrapper module, a second declaration, or a claim on a shared ancestor:

```ts
import { module } from '@putnami/application';

module('opaque-tokens')
  .feature(
    { id: 'auth/opaque-tokens', name: 'Opaque tokens', outcome: '…', owner: 'auth' },
    { modules: [googleOauth], sources: ['src/api/auth/token'] },
  );
```

`modules` selects sibling modules composed elsewhere — for example other members
of the same `composeModules()` library — by object identity. The selected module
keeps its own `implementedBy` edge from the feature with `exact` authority and
`association: 'selected'`, because the author named it with no inference step.
`sources` selects project-relative source paths, typically the file routes a
workload root `api()` plugin scans for modules it does not own; the longest
matching selection wins, and the framework still has to resolve which
declarations live there, so those edges are `derived` and carry the matched
source as provenance. Anything unselected stays out: an unselected sibling never
enters the graph, and a contributor outside every feature scope still commits
only the subgraph a selection reaches.

Selection is read at build time from the already-composed module tree. It mounts
nothing and reorders nothing — DI registration, plugin collection, and lifecycle
are untouched. Selecting a module selects its subtree, so a feature may not
select its own declaring module or any ancestor of it: that would pull the
declaring module and every unrelated sibling in with it, which is exactly the
broad ancestor claim this replaces. That, two features selecting the same module,
and a selection on a module that already declares or inherits a feature all fail
the build as contradictory claims; a selection that matches no declaration is
only warned about, because scanned-route discovery is itself best-effort. Association is a TypeScript-only vocabulary: the Go declaration has no second argument, and none of it changes the graph's wire vocabulary.

Configuration definitions, infrastructure requirements, lifecycle phases, and
declared tests are projected without `DesignContributor`. Configuration reuses
`ConfigContributor`; database/events/storage expose the bounded
`InfraContributor`; explicit test registries may expose `TestContributor`; and
generate/configure/migrate/start/stop are observed from existing plugin methods.
Semantic config/infra/test nodes carry no registration provenance: provenance
belongs on the owning `contains` edge. A root-owned infrastructure plugin links
a resource only through its native table/topic/bucket declaration sources; two
sources in one feature fold canonically, while sources in two features produce
two derived edges to the shared resource. No source means no invented owner.

Capability provenance is derived from native registrations and generated
artifacts; there is no parallel metadata writer. When the framework cannot
observe a technical fact through a native
registration, implement the build-only `DesignContributor` escape hatch on the
plugin that owns it. Human attestations remain separate protocol evidence and
must not substitute for facts the build can derive.

## Proving a maturity requirement

To let a technical fact earn maturity, declare the association beside the
feature and let the build emit the evidence:

```typescript
module('cli-usage')
  .feature({
    id: 'telemetry-putnami-dev/cli-usage-receiver',
    name: 'Anonymous CLI-usage telemetry receiver',
    outcome: '…',
    owner: 'telemetry.putnami.dev',
    proves: [
      { requirement: 'expiry-runs-without-the-service', contribution: { kind: 'migration', subkind: 'sql', key: 'cliagg' } },
    ],
  })
```

The requirement must already exist in the project's `putnami.features.json` and
accept `capability` evidence; the producer reads its stage from there. Everything
else on the record — ID, issuer (`build`, `@putnami/application`), source
binding, provenance, and subject — is computed by the build. The contribution
reference carries no owner project, so a workload cannot claim a dependency's
contribution.

An unknown feature or requirement, an unpublished or dependency-owned
contribution, or two proofs that disagree fails the build and publishes neither
the manifest nor the evidence. `proves` is inert: it is read only during
describe and never reaches composition or lifecycle.

A contribution nobody proves stays `unclassified` in `putnami features validate`,
which is the intended visible state — see
[ADR 0003](../../../../protocols/features/doc/adr/0003-generated-feature-evidence.md).
Never hand-write an evidence fragment to clear one.

A plugin that composes another plugin privately, instead of mounting it on the
module tree, implements the build-only `DesignDelegate` seam (`designDelegates()`)
so the inner plugin's native contributions are forwarded under the same owning
module. Use it rather than a wrapper that restates those facts.

Dropping the wrapper trades one thing away knowingly: TypeScript has no
equivalent of Go's `runtime.FuncForPC`, so a v2 `declaration` derived from a
plain plugin method records the owning project file with no `path`/`symbol`
pair. Identity, source binding, and artifacts stay exact. Accept the coarser
declaration rather than adding a metadata writer to hand-write a
symbol the build cannot verify — a wrong symbol is worse than an honest file.

The graph is disposable and atomically republished; Capability Manifest v2
remains the durable technical identity/provenance contract. Runtime application
composition and lifecycle code never consult feature metadata.

For maintenance and review, use `putnami features validate` and
`putnami features inspect <feature-id>` instead of loading the full evidence
corpus. See the protocol's
[authoring boundary](../../../../protocols/features/README.md#authoring-boundary)
for the split between product intent, technical evidence, and human authority.
