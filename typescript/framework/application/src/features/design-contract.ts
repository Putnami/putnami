// The design-graph contract a plugin implements: node and edge shapes, the
// contributor interfaces and guards, and the shared node constructors. It is
// light on purpose, so a plugin on the default path (the database, the API)
// can contribute to the design graph without loading the graph builder, which
// only `build()` needs (`./design-graph`).
import type { Module } from '../application/module';
import type { Plugin } from '../application/module.types';
import type { ContributionKind, InfraKind } from '../capabilities/manifest.types';
import type { DesignBuilder } from './design-graph';

export const DESIGN_GRAPH_COMPATIBILITY = 'provisional' as const;
export const DESIGN_GRAPH_ARTIFACT = 'design/graph.json' as const;

export type DesignNodeKind =
  | 'feature'
  | 'module'
  | 'api.operation'
  | 'api.schema'
  | 'service'
  | 'data.schema'
  | 'data.table'
  | 'data.migration'
  | 'event.topic'
  | 'event.outbox'
  | 'event.handler'
  | 'client.generated'
  // A hand-written client that declares which producer it calls. Kept distinct
  // from 'client.generated' so a hand-written call is never read as
  // generated-client authority. Go owns the authoring API today; this runtime
  // only has to agree on what is valid on the wire.
  | 'client.typed'
  // Workspace-level kinds minted by tooling from native workspace declarations
  // (putnami.json), never by this runtime: a framework producer only knows its
  // own project. They stay distinct kinds so a project or command can never be
  // promoted to a product feature by naming convention; this runtime only has
  // to agree on what is valid on the wire.
  | 'project'
  | 'command'
  // Native composition facts. These are technical nodes contained by the
  // feature's module; none is inferred into product intent by name.
  | 'config'
  | 'infra'
  | 'lifecycle'
  | 'test';

export type DesignEdgeKind =
  | 'implementedBy'
  | 'contains'
  | 'exposes'
  | 'injects'
  | 'accepts'
  | 'returns'
  | 'reads'
  | 'writes'
  | 'enqueues'
  | 'publishes'
  | 'subscribes'
  | 'generatedFrom'
  | 'calls'
  // One direct project-to-project workspace dependency, minted by tooling.
  // Never transitive: an indirect dependency is absent rather than invented.
  | 'dependsOn';

/**
 * Authority levels, strongest first. `currently-unmodeled` is the weakest and is
 * not a guess: the relationship is natively declared but its producer lineage
 * cannot be proven exactly, and the framework refuses to invent it.
 */
export type DesignAuthority = 'exact' | 'derived' | 'heuristic' | 'currently-unmodeled';

export interface DesignProvenance {
  path: string;
  line?: number;
  symbol?: string;
}

export interface DesignNode {
  id: string;
  kind: DesignNodeKind;
  name: string;
  properties?: Record<string, string>;
  provenance?: DesignProvenance;
}

export interface DesignEdge {
  from: string;
  to: string;
  kind: DesignEdgeKind;
  authority: DesignAuthority;
  properties?: Record<string, string>;
  provenance?: DesignProvenance;
}

export interface DesignGraph {
  compatibility: typeof DESIGN_GRAPH_COMPATIBILITY;
  project: string;
  nodes: DesignNode[];
  edges: DesignEdge[];
}

/**
 * One contribution of the project being built. It deliberately carries no owner
 * project: the describe producer owns exactly one project and stamps it, so a
 * workload cannot claim a contribution belonging to one of its dependencies.
 */
export interface FeatureContributionRef {
  readonly kind: ContributionKind;
  readonly subkind?: string;
  readonly key: string;
}

/**
 * One authored maturity requirement of the declaring feature, paired with the
 * exact contribution that supports it.
 *
 * This is the whole authoring surface for generated technical evidence. The
 * stage comes from the authored requirement in the feature declaration, and the
 * evidence ID, issuer, source binding, provenance, and subject are computed by
 * the build — so a declaration states which fact proves which requirement, and
 * nothing else.
 */
export interface FeatureProof {
  readonly requirement: string;
  readonly contribution: FeatureContributionRef;
}

export interface FeatureDefinition {
  id: string;
  name: string;
  outcome: string;
  owner: string;
  /**
   * Associations that let a build emit Feature Evidence instead of leaving a
   * technical fact unclassified. Inert observational metadata: read only during
   * describe, and never consulted by composition or lifecycle.
   */
  readonly proves?: readonly FeatureProof[];
}

export interface DeclaredFeature extends FeatureDefinition {
  provenance?: DesignProvenance;
}

/**
 * Design-time selection of native owners that one feature declaration composes
 * without owning them in the module tree.
 *
 * A feature is normally implemented by its declaring module and everything below
 * it. Real compositions are wider than one subtree: a library composer mounts
 * sibling modules next to each other, and a workload's root `api()` plugin owns
 * the file routes that call into them. Selecting those owners keeps a single
 * full declaration instead of copied bindings, wrapper modules, or a broad
 * ancestor claim that would attribute unrelated behavior to the feature.
 *
 * The selection is read at build time from the already-composed module tree. It
 * never mounts, re-mounts, or re-orders anything: DI registration, plugin
 * collection order, and lifecycle are untouched.
 */
export interface FeatureComposition {
  /**
   * Modules composed elsewhere in the same application that this feature also
   * implements. Each module is selected by identity, so an unselected sibling
   * stays outside the feature.
   */
  readonly modules?: readonly Module[];

  /**
   * Project-relative source paths — a file, or a directory holding several —
   * whose native declarations belong to this feature. Used to select scanned
   * file routes owned by a workload root plugin that sits outside every feature
   * scope. The longest matching selection wins, as in `relateFromSource`.
   *
   * Paths resolve against the building project's root, and only declarations
   * from an owner outside every feature scope are associated: a surface already
   * inside one is attributed to the feature that owns it, not to the selection.
   */
  readonly sources?: readonly string[];
}

export interface DesignContributor {
  contributeDesign(builder: DesignBuilder): void | Promise<void>;
}

/** One infrastructure fact exposed through the bounded native seam. */
export interface DesignInfraRequirement {
  readonly name: string;
  readonly kind: InfraKind;
  readonly provenance?: DesignProvenance;
  /**
   * Native declaration sources that may attribute a root-owned resource to a
   * feature. Several declarations can require the same logical resource, so
   * these locations belong on ownership edges rather than in node identity.
   */
  readonly sources?: readonly DesignProvenance[];
}

/**
 * Native infrastructure contributor. Unlike DesignContributor this can only
 * report the logical resources an ordinary framework registry already owns.
 */
export interface InfraContributor {
  designInfraRequirements(): readonly DesignInfraRequirement[];
}

export function isInfraContributor(value: unknown): value is InfraContributor {
  return (
    typeof value === 'object' &&
    value !== null &&
    'designInfraRequirements' in value &&
    typeof (value as InfraContributor).designInfraRequirements === 'function'
  );
}

/** Closed classifications for explicitly registered tests. */
export type DesignTestKind = 'unit' | 'integration' | 'conformance' | 'e2e';

/**
 * Binds one declared test to an authored executable-spec check: the feature,
 * the feature-local requirement, and the exact check ID from the manifest's
 * verification criterion. Discoverability only — the graph shows
 * which declared test is EXPECTED to protect which check, but a declared
 * binding can never itself prove a passing test: only the test adapter's
 * observed verdict does.
 */
export interface DesignTestProof {
  readonly feature: string;
  readonly requirement: string;
  readonly check: string;
}

export interface DesignTest {
  readonly name: string;
  readonly kind: DesignTestKind;
  readonly proves?: readonly DesignTestProof[];
  readonly provenance?: DesignProvenance;
}

/** Bounded test registration seam; it never scans or infers test files. */
export interface TestContributor {
  designTests(): readonly DesignTest[];
}

export function isTestContributor(value: unknown): value is TestContributor {
  return (
    typeof value === 'object' &&
    value !== null &&
    'designTests' in value &&
    typeof (value as TestContributor).designTests === 'function'
  );
}

/**
 * The design identity of one injectable dependency, keyed by its DI token label
 * ({@link tokenName}).
 *
 * Every producer that observes the same token must mint a byte-identical node:
 * {@link DesignBuilder.addNode} rejects two differing declarations of one id, and
 * reconciling them is the point — an endpoint that injects a repository token,
 * the module registration that provides it, and the database plugin that knows
 * which table it targets all describe the same service. Keeping the shape in one
 * function is what stops those three producers from drifting into a conflict
 * that fails a build.
 */
export function designServiceNode(token: string): DesignNode {
  return { id: `service:${token}`, kind: 'service', name: token };
}

/**
 * The design identity of one datasource namespace. A migration source declares
 * the schema it writes into while a `Table()` declares the schema it lives in;
 * both name the same namespace, so both mint this node. `engine` is part of the
 * shape because omitting it in one producer would make the two declarations
 * conflict on the first project that has a migration and a table in one schema.
 */
export function designDataSchemaNode(declaration: { datasource: string; engine: string; schema?: string }): DesignNode {
  const schema = declaration.schema ?? '';
  return {
    id: `data.schema:${declaration.datasource}${schema ? `:${schema}` : ''}`,
    kind: 'data.schema',
    name: schema || declaration.datasource,
    properties: {
      datasource: declaration.datasource,
      engine: declaration.engine,
      ...(schema ? { schema } : {}),
    },
  };
}

export function isDesignContributor(value: unknown): value is DesignContributor {
  return (
    typeof value === 'object' &&
    value !== null &&
    'contributeDesign' in value &&
    typeof (value as DesignContributor).contributeDesign === 'function'
  );
}

/**
 * A plugin that composes other plugins privately instead of mounting them on
 * the module tree. Only plugins reachable from `collectPlugins()` receive a
 * builder, so a controller that owns an inner `events()`/`sql()` plugin would
 * otherwise drop its native contributions — the gap that forces graph-only
 * wrapper plugins to restate facts the inner plugin already owns.
 *
 * Delegates contribute under the SAME owning module, and the seam is read only
 * while the disposable design graph is built: it never changes plugin
 * lifecycle, hook ordering, or dependency injection.
 */
export interface DesignDelegate {
  designDelegates(): readonly Plugin[];
}

export function isDesignDelegate(value: unknown): value is DesignDelegate {
  return (
    typeof value === 'object' &&
    value !== null &&
    'designDelegates' in value &&
    typeof (value as DesignDelegate).designDelegates === 'function'
  );
}

/**
 * A contributor whose declarations each carry their own source location, so the
 * feature that owns one is decided by containment rather than by the module the
 * plugin happens to be registered on.
 *
 * An application-wide plugin is registered once on the application root — the
 * SQL plugin owns one runner and one primary datasource for the whole workload —
 * and that root normally declares no feature. Scoping such a contributor to its
 * owner would silently drop every declaration it reports for the documented
 * composition. Opting in runs it with an unscoped builder instead:
 * `relateFromModule` no-ops, while `relateFromSource` still attributes each
 * declaration to the feature directory that contains it. A declaration outside
 * every feature directory stays an unreachable node, which no feature
 * projection selects.
 */
export interface SourceScopedDesignContributor extends DesignContributor {
  readonly designAttribution: 'source';
}

export function isSourceScopedDesignContributor(value: unknown): value is SourceScopedDesignContributor {
  return isDesignContributor(value) && hasSourceScopedDesignAttribution(value);
}

/** Source-attributed native infrastructure without arbitrary graph mutation. */
export interface SourceScopedInfraContributor extends InfraContributor {
  readonly designAttribution: 'source';
}

/** Every bounded native contributor that can attribute root-owned facts by source. */
export type SourceScopedContributor = SourceScopedDesignContributor | SourceScopedInfraContributor;

export function isSourceScopedContributor(value: unknown): value is SourceScopedContributor {
  return hasSourceScopedDesignAttribution(value) && (isDesignContributor(value) || isInfraContributor(value));
}

function hasSourceScopedDesignAttribution(value: unknown): boolean {
  return (
    typeof value === 'object' &&
    value !== null &&
    'designAttribution' in value &&
    (value as { designAttribution?: unknown }).designAttribution === 'source'
  );
}
