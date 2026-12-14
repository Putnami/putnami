# Feature evidence and Capability Manifest v2

Putnami links `authored intent -> evidence -> exact technical contribution ->
derived assessment`. Feature manifests own product intent, code and Capability Manifests own
technical facts, evidence connects the two, and everything else is a disposable
projection. No feature field affects composition or runtime behavior.

| Contract | Compatibility | Code |
| --- | --- | --- |
| Capability Manifest v2 | durable | [`../capabilities/v2.go`](../capabilities/v2.go), [`../capabilities/schemas/capabilities-v2.json`](../capabilities/schemas/capabilities-v2.json) |
| Feature manifest and evidence | durable | [`features.go`](features.go), [`schemas/putnami-features.json`](schemas/putnami-features.json), [`schemas/putnami-feature-evidence.json`](schemas/putnami-feature-evidence.json) |
| Snapshot and delta payloads | `compatibility: "provisional"` | `tooling/sdd-extension/internal/features` |
| Design graph | `compatibility: "provisional"` | [`design_graph.go`](design_graph.go) |

Specs, verification criteria and decisions are in [`README.md`](README.md).

## Capability Manifest v2

A reader picks its parser from `protocolVersion` (`1` or `2`, never guessed
from the shape) and rejects every unknown field. v1 is frozen: v2 fields are
never emitted under `protocolVersion: 1`, and a v1 document is never relabeled.

### Contribution identity

Every v2 contribution starts with an `identity` block:

```json
{ "identity": { "ownerProject": "go.putnami.dev/example/billing", "kind": "migration", "subkind": "sql", "key": "billing" } }
```

`ownerProject` is the declaring project and equals `provenance.project`, not
the manifest's `project`, since a container can carry verbatim copies of its
dependencies' entries. Identity is the tuple
`(ownerProject, kind, subkind-or-empty, key)`, compared as exact bytes with no
folding, normalization or alias. `kind` is closed:

| `kind` | `key` | `subkind` |
| --- | --- | --- |
| `config` | configuration path | absent |
| `schema` | schema name | schema kind: `route`, `openapi`, `proto` |
| `discoverer` | discoverer name | discoverer kind: `source`, `config` |
| `migration` | migration namespace | migration kind, open and non-empty, such as `sql` |
| `infra` | logical resource name | infra kind |
| `health` | contributor name | probe kind |
| `lifecycle` | hook name | lifecycle phase |
| `package` | canonical package name | absent |
| `requiredCapability` | logical capability name | absent |
| `domainAccess` | architecture import ID | declared access mode |

Entry fields that restate identity must agree with it (a migration's `name`
is `identity.key`, its `kind` is `identity.subkind`), or the entry fails with
`capabilities.identity_mismatch`. Keys are semantic names, never UUIDs, paths,
indexes, digests or labels; versions, digests, routes and provenance stay out
of the tuple. Collections sort by the tuple, bytewise; a repeated tuple in one
manifest is a duplicate even when the bytes match.

### Provenance

```json
{ "project": "go.putnami.dev/example/billing", "package": "go.putnami.dev/database", "sourceKind": "framework",
  "declaration": { "root": "project", "path": "migrations.go", "symbol": "BillingMigrations" },
  "artifacts": [{ "root": "project", "path": "schema/migrations/billing.json", "digest": "sha256:..." }] }
```

- `declaration` is required: the source declaration or generator registration
  that caused the contribution, never `go.mod`, `package.json` or a generated
  module (`capabilities.missing_declaration`).
- `artifacts` are generated outputs, sorted by `(root, path, digest)`, never
  repeating the declaration.
- `root` is `workspace`, `project` or `package` (which requires `package`).
- Provenance carries no source binding; canonical emission clears the legacy
  `sourceBinding` and `version` fields, which readers still accept.

### Canonical contribution reference

Feature evidence references a contribution by `{"contribution": <identity>}`,
never by a containing manifest. `ResolveContribution` in
[`../capabilities/reference.go`](../capabilities/reference.go) searches every
discovered manifest, sorted by container path, and groups candidates by
identity:

- byte-identical copies in different manifests coalesce, keeping the sorted
  container paths;
- differing copies are `capabilities.conflicting_contribution_copy`, a repeat
  inside one manifest `capabilities.duplicate_contribution`, and no candidate
  `capabilities.unresolved_reference`. Discovery order never picks a winner.

A v1 entry takes `ownerProject` from `provenance.project`. A v1 migration has no
migration kind, so referencing it is `capabilities.v1_unreferenceable`. A v2
candidate wins over v1 copies only if each equals its v1 projection; otherwise
the group conflicts.

### `source-v1` binding

[`../capabilities/source_binding.go`](../capabilities/source_binding.go)
computes a binding over one root: the workspace root, the root of the owner
project, or an exact package source.

1. Inputs are the Git-tracked and untracked non-ignored files below the root,
   with working bytes; for an immutable tree, its blobs and gitlinks.
2. At any depth, `.git/**`, `.gen/**`, `schema/capabilities.json` and
   `schema/feature-evidence/**` are excluded (`SourceBindingExcludes`).
3. Each remaining entry yields `{path, mode, digest}`: the root-relative slash
   path; mode `100644`, `100755`, `120000` or `160000`; and
   `sha256:<lower-hex>` of the file or symlink-target bytes, or
   `git:<full-object-id>` for a gitlink.
4. Records sort by bytewise `path`. The canonical JSON
   `{ "bindingVersion": 1, "files": [...] }`, prefixed with
   `putnami-source-binding-v1\n`, is hashed with SHA-256 and formatted as
   `source-v1:sha256:<64-lower-hex>`.

A root Git does not manage has no binding, and no file walk stands in for one:
the scheduler stamps `sourceBindingUnavailable: true` with an empty
`sourceBinding`, and producers then write no feature evidence. A binding that
fails inside a repository stays an error. Readers report the gap as
`capabilities.source_binding_unavailable` or `features.source_binding_unavailable`.

## Repository protocol

### Authored feature intent

Intent lives in `putnami.features.json`, or in one document per feature under
`features/*.json`, at the workspace root or an exact project root. A root holds
one form, never both.

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-features.json",
  "protocolVersion": 1,
  "namespace": "billing",
  "features": [{
    "id": "billing/invoice-export", "type": "feature", "name": "Invoice export",
    "outcome": "Customers can export issued invoices", "owner": "billing", "target": "coded",
    "relations": [{ "kind": "dependsOn", "target": "billing/invoicing" }],
    "requirements": [{ "id": "implementation", "stage": "coded", "evidenceKinds": ["capability"] }]
  }]
}
```

| Rule | Value |
| --- | --- |
| `protocolVersion` | `1`, `2` or `3`; `surface` and `verification` need `2`, `spec` needs `3` |
| `id` | lower-case ASCII segments separated by `/`, `-` allowed; the first segment equals `namespace`; one declaration per ID in the workspace |
| `type` | `feature` or `journey` |
| relation `kind` | `parent`, `dependsOn`, `includes`; only a journey may declare `includes` |
| relations | targets resolve in the workspace; no self-relation, no duplicate, no cycle in `parent` or `dependsOn` |
| `target` | a stage of the maturity ladder |
| requirement `id` | one lower-case segment, unique within the feature |
| requirement `stage` | after `modeled`; every stage from `coded` through `target` declares at least one requirement |
| `evidenceKinds` | non-empty, unique: `capability`, `artifact`, `attestation` |
| `surface.commands` | command paths as typed after the executable, such as `features validate`, resolved against the root's `putnami.extension.json` |

The manifest never authors current maturity, and technical facts stay in code.

### Evidence artifacts

Evidence documents (`protocolVersion: 1`, an `evidence` array) live under
`schema/feature-evidence/*.json` at the same roots. Producers write
`.gen/schema/feature-evidence/`, which schema promotion commits. Each record:

| Field | Rule |
| --- | --- |
| `id` | stable, unique across the workspace |
| `feature`, `requirement`, `stage` | an authored requirement; `stage` must match it |
| `outcome` | `supports` or `contradicts` |
| `issuer` | `{kind, id}`; kind is `framework`, `build`, `test`, `delivery`, `runtime` or `human` |
| `source` | `{root, ownerProject?, package?, version?, binding, environment?}`; `project` requires `ownerProject`, `package` requires `package` and `version`, `workspace` takes neither |
| `subject` | `{kind, ...}` with exactly one payload: `contribution` (a canonical reference), `artifact` (`path` plus `sha256:` digest) or `attestation` (`claim`, a bounded code) |
| `provenance` | `{root, path, symbol?}`; `root` equals `source.root` |
| `persistent` | only for human-issued attestations |
| `observedAt` | RFC 3339, only for attestation subjects |
| `observedRepositoryRevision` | `git:<hex>`; provenance only, never freshness |

The claims `adoption`, `support`, `availability` and `customer-proof` are
product promises and require a human issuer. The claims `acceptance` and
`objective-met` are what verification adapters emit.

A non-persistent record is active only when `source.binding` equals the
recomputed binding of its root (and, for an artifact, the digest matches);
otherwise it is stale, not unresolved.

### Discovery

The loader reads only the workspace root and the exact project roots the
workspace protocol lists, never scanning recursively. At each root it reads the
manifest form (both forms is `features.manifest_form_conflict`, and the root
contributes nothing), the sorted direct children of `schema/feature-evidence/`,
and `schema/capabilities.json`. Fixtures, nested directories, `.gen` and
undeclared projects are invisible; paths are de-duplicated before parsing.

## Maturity and evidence resolution

```text
modeled < coded < wired < default-on < live-verified < design-partner-proven < ga
```

`modeled` is earned by a valid declaration. A later stage is earned when every
requirement at that stage is `verified` and every earlier stage is earned.
Current maturity is the highest contiguous earned stage, capped at `target`;
requirements above the target are reported with `claimed: false` and never
raise it.

| Requirement state | Rule |
| --- | --- |
| `contradicted` | at least one active contradicting record; wins over any support |
| `verified` | at least one active supporting record and no active contradiction |
| `stale` | supporting records exist, but none is active |
| `missing` | no supporting record |

`design-partner-proven` and `ga` also need active human-issued support at that
stage (`features.missing_human_authority`). The resolver never chooses by order,
issuer, timestamp or majority, and reads no clock. Broken references are errors,
not missing evidence; a contribution no evidence references is `unclassified`.

## Diagnostics

Diagnostics use `go.putnami.dev/protocol/diagnostic` and sort by severity, code,
field, then message. Codes and severities are the automation surface.

| Family | Codes |
| --- | --- |
| Capability wire | `capabilities.parse_error`, `unknown_field`, `invalid_protocol_version`, `missing_project`, `invalid_name`, `missing_provenance`, `invalid_source_kind`, `invalid_schema_kind`, `invalid_discoverer_kind`, `invalid_infra_kind`, `invalid_probe`, `invalid_phase`, `invalid_capability_kind`, `missing_requires`, `missing_domain_access_mode`, `missing_domain_access_status` |
| Capability identity | `capabilities.missing_contribution_identity`, `invalid_contribution_identity`, `missing_owner_project`, `owner_project_mismatch`, `identity_mismatch`, `duplicate_contribution`, `conflicting_contribution_copy`, `missing_migration_kind`, `missing_declaration` |
| Capability source and paths | `capabilities.invalid_source_binding`, `source_binding_mismatch`, `source_binding_unavailable`, `invalid_path`, `path_escape` |
| Capability references | `capabilities.unresolved_reference`, `ambiguous_reference`, `v1_unreferenceable` |
| Feature wire | `features.parse_error`, `unknown_field`, `invalid_protocol_version`, `manifest_form_conflict` |
| Feature model | `features.invalid_id`, `duplicate_feature`, `invalid_type`, `invalid_stage`, `invalid_relation`, `dangling_relation`, `relation_cycle`, `invalid_requirement`, `invalid_surface`, `unresolved_surface` |
| Feature evidence | `features.duplicate_evidence`, `unknown_feature`, `unknown_requirement`, `stage_mismatch`, `invalid_subject`, `invalid_authority`, `invalid_source_binding`, `source_binding_unavailable` |
| Feature discovery and security | `features.invalid_path`, `path_escape`, `symlink_escape`, `outside_discovery_root`, `sensitive_content` |
| Feature assessment (warnings) | `features.missing_evidence`, `stale_evidence`, `contradicted_evidence`, `missing_human_authority`, `unclassified_contribution`, `unresolved_feature_authority` |

Codes in a cell share its first prefix. The full feature
vocabulary, including spec, verification, ratchet and decision codes, is
`ValidDiagnosticCodes` in [`strict.go`](strict.go); the capability vocabulary is
`ValidErrorCodes` in [`../capabilities/strict.go`](../capabilities/strict.go).

Assessment findings are warnings; every other finding is an error that blocks
publication.

## Determinism, containment and redaction

- Roots and files are read in bytewise order; features sort by ID; relations by `(kind, target)`; requirements by stage then
  ID; evidence by `(feature, stage, requirement, id)`; references by the
  identity tuple; copies by container path.
- Nothing depends on map iteration, enumeration order, cache state or locale.
- Canonical JSON uses declared field order, two-space indentation, omission of
  empty optional fields and one trailing newline.
- Durable artifacts contain no timestamp or required commit. Snapshots contain
  their revision and recomputed bindings, never a CLI version, hostname,
  temporary directory or absolute path.

Every protocol path is non-empty, relative, slash-separated and its own lexical
clean form, with no `.`, `..`, empty segment, backslash, NUL, URL scheme or
leading slash. Readers resolve symlinks of files they open and verify the result
stays inside the declared root. Package locations resolve only through the
exact package named by provenance; global caches are never searched.

Records and output hold identities, bounded metadata, relative paths, digests
and codes, never configuration values, secrets, payloads, source contents or
local directories. Unbounded content fails with `features.sensitive_content`.

## Local CLI surface

The `@putnami/sdd` extension owns these commands (see
[`../../tooling/sdd-extension/doc/03-commands.md`](../../tooling/sdd-extension/doc/03-commands.md)):

| Command | Result |
| --- | --- |
| `putnami features list [query]` | the authored features with outcome, owner, implementing projects and declaration sources |
| `putnami features validate` | every finding of discovery, parsing, validation and reference resolution; warnings do not fail it |
| `putnami features inspect <feature-id>` | intent, target and current maturity, each requirement and evidence state, contribution identities, declarations, artifacts, containers, related unclassified facts and the design subgraph |
| `putnami features snapshot` | the current-workspace assessment |
| `putnami features diff <base-revision> <head-revision>` | `added`, `removed`, `promoted`, `regressed`, `stale`, `contradicted` and `newlyUnclassified`, read from Git objects without checkout |

`inspect` and `diff` reject project selection. Machine output is a ResultV2
envelope whose snapshot and delta payloads carry `compatibility: "provisional"`
and a `revision` (`worktree` or `git`) that selects inputs, never freshness.

## Runtime-inert producer seam

A feature declared on a native module may list proofs: Go `Feature.Proves`
(`[]FeatureProof{Requirement, Contribution}`) and TypeScript
`FeatureDefinition.proves`. Each associates one authored requirement with one
contribution the same producer publishes. `BuildGeneratedEvidence` in
[`generated_evidence.go`](generated_evidence.go) derives everything else: the
record ID (a digest of the association), stage, outcome, issuer, source binding,
subject and the owner project of the producer. A mapping to an unknown feature,
requirement or contribution fails. Go and TypeScript are pinned to the same
bytes by [`fixtures/equivalence/generated-evidence.golden.json`](fixtures/equivalence/generated-evidence.golden.json).

Proofs are read only by describe and evidence publication: startup, injection,
routing, configuration and migrations behave the same whether they are absent,
present, malformed or reordered. Malformed proofs fail publication, not startup.

## Design graph

Product intent is declared once on its native module; the framework derives the
technical graph from the declarations it already executes.

```go
app.NewModule("tasks").Feature(app.Feature{
    ID: "tasks/manage", Name: "Task management", Owner: "samples",
    Outcome: "Users can create, list, update and complete tasks",
}).Use(taskAPI)
```

TypeScript uses `module('tasks').feature({ id, name, outcome, owner })`. A
module declares at most one feature. Producers write `.gen/design/graph.json`
(`DesignGraphArtifact`) atomically; it is never hand-authored. The document is
`{compatibility: "provisional", project, nodes, edges}`; `ValidateDesignGraph`
rejects duplicate nodes, dangling edges and unknown kinds or authorities. See
[`fixtures/design/tasks.golden.json`](fixtures/design/tasks.golden.json).

| Vocabulary | Values |
| --- | --- |
| Node kinds | `feature`, `module`, `api.operation`, `api.schema`, `service`, `data.schema`, `data.table`, `data.migration`, `event.topic`, `event.outbox`, `event.handler`, `client.generated`, `client.typed`, `project`, `command`, `config`, `infra`, `lifecycle`, `test` |
| Edge kinds | `implementedBy`, `contains`, `exposes`, `injects`, `accepts`, `returns`, `reads`, `writes`, `enqueues`, `publishes`, `subscribes`, `generatedFrom`, `calls`, `dependsOn` |
| Authorities, strongest first | `exact`, `derived`, `heuristic`, `currently-unmodeled` |

`currently-unmodeled` marks a declared relationship whose producer lineage cannot
be proven. Consumers take the ladder from `OrderedDesignAuthorities`. No
authority turns an edge into evidence; only a proof does.

### Node identities

Node IDs are opaque to consumers. Where both runtimes own the same identity,
they use the same shape:

| Node | ID | Properties |
| --- | --- | --- |
| API operation | `api.operation:<METHOD>:<path>` | `method`, `path`, `operationId` |
| Event topic | `event.topic:<name>` | |
| Transactional outbox | `event.outbox:<name>` | `table`, `datasource` |
| Typed client | `client.typed:<producerProject>:<clientName>` | `producer`, `language`, `feature`, `operations` |
| Configuration | `config:<path>` | `path`; never a default or resolved value |
| Infrastructure | `infra:<kind>:<name>` | `kind` |
| Lifecycle | `lifecycle:<phase>:<moduleId>` | `phase`; callbacks of one module and phase fold into one node |
| Test | `test:<kind>:<name>` | `kind` (`unit`, `integration`, `conformance`, `e2e`), optional `proves` |
| Project | `project:<name>` | `type`, `path` when the workspace resolves it |
| Command | `command:<name>` | |

A test's `proves` lists sorted `feature#requirement#check` triplets; only the
test adapter's observed verdict proves a check.

### Relationships

- A generated client has exact `generatedFrom` edges to each operation of its
  table, carrying `operationId` and, when the owner declares one,
  `producerProject` and `producerFeature`; the client node claims no feature.
  At run time, Go and TypeScript clients attach the same identity, with method,
  path and spec hash, to each request.
- Each module that composes a typed client adds its own `calls` edge. Inside the
  producer project, the client links to `api.operation` nodes; across projects,
  the operations stay node properties. A typed client that names its producer
  project but not its feature publishes `currently-unmodeled` call edges.
- Events: `module -enqueues-> event.outbox` (exact),
  `event.outbox -publishes-> event.topic` (exact),
  `module -publishes-> event.topic` (derived from the enclosing feature source
  directory) and `event.handler -subscribes-> event.topic` (exact). Only
  TypeScript emits `event.outbox` and `enqueues`.
- Services are identified by their dependency-injection token.
  `module -contains-> service` and `service -injects-> service` are exact. A
  repository is a service with exact `reads` and `writes` edges to its table.
- `data.table` exists only where a native table API names the relation; its
  identity includes the namespace, the datasource and the name. `data.schema`
  is the datasource namespace and `contains` the tables declared in it. A
  relation created only by migration SQL is not represented.
- Configuration, infrastructure, lifecycle and test nodes attach to their module
  with an exact `contains` edge. A root-owned TypeScript registry uses a derived
  `contains` edge when source containment or an explicit source selection
  attributes the declaration; otherwise it emits no ownership edge.
- Tooling, not frameworks, mints `project` and `command` nodes from the
  workspace: `project -contains-> module` and `project -exposes-> command` (from
  the `bin` field of `putnami.json`) are exact, and `project -dependsOn-> project`
  carries direct declared dependencies only.
- TypeScript `module(...).feature(definition, { modules, sources })` selects
  owners outside the module tree: a selected module yields an exact
  `feature -implementedBy-> module` edge, a selected source path a derived
  `module -exposes-> operation` edge. Both carry `association: "selected"`.

Provenance (`path`, `line`, `symbol`) appears only where the native seam owns a
source, and is never invented. Nothing is inferred from filenames, environment
values or registration order.

### Producer differences

| Fact | Go | TypeScript |
| --- | --- | --- |
| `api.schema` identity | Go type and role; `goType`, `role` | operation and role; `fields`, `role` |
| Event handler identity | resolved function symbol | project-relative declaration source |
| Topic schema | name only | `fields`, optional `version` |
| Lifecycle phases | `configure`, `start`, `stop` | also `generate`, `migrate` |
| `event.outbox`, `data.table`, repositories | not emitted | emitted |
| Configuration provenance | method location | none |
| Composition association | none | `modules`, `sources` |

Properties not listed as common are producer-specific. Consumers select by node
and edge kind and follow relationships rather than relying on them.
