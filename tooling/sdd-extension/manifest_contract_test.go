package sdd

import (
	"go.putnami.dev/protocol/features/spectest"

	"encoding/json"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	proto "go.putnami.dev/protocol/extension"
	featureproto "go.putnami.dev/protocol/features"
	supportproto "go.putnami.dev/protocol/support"
	wsproto "go.putnami.dev/protocol/workspace"
	sdkmanifest "go.putnami.dev/sdk/extension/manifest"
)

// This file is @putnami/sdd's manifest conformance harness. It runs the SAME
// predicates the CLI, the SDK and `putnami extensions validate` run
// (proto.FullValidateManifest, which carries the v3 task-contract rules)
// against the REAL committed manifest, so a declaration a consumer's workspace
// would reject is rejected in this project's own test run first.
//
// On top of that it pins ONE AUTHOR: authoredManifest below is the manifest,
// written in Go through the extension SDK's builder, and the committed
// putnami.extension.json must be that document. A hand edit to the JSON that
// the authoring program does not make is a test failure here rather than a
// difference nobody notices.

const manifestPath = "putnami.extension.json"

// authoredManifest is the SDK-builder authoring of this extension's manifest —
// the single source of truth TestCommittedManifestIsTheAuthoredOne holds the
// committed JSON to.
//
// The runtime goes through Builder.Runtime, before Build, because the tasks
// name the input selectors it lists. One thing the builder cannot express is
// set afterwards, and re-validated through sdkmanifest.Validate so nothing
// skips the protocol's verdict: cliContract. Build stamps it only when the
// manifest declares a contract surface it can be earned against; see
// TestScaffoldStampsItsContractExplicitly for why this manifest has to carry
// the stamp anyway.
func authoredManifest(t *testing.T) *proto.Manifest {
	t.Helper()

	builder := sdkmanifest.New("@putnami/sdd", "").
		Command("sdd-selfcheck", proto.CommandDefinition{
			Description: "Report the @putnami/sdd runtime and the job context the orchestrator hands it.",
			Visibility:  "internal",
			Quiet:       true,
			Activation:  "workspace-once",
			Run:         []proto.PipelineStep{{ID: "selfcheck", Task: "sdd-selfcheck-exec"}},
		}).
		// `validate` is PROJECT-scoped and `validate-workspace` is
		// workspace-once, and they are two commands for that reason alone: one
		// command carries one activation, and features/specs are about a
		// project's own documents while architecture is about the workspace
		// graph (D1). That split is scheduling reality, not a user-facing
		// concept, so `alsoRuns` couples them at the request: asking for
		// `validate` plans `validate-workspace` too, with its own activation,
		// even when no project's features or specs are touched.
		Command("validate", proto.CommandDefinition{
			Description: "Validate a project's specs against the features they detail, and prove the project's settled decisions against the files their checks name. " +
				"The features themselves are validated once per workspace, by the features step of validate-workspace, which validate also runs.",
			// The command activates for a project that authors a feature, a
			// spec or a decision. A project with none has nothing to validate,
			// so it is pruned at plan time rather than skipped at run time.
			ActivationFiles: []string{"putnami.features.json", "features/*.json", "specs/*.json", "decisions.json", "decisions/*.json"},
			AlsoRuns:        []string{"validate-workspace"},
			// Both validation commands check their subject against its
			// criteria, and declare it, so a workspace without @putnami/dev
			// keeps the kind.
			Traits: &proto.CommandTraits{Kind: proto.CommandKindCriteria},
			// The features of every project are a step of validate-workspace:
			// their key is the whole candidate cut, so one task answers for
			// every project, and the CLI fails a run only on the findings of
			// the projects it selected.
			// Each step activates on its own documents, so a project with no
			// registry starts no decisions job, and one with only a registry no
			// specs job.
			Run: []proto.PipelineStep{
				{ID: "specs", Task: "specs-validate",
					Activation: &proto.StepActivation{Files: []string{"putnami.features.json", "features/*.json", "specs/*.json"}}},
				// The project's own decisions: a run that selects the project
				// proves them, keyed on the files their checks name.
				{ID: "decisions", Task: "project-decisions-validate",
					Activation: &proto.StepActivation{Files: []string{"decisions.json", "decisions/*.json"}}},
			},
		}).
		Command("validate-workspace", proto.CommandDefinition{
			Description: "Validate the workspace's architecture declarations against its resolved project graph, the executable-spec enforce floor against the specs.baseline.json each enforced project commits, the settled decisions in the committed decision registries, and the committed <lang>/samples/recipes.json indexes, write .github/CODEOWNERS from the owners each putnami.json declares, check the links of every README.md file and doc/ tree of the workspace, check that the proposed squash commit keeps the breaking marker the commits of the change declare and, when the workspace forbids it, names no agent, and, when the workspace declares a feature-coverage debt list, check that every project carries a feature, a spec or a featureAuthority and that the list holds no entry the merge base with the impacted baseline lacks, check each putnami.verdict-policy.json file and the directory it sits in, check that every Putnami version pin names one version, and validate the feature manifests of every project and the evidence behind them, stating each finding as an evidence fragment the CLI judges for the projects a run selects.",
			Activation:  "workspace-once",
			Traits:      &proto.CommandTraits{Kind: proto.CommandKindCriteria},
			// The thirteen steps are independent workspace-wide steps; none reads
			// another's answer, so no dependsOn orders them.
			Run: []proto.PipelineStep{
				{ID: "architecture", Task: "architecture-validate"},
				{ID: "specs-ratchet", Task: "specs-ratchet-validate"},
				{ID: "decisions", Task: "decisions-validate"},
				{ID: "recipes", Task: "recipes-validate"},
				{ID: "codeowners", Task: "codeowners-sync"},
				{ID: "docs-links", Task: "docs-links-validate"},
				{ID: "breaking-marker", Task: "breaking-marker-validate"},
				{ID: "agent-attribution", Task: "agent-attribution-validate"},
				{ID: "feature-coverage", Task: "feature-coverage-validate"},
				{ID: "feature-coverage-ratchet", Task: "feature-coverage-ratchet-validate"},
				{ID: "verdict-policy", Task: "verdict-policy-validate"},
				{ID: "version-pins", Task: "version-pins-validate"},
				{ID: "features", Task: "features-validate"},
			},
		}).
		Task("features-validate", proto.TaskDefinition{
			Description: "Validate the durable feature manifests of every project `validate` activates on, and the evidence backing their requirements, once per workspace: " +
				"each project as a per-project task would, with the same rules and severities, except the evidence findings of a requirement: no missing or stale one for a requirement a specs.baseline.json lists, unless it is a rolling-window threshold, since the spec gate judges its checks where tests run, and, once options.sdd.requirementEvidence is declared in putnami.workspace.json, an error for each one its debt list does not name, each contradicted one, and each entry whose requirement is proved or undeclared. " +
				"It states what it finds as finding fragments in putnami-evidence.jsonl, a required file of its command output it writes on every run, empty when it finds nothing, each fragment located at the workspace file it names. " +
				"It publishes no diagnostic and succeeds whatever the findings say: " +
				"the CLI fails the run on the error findings of the projects the run selected. " +
				"The task declares selection none: it reads no selection and is given none, so it writes the same file under every selection and one cache entry serves every selection. " +
				"Its findings read the workspace's Git candidate cut and nothing else: " +
				"the tracked files and the untracked files no ignore rule excludes, which the input `git:**` holds, so editing, adding, deleting or renaming any file it reads moves the key, and an ignored file is neither read nor keyed. " +
				"That key is an interim, " +
				"until an evidence collector keys each check on the files it reads. " +
				"Across runs the task keeps each project's evaluation in a memo under the job's cacheRoot, with a digest of the answer to every read the evaluation made, and evaluates again only the projects whose reads answer otherwise; " +
				"the memo is never an input, so a hit, a miss and a refused memo write the same bytes. " +
				"An evidence source binding records each bound file's bytes or link text and its executable bit, and the key holds the bit too; " +
				"a submodule or an unmerged path produces no key, so the task then runs uncached. " +
				"Every project is read at the tree base version 0.0.0, the version the CLI gives a task the cache can serve, and nothing it writes names a commit, so two runs on one tree share one entry whatever the commit, the ref or the checkout. " +
				"The task's project is the workspace root, and the project port names its manifest so that the project side of the key reads no ignored build output.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"features-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			Inputs: map[string]proto.TaskInputPort{
				// The workspace's cut the repository port keys, read from one file of the run.
				"workspaceCandidateFiles": {From: "runtime"},
				// The read set: manifests and evidence at every root, the
				// capability manifests evidence reaches, and every file a source
				// binding hashes.
				"repository": {From: "workspace", Files: []string{"git:**"}},
				// The project is the workspace root. A project side left empty
				// would key on every file under it, ignored build output included.
				"manifest": {From: "project", Files: []string{"putnami.features.json", "features/*.json"}},
			},
			// It reads every project's source tree — the durable manifests and
			// every evidence fragment beside them — so it is serialized after
			// the tasks that REWRITE that tree. A formatter that reflows a JSON
			// document while this task parses it is a verdict about bytes that
			// no longer exist.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			// Cache captures the declared fragment file (no noOutput): the CLI
			// reads it after the session from a run and from a cache hit alike.
			Cache: cacheEnabled(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Feature validation report: the projects validated, the distinct features, requirements and evidence assessed, and the findings stated, counted by severity."},
			},
			// What the task writes is the same under every selection, so it
			// declares it reads none: its job context carries no selection and
			// its key holds no selected project.
			Selection: proto.TaskSelectionNone,
			// Required, never optionalEmpty: the task writes the file on every
			// run, empty when it finds nothing, so the CLI never reads an
			// earlier run's file.
			Declares: sdkmanifest.Declares(
				sdkmanifest.Output("evidence", sdkmanifest.File("putnami-evidence.jsonl",
					sdkmanifest.InCommandOutput(),
					sdkmanifest.Describe("Evidence fragments: one finding fragment for each feature finding of a validated project, located at the workspace file it names. Empty when nothing is found."))),
			),
		}).
		Task("specs-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Validate one project's specs against the features they detail, resolve their decision links in this worktree, and report the completeness gaps around them. " +
				"It OWNS one project's rows and READS the workspace's authored identities: a spec is keyed by feature id, one spec per feature is a workspace-wide guarantee, " +
				"and a subset cannot prove either. The key follows the read set rather than the ownership — the two project ports name what this task reports on, " +
				"the workspace ports name the identity tier it resolves against, the external specs it reads and the support catalog — because a key that stopped at the project would let a sibling's manifest change this verdict silently. " +
				"On a valid repository it additionally emits the executable-criteria projection (D9): the bounded (feature, requirement) → criterion join derived only from " +
				"manifests and specs, which core joins with run observations. The projection is a declared output so a cache hit restores it byte-identically.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"specs-validate"},
			Cwd:       "{projectRoot}",
			TimeoutMs: 120000,
			Inputs: map[string]proto.TaskInputPort{
				"manifest": {From: "project", Files: []string{"putnami.features.json", "features/*.json"}},
				"specs":    {From: "project", Files: []string{"specs/*.json"}},
				// The identity tier, and the reason it is workspace-scoped is
				// measured rather than assumed: a feature relation resolves
				// against every authored manifest, and go/templates/go-library
				// declares a parent authored in tooling/scaffold. A per-project
				// read set reported that real relation as dangling.
				"identity": {From: "workspace", Files: []string{
					"**/putnami.features.json",
					"**/features/*.json",
					"**/specs/*.json",
					"**/putnami.json",
					"putnami.workspace.json",
					"!**/.gen/**",
				}},
				// The files an external spec may live in. A manifest's path cannot
				// key a task, so the port holds each extension a reader reads, and
				// discovery reads those files through the same candidate cut.
				"externalSpecs": {From: "workspace", Files: []string{
					"git:**/*.md",
					"git:**/*.feature",
				}},
				// The reviewed support catalog the completeness assessment reads:
				// a publishable project with no catalog entry is a reported gap,
				// so editing the catalog changes this verdict.
				"support-catalog": {From: "workspace", Files: []string{supportproto.CatalogFilename}},
				// The workspace-root list of the specs allowed over the word
				// limit: editing an entry changes which spec is refused.
				"spec-length-allowance": {From: "workspace", Files: []string{featureproto.SpecLengthAllowanceFilename}},
			},
			// Serialized after the project's source writers for the same reason
			// as features-validate — and here it also protects the KEY: a
			// verdict cached against pre-format bytes would be restored for a
			// tree whose files the formatter has since rewritten.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			// Cache captures the declared projection (no noOutput): losing the
			// projection on a hit would silently disarm the spec gate.
			Cache: cacheEnabled(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Spec validation report: counts, completeness gaps and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(
				sdkmanifest.Output("criteria", sdkmanifest.File("spec-criteria.json",
					sdkmanifest.InCommandOutput(),
					sdkmanifest.OptionalEmpty(),
					sdkmanifest.Describe("Executable-criteria projection: every textual spec requirement of this project joined to its same-ID authored feature requirement and criterion. Absent when the project's specs state no requirement."))),
			),
		}).
		Task("architecture-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Automatically validate the workspace's ARC/DARC declarations according to committed options.sdd.verification.architecture: enforce blocks on coherent findings, report publishes them as advisory warnings, and off skips this automatic evaluation. " +
				"Policy/config/parse/provider-view errors remain blocking, and the effective mode and provenance are always reported. The evaluation compares declarations with the exact cross-domain edges of the resolved project graph. " +
				"It also reads each mapped project's committed capability manifest and compares the framework implementations recorded there with the declared imports, " +
				"reporting a declared active contract nothing implements and an implemented one nobody declared. That is committed-file evidence, never runtime observation. " +
				"Runs over the CURRENT WORKTREE ONLY and reads no git history: the shrink-only baseline comparison resolves a commit, which is state this task's key does not name, " +
				"so folding it in would make a restored verdict depend on which ref origin/HEAD points at. Dropping it is stricter, never laxer — nothing is excused as known debt — " +
				"and shrink-only ratcheting stays with the interactive `putnami architecture validate --baseline REF`.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"architecture-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// No project port: a waiver's expiry is judged against today's
			// date, which no input holds, so the step keeps the project side
			// that reads every file under the root and runs again on every
			// change, until the date is keyed.
			Inputs: map[string]proto.TaskInputPort{
				"policy": {From: "workspace", Files: []string{"putnami.workspace.json"}},
				// The verdict reads the project graph from the job context,
				// whose edges other extensions' builds report. A `git:` input
				// makes the CLI key that membership, which the workspace
				// config's bytes, read without extension pins, no longer
				// stand for.
				"membership": {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
				"declarations": {From: "workspace", Files: []string{
					"**/putnami.architecture.json",
					"**/architecture.baseline.json",
					"**/architecture.waivers.json",
				}},
				// Framework evidence. A committed capability
				// manifest carries the domain-access rows this verdict joins to
				// the declarations, so it is named in the key like every other
				// file the task opens. Reading it is what keeps the check
				// cacheable: the alternative — asking a build to run — would put
				// unkeyed state behind a restored verdict. The task reads the
				// committed manifest only, never the generated copy under a
				// project's .gen, which a build task of the same run writes.
				"evidence": {From: "workspace", Files: []string{
					"**/schema/capabilities.json",
					"!**/.gen/**",
				}},
			},
			// No `reads` resource. The only files this task opens are the ARC
			// declarations and the two debt artifacts, and no task in any
			// extension writes them — a workspace-scoped `sources` read would
			// declare a conflict that does not exist and serialize against
			// nothing (project-scoped and workspace-scoped resources are
			// separate conflict keys).
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Architecture validation report: effective mode and provenance, evaluation state, repository counts, coverage, findings and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("specs-ratchet-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Compare the executable-spec enforce floor against the specs.baseline.json each enforced project commits, with the protocol's shrink-only rule. " +
				"The CURRENT floor — every project whose effective options.sdd.verification.specs is enforce, with the feature#requirement identities its criteria make executable — " +
				"is derived from the same committed manifests, specs, and options every other gate surface reads. An enforced project that regressed to report/off, or lost a recorded " +
				"requirement, fails; the reviewed policy change is an edit to the project's committed baseline in the same diff. " +
				"Once any baseline is committed, a file that differs from the bytes `putnami specs baseline --update` writes (a grown floor, an enforced project without its file, a file in another layout) fails with sdd.stale_specs_baseline; a workspace that commits none passes with an adoption warning. " +
				"Runs over the CURRENT WORKTREE ONLY and reads no git history, so the declared inputs cover the whole read set and a cached verdict stays honest: " +
				"the manifests, specs, configs and baselines its floor patterns name, and what the specs:workspace input selector lists, the external specs the manifests name among them, " +
				"with the listing of the cut beside them. An edit to a README or a source file replays the verdict from the cache.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"specs-ratchet-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			Inputs: map[string]proto.TaskInputPort{
				// The whole read set: discovery (manifests and specs), policy
				// (project and workspace options), and the committed floor.
				// Nothing under a project's generated .gen tree belongs to it.
				"floor": {From: "workspace", Files: []string{
					"**/putnami.features.json",
					"**/features/*.json",
					"**/specs/*.json",
					"**/putnami.json",
					"putnami.workspace.json",
					"**/specs.baseline.json",
					"!**/.gen/**",
				}},
				// The external specs the manifests name, which no pattern can:
				// the selector lists them, and the listing of the cut keys which
				// of them are candidates. The membership port keys the graph the
				// floor derives each project's policy from.
				"specs":          {From: "project", Files: []string{"specs:workspace"}},
				"membership":     {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
				"candidateFiles": {From: "runtime"},
			},
			// No `reads` resource for the same reason as architecture-validate:
			// every file this task opens is named by its input patterns, and no
			// task in any extension rewrites them.
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Specs ratchet report: the derived enforce floor, the committed baseline's presence, the shrink/growth accounting, and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("decisions-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Prove the workspace's root decision registry against this worktree, and read every project's for what belongs to no single project: each registry is usable, ids are unique across them ignoring case, every ADR a registry links is a file, and the project of each project registry runs @putnami/sdd, whose validate proves it. " +
				"A registry is a decisions/ directory with one <id>.json file per decision, or one decisions.json, never both. Each decision states a settled value with a stable id, the date it was settled and who settled it, " +
				"and carries either a json-value check validate proves or the reviewOnly mark a reviewer holds, which passes with a warning that names the ways out. A violation fails naming the decision \u2014 id, statement and settled date \u2014 so the way out is to " +
				"change the decision, not the code; an absent registry is adoption, never a failure. A check reads the candidate files its own `files` globs name, and a repository authors those globs, " +
				"so the task is keyed on what the decisions:workspace input selector lists: every registry, the ADRs they link, the putnami.json files that say which extensions a registry's project runs, and every file a root glob matches on the disk, " +
				"with the listing of the workspace's Git candidate cut beside them, and on putnami.workspace.json, whose disable list it reads, without the extension pins: the task reads no pin, so moving one replays the verdict unless a root check names that file. An edit to a file no root glob names replays the verdict from the cache, and an ignored file is never read. " +
				"There is no verification-mode knob: a decision a repository wrote down and dated is either held or re-decided, and a report mode would be the silent re-decision the registry exists to prevent.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"decisions-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			Inputs:    decisionInputs("decisions:workspace"),
			// It reads arbitrary committed files a repository's own globs name,
			// so it is serialized after the tasks that REWRITE the tree: a
			// formatter reflowing a JSON document while this task parses it
			// would be a verdict about bytes that no longer exist, keyed on
			// bytes it did not read.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Decision report: registry presence, the settled/enforced/review-only accounting of the root registry, the files checked, and one finding per violating file."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("project-decisions-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Prove one project's decision registry, a decisions/ directory with one <id>.json file per decision or one decisions.json, against the candidate files its checks' globs name inside the project directory. " +
				"A violation fails naming the decision \u2014 id, statement and settled date \u2014 and an absent registry is adoption. A glob that reaches a file of a project nested in the project fails, naming the registry the decision belongs in, so the decisions input declares nestedProjects and its selector may list that file. The root registry belongs to validate-workspace. " +
				"The task is keyed on what the decisions:project input selector lists, the registry and every file a glob matches on the disk, with the listing of the project's Git candidate cut and the workspace membership beside them, " +
				"so --projects and --impacted select it like any other task, and an edit to a file no glob names replays the verdict from the cache.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"project-decisions-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			Inputs:    decisionInputs("decisions:project"),
			// Serialized after the tasks that rewrite the tree, for the reason
			// decisions-validate gives.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Decision report of the project's registry: the settled/enforced/review-only accounting, the files checked, and one finding per violating file."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("recipes-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Check every committed <lang>/samples/recipes.json against this worktree. Each recipe maps one intention to the sample that demonstrates it, " +
				"the framework primitives it uses and the hand-rolled shapes it replaces; a recipe whose sample is not a directory fails naming it, a second recipe for one intention fails, " +
				"and an absent index is adoption. The task reads the workspace's Git candidate cut, where a sample directory exists when it holds a candidate file. " +
				"Its key holds what the recipes:workspace input selector lists, the indexes, the inline files their recipes show and, when a recipe names an AI.md under node_modules/, " +
				"the package.json of every directory outside node_modules, vendor and dot directories that holds an AI.md, with the listing of the cut and the workspace membership beside them: " +
				"deleting, renaming or emptying a sample directory moves the key, and an edit to a file the check does not read replays the verdict from the cache.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"recipes-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			Inputs:    recipeInputs(),
			// Serialized after the tasks that rewrite the tree, like
			// decisions-validate: a formatter reflowing an index while this task
			// parses it would be a verdict about bytes that no longer exist.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Recipe report: the index files read, the recipe count, and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("feature-coverage-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Check that every workspace project carries a feature authored in its own putnami.features.json or features/*.json, a spec under its own specs/, or a reviewed featureAuthority in its putnami.json: an owner that names an authored feature, or none with a reason. " +
				"A project that carries none fails unless options.sdd.featureCoverage.debt in putnami.workspace.json names it. The list is exact: an entry whose project is covered, or that names no project, fails until it is removed. " +
				"A workspace that declares no options.sdd.featureCoverage has not adopted the gate and passes with a note. " +
				"The task reads the manifests and specs through the workspace's Git candidate cut and each project's putnami.json from the job context. " +
				"Its key holds what the specs:workspace input selector lists, every feature manifest, native spec and specs baseline outside node_modules, vendor and dot directories " +
				"and the external specs the manifests name, with the listing of the cut and the workspace membership with each project's config beside them: " +
				"declaring a feature, a spec or a featureAuthority moves the key, an ignored file covers nothing, and an edit to a README or a source file replays the verdict from the cache.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"feature-coverage-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// The selector lists every manifest and spec; the membership port
			// holds each project's putnami.json, and the key the workspace
			// config with the debt list.
			Inputs: featureCoverageInputs(),
			// Serialized after the tasks that rewrite the tree, like
			// decisions-validate: a formatter reflowing a manifest while this
			// task parses it would be a verdict about bytes that no longer exist.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Feature-coverage report: whether the gate is adopted, the projects judged, how many a feature or spec and a featureAuthority cover, the debt list, the uncovered projects, and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("feature-coverage-ratchet-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Read options.sdd.featureCoverage.debt and options.sdd.requirementEvidence.debt in putnami.workspace.json at the merge base of the run's impacted baseline and HEAD, " +
				"and fail with sdd.grown_coverage_debt or sdd.grown_evidence_debt naming each current entry that list does not hold: each debt list only shrinks. A removed or kept entry passes. " +
				"A workspace that declares neither option, a run without an impacted baseline, and a merge base that does not declare the option pass with a note; a shallow clone fails. " +
				"Served from the cache under a key that holds the history since the baseline, the workspace config at the merge base included, which the CLI reads once per run and hands the step, " +
				"and putnami.workspace.json, which holds the current lists: a new commit, another baseline or an edited list runs it again.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"feature-coverage-ratchet-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// No sources read: the current lists arrive on the job context from
			// putnami.workspace.json, which a workspace port keys, and the others
			// in its change history, read from a commit no task of the run
			// rewrites, which the CLI keys. The report is pure data.
			Inputs: map[string]proto.TaskInputPort{
				"root":            rootPort,
				"changeHistory":   {From: "runtime"},
				"workspaceConfig": {From: "workspace", Files: []string{"putnami.workspace.json"}},
			},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Feature-coverage ratchet report: whether the gate is adopted, the baseline, the merge base, the current and merge-base debt lists, the new entries, and diagnostics in list order."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("version-pins-validate", proto.TaskDefinition{
			// It reads the extension pins, so it keys them: no ExtensionPins.
			Description: "Check that every Putnami version pin of the workspace names one version: an extension or template putnami.workspace.json pins to an exact release and the release putnami.lock.json records for it, an @putnami/* npm package pinned to an exact version in the dependency sections, overrides, resolutions and catalogs of every package.json, and a go.putnami.dev module replaced with a version in go.work and in the go.mod of each module go.work uses. " +
				"A pin that names two versions fails with sdd.version_pins_disagree, naming each place and version, and says that pins move only through putnami upgrade; a file that holds pins and does not parse fails with sdd.version_pins_unreadable. " +
				"A range, a channel, latest, an empty constraint, a local path, workspace:* and catalog: pin nothing, and a go.mod require is never compared. " +
				"Inside a Git work tree the task reads the candidate cut from its job context, so an ignored file is never read, and it never enters .gen, .git, .putnami, dist, node_modules, out, testdata or vendor. " +
				"The key names every file that holds a pin, the extension pins included, and the cut's listing.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"version-pins-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// The pins port names each file that holds a pin. The step lists
			// the package.json files from the candidate cut its context carries.
			Inputs: map[string]proto.TaskInputPort{
				// The project side names the root's manifest only so that it
				// is not empty: an empty side keys every file under the root.
				"root":           rootPort,
				"candidateFiles": {From: "runtime"},
				"pins":           {From: "workspace", Files: versionPinFiles},
			},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Version pin report: the files read, the number of exact pins, each pin that names more than one version with its places, and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("verdict-policy-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Validate every putnami.verdict-policy.json of the workspace. The ci protocol's strict parser checks the content: an unknown kind, value, key or maturity, " +
				"a map by maturity that does not hold modeled, and a map on a key that concerns no feature fail with the protocol's code, naming the file and the member. " +
				"A file sits at the root, in a project directory, or in a directory above a project whose putnami.json is a scope manifest; a file in any other directory fails with sdd.verdict_policy_location, " +
				"and a file the task cannot read, such as a symbolic link, fails with sdd.verdict_policy_unreadable. A workspace without a policy file passes. " +
				"Inside a Git work tree the task reads the candidate cut from its job context, so an ignored file is never read, and it never enters .gen, .git, .putnami, dist, node_modules, out or vendor. " +
				"The key names the policy file itself, the files that place the root, the scopes and the projects: putnami.workspace.json and every putnami.json, and the cut's listing.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"verdict-policy-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// The policies port names the policy file itself in each pattern,
			// never a glob such as `**/*.json`. The layout port holds the files
			// that place the root, the scopes and the projects.
			Inputs: map[string]proto.TaskInputPort{
				"root":           rootPort,
				"candidateFiles": {From: "runtime"},
				// It places the root, the scopes and the projects from the
				// membership its job context carries: a `git:` input keys it.
				"membership": {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
				"policies": {From: "workspace", Files: []string{
					"putnami.verdict-policy.json",
					"**/putnami.verdict-policy.json",
					"!**/.gen/**",
				}},
				"layout": {From: "workspace", Files: []string{
					"putnami.workspace.json",
					"**/putnami.json",
					"!**/.gen/**",
				}},
			},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Verdict policy report: the policy files found and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("docs-links-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Check every relative link and anchor in the documents of the workspace with the SDK's docslinks rule, once per run whatever the selection: the one link check of the workspace, which no language extension repeats. " +
				"A workspace that lists docs entries in options.evidence.documents names its documents: the task checks exactly the files those patterns select, " +
				"no project opt-out applies, and an entry that selects no file fails the task. One that lists none checks every README.md file and doc/ tree, " +
				"less the projects whose lint docs-links option is false. The task reads the workspace's Git candidate cut, where a link to an ignored file is broken, as it is in a clone. " +
				"Its key holds what the docs:workspace input selector lists, the documents and the Markdown files their links name with an anchor, and, beside them, " +
				"the listing of the cut and the workspace membership: deleting or renaming a link target, or editing a heading an anchor names, moves the key, " +
				"and an edit to a file no document reads, a README outside the patterns or a source file, replays the verdict from the cache.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"docs-links-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			Inputs:    docsInputs(),
			// Serialized after the tasks that rewrite the tree, like
			// recipes-validate: a formatter rewriting a README while this task
			// reads it would be a verdict about bytes that no longer exist.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Documentation link report: the number of documents checked and the sorted broken links."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("breaking-marker-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Compare the proposed squash commit message in PUTNAMI_PROPOSAL_MESSAGE with the commits the change adds since the run's impacted baseline, " +
				"and fail naming each commit that declares a breaking change the message does not. " +
				"Every message is read as a conventional commit with the parser the version bump uses: a \"!\" before the subject colon, or a BREAKING CHANGE: footer in the body. " +
				"An unset message passes with a note; a set message without an impacted baseline, or in a shallow clone, fails. " +
				"Served from the cache under a key that holds the variable and the history since the baseline, which the CLI reads once per run and hands the step: " +
				"a new commit, another baseline or another message runs it again, and an unchanged run restores the verdict.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"breaking-marker-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// The key holds what the step reads: the variable, which an env port
			// hashes, and the commits since the baseline, which the CLI keys and
			// hands the job context.
			Inputs: map[string]proto.TaskInputPort{
				"root":                     rootPort,
				"changeHistory":            {From: "runtime"},
				"PUTNAMI_PROPOSAL_MESSAGE": {From: "env"},
			},
			// No sources read: it reads commits, which no task of the run
			// rewrites, and never the worktree. The report is pure data.
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Breaking-marker report: the squash subject, whether it declares a break, the baseline, the number of commits read, and the commits that declare a break."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("agent-attribution-validate", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "When options.sdd.agentAttribution is \"forbid\", read the proposed squash commit message in PUTNAMI_PROPOSAL_MESSAGE " +
				"and fail naming each line that signs it for a coding agent: a \"Generated by\" or \"Generated with\" footer that names an agent, " +
				"a Co-Authored-By trailer whose name or address is an agent's, or a link to an agent's session. " +
				"A path such as .claude/ and a human co-author pass. An unset or \"allow\" policy, or an unset message, passes with a note; any other option value fails. " +
				"Served from the cache under a key that holds the message and the workspace option: a changed message or a changed option runs the step again, and an unchanged one is restored.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"agent-attribution-validate"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// The key holds what the verdict reads: the variable, hashed with the
			// value the run sees, and the workspace config, which holds
			// options.sdd.agentAttribution. The config is a workspace port, so
			// the key holds the whole file, not the sdd options layer alone.
			Inputs: map[string]proto.TaskInputPort{
				"root":                     rootPort,
				"PUTNAMI_PROPOSAL_MESSAGE": {From: "env"},
				"workspaceConfig":          {From: "workspace", Files: []string{"putnami.workspace.json"}},
			},
			// The report is pure data: the step writes no file.
			Cache: cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Agent-attribution report: the policy, the squash subject, and each line that names an agent with its number and form."},
			},
			Declares: sdkmanifest.Declares(),
		}).
		Task("codeowners-sync", proto.TaskDefinition{
			ExtensionPins: proto.TaskExtensionPinsNone,
			Description: "Write .github/CODEOWNERS from the owners declared in options.sdd.owners: putnami.workspace.json gives the catch-all rule, a scope or project putnami.json gives its directory a rule, " +
				"and the spec-governance files stay with the workspace owners. The committed file is rewritten only when it differs, so it follows the declarations without a command of its own; " +
				"a workspace that declares no owners is left alone. The task reads the workspace's Git candidate cut: the putnami.json of every project and every directory above one, " +
				"the specs.baseline.json files that adopt the spec gate, and the CODEOWNERS file it rewrites. Its key holds those candidates, through `git:` inputs that name them, " +
				"with the listing of the cut and the workspace membership beside them: an edit to a README or a source file replays the verdict from the cache. A run that rewrote the file is never replayed: " +
				"the next run is keyed on the new bytes, and only a run that left the tree unchanged is.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"codeowners-sync"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 120000,
			// Serialized after the tasks that rewrite the tree, like
			// decisions-validate: a formatter reflowing a putnami.json while this
			// task parses it would render owners from bytes that no longer exist.
			Reads: []proto.ResourceRef{{ID: proto.ResourceIDSources}},
			// It rewrites a tracked file, so it says so: the planner serializes it
			// with the other source writers, and the scheduler drops its file
			// digests after it runs, so a later task keys on the new bytes.
			Writes: []proto.ResourceRef{sdkmanifest.SourcesWrite()},
			// The port is project-scoped on purpose: the CLI proves a source
			// writer left the tree unchanged by rehashing its project-side
			// key patterns after the run, and only then replays its result.
			Inputs: codeownersInputs(),
			Cache:  cacheEnabledNoOutput(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "CODEOWNERS report: whether owners are declared, the rendered rules with their declaring file, whether the file was rewritten, and sorted diagnostics."},
			},
			Declares: sdkmanifest.Declares(sdkmanifest.MutatesSources()),
		}).
		Task("sdd-selfcheck-exec", proto.TaskDefinition{
			Description: "Print the extension identity, the job-context protocol version and the resolved `selection` block, then exit. " +
				"Declares no outputs and no effects: it reads only the context file the orchestrator wrote and writes only its own result document. " +
				"Uncacheable on purpose — its whole verdict is about the environment of THIS invocation, so a restored answer from another one would be the single thing it must never report.",
			Kind:      "command",
			Command:   "{extensionRuntime}",
			Args:      []string{"selfcheck"},
			Cwd:       "{workspaceRoot}",
			TimeoutMs: 60000,
			Cache:     sdkmanifest.NoCache(),
			Outputs: map[string]proto.TaskOutputPort{
				"data": {Description: "Extension identity plus the job-context members the SDD engines read."},
			},
			Declares: sdkmanifest.Declares(),
		})

	// The four interactive command groups, and the flat command + task each of
	// their eighteen subcommands needs. They live in manifest_groups_test.go
	// because they are three times the manifest the validation jobs are, and the
	// one-author rule reads better when the table it authors is next to it.
	builder = withSDDCommandGroups(builder)

	builder = builder.Runtime(proto.RuntimeDefinition{
		Executable: "compiled/putnami-sdd",
		Toolchains: map[string]proto.RuntimeToolchain{
			"runtimeCompiler": {
				Lock: "go",
				Candidates: []proto.RuntimeToolchainCandidate{
					{From: proto.RuntimeToolchainCandidateEnvironment, Environment: "GOROOT", Path: "bin/go"},
					{From: proto.RuntimeToolchainCandidatePath, Path: "go"},
					{From: proto.RuntimeToolchainCandidatePutnamiHome, Path: "toolchains/go/go-{version}/go/bin/go"},
				},
				Probe: proto.RuntimeToolchainProbe{
					Args:        []string{"env", "GOVERSION"},
					Expect:      "go{version}",
					Unset:       []string{"GOROOT"},
					Environment: map[string]string{"GOTOOLCHAIN": "local"},
					Self:        &proto.RuntimeToolchainProbeSelf{Args: []string{"env", "GOROOT"}, Path: "bin/go"},
				},
				Environment: map[string]proto.RuntimeToolchainEnvironment{
					"GOROOT":      {From: proto.RuntimeToolchainEnvironmentAncestor, Levels: 2},
					"GOTOOLCHAIN": {From: proto.RuntimeToolchainEnvironmentLiteral, Value: "local"},
				},
				PrependPath: true,
			},
		},
		Prepare: &proto.RuntimePrepare{
			Command: "{extensionRoot}/bin/prepare",
			Args:    []string{"--output", "{runtimeOutput}"},
			// bin/prepare is in its OWN input set on purpose: without it,
			// editing the build script does not change the artifact digest and
			// the CLI keeps serving the binary the previous script produced.
			Inputs:     []string{"bin/prepare", "cmd/**", "go.mod", "go.sum", "internal/**"},
			Toolchains: []string{"runtimeCompiler"},
		},
		// The decision tasks' read set is named by the registries' globs, which
		// no manifest pattern can name: these selectors list it.
		InputSelectors: []string{"decisions:project", "decisions:workspace", "docs:workspace", "owners:workspace", "recipes:workspace", "specs:workspace"},
	})

	built, err := builder.Build()
	if err != nil {
		t.Fatalf("the authored manifest was rejected at authoring time: %v", err)
	}
	// The environment catalog is set after Build, which does not author it.
	built.Environment = environmentCatalog()
	// The stamp the packager earns for this vocabulary: the `git:` inputs of
	// the workspace checks need the contract that keys the executable bit, and
	// the criteria kind of the validation commands needs the command kind
	// contract above it.
	built.CLIContract = proto.RequiredCLIContract(built)
	// The bare `options.<name>` blocks this extension reads for itself, beyond
	// the ones keyed by its own name or path reference. Declaring them never
	// widens THIS extension's cache keys; it lets every other extension's key
	// drop a block its tasks cannot read. `publish` is listed because the spec
	// reader consults a project's publish block; being a command name, it stays
	// in the key of every extension providing `publish` regardless.
	// `evidence` is listed because the link check reads the documents the
	// workspace's options.evidence.documents configures. That block lives in
	// putnami.workspace.json, which the task's `git:**` input already keys.
	built.OptionNamespaces = []string{"sdd", "publish", "evidence"}

	if err := sdkmanifest.Validate(built); err != nil {
		t.Fatalf("the manifest is not conformant once the contract is stamped: %v", err)
	}
	return built
}

// recipeInputs are the ports of recipes-validate: what the recipes:workspace
// selector lists, the listing of the cut the job reads from its context, and
// a `git:` workspace port that makes the CLI key the membership, whose
// projects say which package each published AI.md belongs to.
func recipeInputs() map[string]proto.TaskInputPort {
	return map[string]proto.TaskInputPort{
		"recipes":        {From: "project", Files: []string{"recipes:workspace"}},
		"membership":     {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
		"candidateFiles": {From: "runtime"},
	}
}

// docsInputs are the ports of docs-links-validate: what the docs:workspace
// selector lists, the documents and the files whose headings an anchor names;
// the listing of the cut the job reads from its context, which holds whether
// every other link target exists; and a `git:` workspace port that makes the
// CLI key the membership, whose projects a workspace without docs patterns
// reads.
func docsInputs() map[string]proto.TaskInputPort {
	return map[string]proto.TaskInputPort{
		"documents":      {From: "project", Files: []string{"docs:workspace"}},
		"membership":     {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
		"candidateFiles": {From: "runtime"},
	}
}

// featureCoverageInputs are the ports of feature-coverage-validate: what the
// specs:workspace selector lists, the listing of the cut the job reads from
// its context, and a `git:` workspace port that makes the CLI key the
// membership, whose project configs carry each featureAuthority.
func featureCoverageInputs() map[string]proto.TaskInputPort {
	return map[string]proto.TaskInputPort{
		"specs":          {From: "project", Files: []string{"specs:workspace"}},
		"membership":     {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
		"candidateFiles": {From: "runtime"},
	}
}

// codeownersInputs are the ports of codeowners-sync: the candidates it reads,
// the workspace config with the catch-all owners, each putnami.json, each
// specs.baseline.json and the CODEOWNERS file it rewrites, on a
// project-scoped port the CLI rehashes after the run and keeps under the
// workspace root, and the listing of the cut the job reads from its context.
func codeownersInputs() map[string]proto.TaskInputPort {
	return map[string]proto.TaskInputPort{
		"owners": {From: "project", Files: []string{
			"git:putnami.workspace.json",
			"git:putnami.json",
			"git:**/putnami.json",
			"git:**/specs.baseline.json",
			"git:.github/CODEOWNERS",
			// The file a putnami.json link points at, which the step reads
			// through it; the git: pattern holds the link's text.
			"owners:workspace",
			"!../**",
		}},
		"candidateFiles": {From: "runtime"},
	}
}

// rootPort is the project port of a workspace step whose other inputs are
// workspace, runtime or env ports. The step's project is the workspace root,
// and a project side left empty keys every file under it, a README and a
// source file included; the port names the workspace config, which the step's
// key holds without its pins.
var rootPort = proto.TaskInputPort{From: "project", Files: []string{"putnami.workspace.json"}}

// decisionInputs are the ports of a decision task. The selector lists every
// file the verdict could read, from the disk; which of them are candidates is
// what the candidateFiles port keys: the listing of the cut at or below the
// task's directory, with each path's index mode, which the job reads from its
// context instead of asking Git.
func decisionInputs(selector string) map[string]proto.TaskInputPort {
	// The project step refuses a glob that reaches a nested project, which
	// the membership says, and the workspace step reads the workspace
	// config's disable list and the membership its job context carries. A
	// `git:` input makes the CLI key the workspace membership and the config
	// without the extension pins, which neither step reads (a file the
	// selector listed would key every byte). It is a workspace port: a
	// project one would join the selector's selection, and a selection that
	// mixes a selector with `git:` fails the task outside a Git work tree.
	//
	// The project step reads a file of a nested project its glob reaches, to
	// refuse it: its input declares nestedProjects, so the selector may list
	// that file and the refusal names the registry the decision belongs in.
	return map[string]proto.TaskInputPort{
		"decisions":      {From: "project", Files: []string{selector}, NestedProjects: selector == "decisions:project"},
		"candidateFiles": {From: "runtime"},
		"membership":     {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
	}
}

// committedManifest parses the shipped putnami.extension.json exactly as
// `putnami extensions validate` and the package-time gate do.
func committedManifest(t *testing.T) *proto.Manifest {
	t.Helper()
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}
	m, diags := proto.ParseManifest(data)
	if m == nil || diag.HasErrors(diags) {
		t.Fatalf("parse extension manifest: %s", formatDiagnostics(diags))
	}
	return m
}

func formatDiagnostics(diags []diag.Diagnostic) string {
	if len(diags) == 0 {
		return "<none>"
	}
	msgs := make([]string, 0, len(diags))
	for _, d := range diags {
		msgs = append(msgs, d.String())
	}
	return strings.Join(msgs, "\n  ")
}

// TestCommittedManifestIsTheAuthoredOne is the one-author rule.
//
// Both documents are compared in the PROTOCOL's canonical form — what
// proto.ParseAndValidateManifest leaves a manifest in, which is the shape the
// CLI holds a loaded one in — so the comparison is over the document and never
// over an encoder's field order, a defaulted map spelling, or the JSON
// formatting a human chose. That normalization has to be the protocol's: a
// hand-rolled one would be a second opinion about canonical form, and the drift
// between the two opinions is exactly what this test exists to catch.
//
// It is also what makes the comparison possible at all. proto.Manifest's
// ExtensionDeps is a non-pointer struct with a custom marshaller, so
// `omitempty` cannot drop it: a builder-authored manifest round-trips through
// JSON inside Build and comes back with an initialized empty map, which
// encodes as `"extensionDependencies": {}`, while a committed file that never
// mentions the key encodes as `null`. NormalizeManifest initializes the map on
// both sides, so canonical form settles the difference and the committed file
// does not have to carry an empty key nobody wrote on purpose.
func TestCommittedManifestIsTheAuthoredOne(t *testing.T) {
	authored, err := json.Marshal(authoredManifest(t))
	if err != nil {
		t.Fatalf("encode the authored manifest: %v", err)
	}
	committed, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}

	got := canonical(t, canonicalDocument(t, committed))
	want := canonical(t, canonicalDocument(t, authored))
	if got != want {
		t.Errorf("%s is not the document the SDK builder authors.\n committed:\n%s\n authored:\n%s",
			manifestPath, got, want)
	}
}

// TestHarnessRejectsAHandEditedManifest keeps the test above from being
// vacuous: a comparison that silently passed on everything would look
// identical to a passing one. Mutating the committed bytes in a way no
// authoring program would produce must fail the same comparison.
func TestHarnessRejectsAHandEditedManifest(t *testing.T) {
	committed, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}
	edited := strings.Replace(string(committed), `"timeoutMs": 60000`, `"timeoutMs": 60001`, 1)
	if edited == string(committed) {
		t.Fatal("the mutation did not apply; this harness is no longer checking anything")
	}

	authored, err := json.Marshal(authoredManifest(t))
	if err != nil {
		t.Fatalf("encode the authored manifest: %v", err)
	}
	if canonical(t, canonicalDocument(t, []byte(edited))) == canonical(t, canonicalDocument(t, authored)) {
		t.Fatal("a hand-edited manifest still matched the authored one; the comparison is not comparing")
	}
}

// TestExtensionManifestPassesFullValidation is the `putnami extensions
// validate` gate as a unit test: the real manifest must produce ZERO
// diagnostics under the comprehensive protocol entry point, which includes the
// v3 task-contract harness (exactness, one owner per output, honest effects).
func TestExtensionManifestPassesFullValidation(t *testing.T) {
	m := committedManifest(t)
	if diags := proto.FullValidateManifest(m); len(diags) > 0 {
		t.Fatalf("manifest is not conformant:\n  %s", formatDiagnostics(diags))
	}
}

// TestScaffoldStampsItsContractExplicitly pins a decision that is invisible in
// the JSON.
//
// Build earns the cliContract stamp only for a manifest that declares a
// contract surface — commands, command groups or providers
// (proto.DeclaresContractSurface) — because the packager never stamps a
// hook-only manifest and requiring a stamp from one would reject every
// framework package. This manifest DOES declare a command, so the stamp is
// earned rather than asserted, and it must be present: since contract 3 an
// unstamped manifest that declares a surface does not load at all
// (proto.LoadManifest), which is the silent "extension skipped" this project's
// discovery check exists to prevent.
func TestScaffoldStampsItsContractExplicitly(t *testing.T) {
	m := committedManifest(t)
	if !proto.DeclaresContractSurface(m) {
		t.Fatal("the manifest declares no command, command group or provider; proto.ValidateManifest requires at least one and LoadManifest would treat it as hook-only")
	}
	if m.CLIContract != proto.RequiredCLIContract(m) {
		t.Fatalf("cliContract = %d, want %d; a manifest stamped below its vocabulary is rejected by LoadManifest and the extension disappears from discovery",
			m.CLIContract, proto.RequiredCLIContract(m))
	}
	// features-validate compares evidence source bindings, which record each
	// bound file's executable bit, and keys on `git:**`. A CLI below the
	// contract that keys the bit would replay its verdict across a chmod, so
	// the stamp must make that CLI refuse the extension. A later additive
	// contract the manifest's vocabulary requires keeps that refusal.
	if m.CLIContract < protocolcli.GitInputModeContract {
		t.Fatalf("cliContract = %d, want at least %d, the contract whose `git:` key holds the executable bit",
			m.CLIContract, protocolcli.GitInputModeContract)
	}
}

// TestRuntimeIsPreparedFromItsOwnSources pins the runtime declaration, and one
// entry of it in particular.
//
// The artifact digest is taken over `inputs`, so an input the build reads but
// does not declare is a stale binary served after every edit to it. bin/prepare
// is that input: it is the build script, and a change to it changes the
// artifact. cmd/** and internal/** cover the sources — internal/** matches
// nothing yet and is declared anyway, so the engine move
// invalidates the prepared runtime instead of arriving under an unchanged
// digest.
func TestRuntimeIsPreparedFromItsOwnSources(t *testing.T) {
	m := committedManifest(t)
	if !m.DeclaresRuntime() {
		t.Fatal("the manifest declares no runtime; every task of this extension names {extensionRuntime}")
	}
	if got, want := m.Runtime.Executable, "compiled/putnami-sdd"; got != want {
		t.Errorf("runtime executable = %q, want %q", got, want)
	}
	if !m.Runtime.RequiresPreparation() {
		t.Fatal("the runtime declares no prepare step; a local extension has no shipped binary to run")
	}
	wantInputs := []string{"bin/prepare", "cmd/**", "go.mod", "go.sum", "internal/**"}
	if got := append([]string(nil), m.Runtime.Prepare.Inputs...); !reflect.DeepEqual(got, wantInputs) {
		t.Errorf("prepare inputs = %v, want %v", got, wantInputs)
	}
	if got, want := m.Runtime.Prepare.Toolchains, []string{"runtimeCompiler"}; !reflect.DeepEqual(got, want) {
		t.Errorf("prepare toolchains = %v, want %v", got, want)
	}
	compiler, ok := m.Runtime.Toolchains["runtimeCompiler"]
	if !ok {
		t.Fatal("runtimeCompiler is not declared; prepare cannot resolve the locked Go compiler")
	}
	if compiler.Lock != "go" {
		t.Errorf("runtimeCompiler lock = %q, want go", compiler.Lock)
	}
	if !compiler.PrependPath {
		t.Error("runtimeCompiler does not prepend its resolved executable to PATH")
	}
}

// TestValidationCommandsCarryTheActivationsD1Settles pins the shape of the two
// job commands, because it is the reason there are two of them.
//
// `validate` is project-scoped and activates on the artifacts it validates, so
// a project that authors neither is pruned at plan time instead of running a
// task that would skip. `validate-workspace` is workspace-once because its
// subject is the workspace graph. One command cannot carry both activations,
// which is what makes the split a contract and not a preference.
func TestValidationCommandsCarryTheActivationsD1Settles(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "opt-in-activation", "validation-commands-carry-the-settled-activations")
	m := committedManifest(t)

	project, found := m.Commands["validate"]
	if !found {
		t.Fatal("the manifest declares no `validate` command")
	}
	if project.Activation != "" {
		t.Errorf("validate activation = %q, want the default project scope", project.Activation)
	}
	if want := []string{"putnami.features.json", "features/*.json", "specs/*.json", "decisions.json", "decisions/*.json"}; !reflect.DeepEqual(project.ActivationFiles, want) {
		t.Errorf("validate activationFiles = %v, want %v", project.ActivationFiles, want)
	}
	// The features of every project are a step of validate-workspace, keyed
	// on the whole candidate cut once; the per-project command keeps the specs
	// and the project's own decisions, two independent steps.
	if len(project.Run) != 2 ||
		project.Run[0].Task != "specs-validate" ||
		project.Run[1].Task != "project-decisions-validate" ||
		project.Run[0].Activation == nil || !reflect.DeepEqual(project.Run[0].Activation.Files, []string{"putnami.features.json", "features/*.json", "specs/*.json"}) ||
		project.Run[1].Activation == nil || !reflect.DeepEqual(project.Run[1].Activation.Files, []string{"decisions.json", "decisions/*.json"}) ||
		len(project.Run[0].DependsOn) != 0 ||
		len(project.Run[1].DependsOn) != 0 {
		t.Errorf("validate pipeline = %+v, want specs-validate and project-decisions-validate", project.Run)
	}

	workspace, found := m.Commands["validate-workspace"]
	if !found {
		t.Fatal("the manifest declares no `validate-workspace` command")
	}
	if workspace.Activation != "workspace-once" {
		t.Errorf("validate-workspace activation = %q, want workspace-once", workspace.Activation)
	}
	// The thirteen workspace-wide steps are independent — none reads another's
	// answer — so no dependsOn orders them.
	if len(workspace.Run) != 13 ||
		workspace.Run[0].Task != "architecture-validate" ||
		workspace.Run[1].Task != "specs-ratchet-validate" ||
		workspace.Run[2].Task != "decisions-validate" ||
		workspace.Run[3].Task != "recipes-validate" ||
		workspace.Run[4].Task != "codeowners-sync" ||
		workspace.Run[5].Task != "docs-links-validate" ||
		workspace.Run[6].Task != "breaking-marker-validate" ||
		workspace.Run[7].Task != "agent-attribution-validate" ||
		workspace.Run[8].Task != "feature-coverage-validate" ||
		workspace.Run[9].Task != "feature-coverage-ratchet-validate" ||
		workspace.Run[10].Task != "verdict-policy-validate" ||
		workspace.Run[11].Task != "version-pins-validate" ||
		workspace.Run[12].Task != "features-validate" ||
		len(workspace.Run[1].DependsOn) != 0 ||
		len(workspace.Run[2].DependsOn) != 0 ||
		len(workspace.Run[3].DependsOn) != 0 ||
		len(workspace.Run[4].DependsOn) != 0 ||
		len(workspace.Run[5].DependsOn) != 0 ||
		len(workspace.Run[6].DependsOn) != 0 ||
		len(workspace.Run[7].DependsOn) != 0 ||
		len(workspace.Run[8].DependsOn) != 0 ||
		len(workspace.Run[9].DependsOn) != 0 ||
		len(workspace.Run[10].DependsOn) != 0 ||
		len(workspace.Run[11].DependsOn) != 0 ||
		len(workspace.Run[12].DependsOn) != 0 {
		t.Errorf("validate-workspace pipeline = %+v, want the architecture step, the specs ratchet, the decision gate, the recipe gate, the CODEOWNERS step, the documentation link gate, the breaking-marker step, the agent-attribution step, the feature-coverage gate, its ratchet, the verdict policy gate, the version pin gate and the features step", workspace.Run)
	}
	// Both are user-facing: they are what `putnami validate` and the CI gate
	// run. The internal self-check is the only hidden command here.
	for _, name := range []string{"validate", "validate-workspace"} {
		if visibility := m.Commands[name].Visibility; visibility != "" {
			t.Errorf("command %q has visibility %q; a gate command a user runs is not internal", name, visibility)
		}
	}
	if m.Commands["sdd-selfcheck"].Visibility != "internal" {
		t.Error("the self-check is a diagnostic, not a surface; it must stay internal")
	}
}

// TestCachePolicyMatchesTheDeclaredReadSet is D8 as an assertion, per task.
//
// The rule it enforces is one sentence: a task may be cacheable only when its
// declared inputs COVER what it reads — which is not the same as what it
// REPORTS ON. specs-validate reports on one project and resolves against every
// authored manifest and spec in the workspace, so it declares both.
// architecture-validate reads the workspace's ARC declarations, capability
// evidence, and adoption policy, which is exactly what it declares. The four
// workspace steps whose read set no narrow pattern names (codeowners, docs
// links, feature coverage and features) read the repository's Git candidate
// cut and declare `git:**`, which holds it. The two decision steps read what
// their registries' globs name, and the recipe step what its indexes name,
// which their input selectors list. features-validate
// reads evidence source bindings through that cut: a binding records each
// bound file's executable bit, which a `git:` key holds, and a submodule
// commit, over which a `git:` key refuses to exist.
//
// It asserts the SCOPE of each port rather than its file list: the lists are
// held byte-for-byte by TestCommittedManifestIsTheAuthoredOne against the
// authoring above, while a port that stayed spelled the same and moved between
// project and workspace scope is a key change nothing else would catch.
func TestCachePolicyMatchesTheDeclaredReadSet(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "declared-inputs-cover-the-read-set", "the-cache-policy-matches-the-declared-read-set")
	spectest.Proves(t, "tooling/specification-driven-development", "architecture-adoption-policy", "architecture-policy-is-part-of-cache-key")
	m := committedManifest(t)

	// features-validate reads the workspace's Git candidate cut: manifests,
	// evidence, capability manifests and every file a source binding hashes,
	// the executable bit included, which `git:**` holds.
	// The project port keeps the project side, the workspace root, off ignored
	// build output. Its cache keeps the evidence fragment file it declares, so
	// it is enabled without noOutput.
	features := m.Tasks["features-validate"]
	if !features.Cache.IsEnabled() || features.Cache.NoOutput {
		t.Errorf("task \"features-validate\" cache = %+v, want enabled without noOutput: its key holds the candidate cut it reads, and its entry the fragments it writes", features.Cache)
	}
	wantFeatures := map[string]proto.TaskInputPort{
		"repository":              {From: "workspace", Files: []string{"git:**"}},
		"manifest":                {From: "project", Files: []string{"putnami.features.json", "features/*.json"}},
		"workspaceCandidateFiles": {From: "runtime"},
	}
	if !reflect.DeepEqual(features.Inputs, wantFeatures) {
		t.Errorf("task \"features-validate\" inputs = %+v, want %+v", features.Inputs, wantFeatures)
	}

	// The workspace steps whose read set no narrow pattern names. Each reads
	// the repository's Git candidate cut, and `git:**` holds exactly that cut.
	// The port is project-scoped because a workspace-once task's project is
	// rooted at the workspace root, and a project side left empty would key on
	// every file under the root, ignored build output included.
	// The decision steps' read set is named by the registries' globs: a
	// selector lists every file a glob matches, and the listing of the
	// candidate cut keys which of them are candidates.
	for _, name := range []string{"decisions-validate", "project-decisions-validate"} {
		task := m.Tasks[name]
		if !task.Cache.IsEnabled() || !task.Cache.NoOutput {
			t.Errorf("task %q cache = %+v, want enabled with noOutput: its key holds what its selector lists", name, task.Cache)
		}
		selector := "decisions:workspace"
		if name == "project-decisions-validate" {
			selector = "decisions:project"
		}
		want := map[string]proto.TaskInputPort{
			"decisions":      {From: "project", Files: []string{selector}, NestedProjects: selector == "decisions:project"},
			"candidateFiles": {From: "runtime"},
			"membership":     {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
		}
		if !reflect.DeepEqual(task.Inputs, want) {
			t.Errorf("task %q inputs = %+v, want %+v", name, task.Inputs, want)
		}
		// A project port that names the selector names no `git:` pattern: the
		// CLI joins every project port into one selection, which fails
		// outside a Git work tree when it mixes the two.
		for port, input := range task.Inputs {
			if input.From != "project" {
				continue
			}
			for _, pattern := range input.Files {
				if _, isGit := wsproto.GitFilePattern(pattern); isGit {
					t.Errorf("task %q project port %q names %q beside the decisions selector", name, port, pattern)
				}
			}
		}
	}
	if want := []string{"decisions:project", "decisions:workspace", "docs:workspace", "owners:workspace", "recipes:workspace", "specs:workspace"}; m.Runtime == nil || !reflect.DeepEqual(m.Runtime.InputSelectors, want) {
		t.Errorf("runtime input selectors = %+v, want %v", m.Runtime, want)
	}

	// The recipe step reads the indexes, the files they show inline and the
	// package.json files that may publish a referenced AI.md, which its
	// selector lists; the listing of the cut keys which paths are candidates,
	// and the membership port which directories are projects.
	recipes := m.Tasks["recipes-validate"]
	if !recipes.Cache.IsEnabled() || !recipes.Cache.NoOutput {
		t.Errorf("task \"recipes-validate\" cache = %+v, want enabled with noOutput: its key holds what its selector lists", recipes.Cache)
	}
	if want := recipeInputs(); !reflect.DeepEqual(recipes.Inputs, want) {
		t.Errorf("task \"recipes-validate\" inputs = %+v, want %+v", recipes.Inputs, want)
	}

	// The link step reads the documents and the files an anchor names, which
	// its selector lists; the listing of the cut keys whether every other
	// target exists.
	if docs := m.Tasks["docs-links-validate"]; !reflect.DeepEqual(docs.Inputs, docsInputs()) {
		t.Errorf("task \"docs-links-validate\" inputs = %+v, want %+v", docs.Inputs, docsInputs())
	}

	// The coverage step reads every manifest and spec, which its selector
	// lists, and each project's config, which the membership holds; the
	// CODEOWNERS step the files its git: patterns name. Neither keys the
	// whole cut.
	if coverage := m.Tasks["feature-coverage-validate"]; !coverage.Cache.IsEnabled() || !reflect.DeepEqual(coverage.Inputs, featureCoverageInputs()) {
		t.Errorf("task \"feature-coverage-validate\" cache = %+v, inputs = %+v, want enabled with %+v", coverage.Cache, coverage.Inputs, featureCoverageInputs())
	}
	if owners := m.Tasks["codeowners-sync"]; !owners.Cache.IsEnabled() || !reflect.DeepEqual(owners.Inputs, codeownersInputs()) {
		t.Errorf("task \"codeowners-sync\" cache = %+v, inputs = %+v, want enabled with %+v", owners.Cache, owners.Inputs, codeownersInputs())
	}

	// port scope -> the reason it cannot move.
	wantScopes := map[string]map[string]string{
		"specs-validate": {
			"manifest": "project",
			"specs":    "project",
			// The identity tier. A feature relation resolves against every
			// authored manifest, so a sibling's manifest changes this verdict; a
			// project-scoped port would not move the key when it does.
			"identity": "workspace",
			// An external spec may live anywhere in the workspace.
			"externalSpecs": "workspace",
			// The support catalog sits at the workspace root.
			"support-catalog": "workspace",
			// The spec length allowance sits at the workspace root.
			"spec-length-allowance": "workspace",
		},
		// Project-rooted patterns here would key a workspace verdict on one
		// project's files. The policy port covers the committed mode that changes
		// whether the same coherent findings block.
		// It reads the project graph its context carries: a `git:` input keys
		// that membership.
		"architecture-validate": {"declarations": "workspace", "evidence": "workspace", "policy": "workspace", "membership": "workspace"},
		// A policy file may sit in any scope or project directory, and the
		// files that place the scopes and the projects belong to no project.
		// The step lists the policy files from the candidate cut its context
		// carries, so its key folds the cut's listing.
		"verdict-policy-validate": {"policies": "workspace", "layout": "workspace", "candidateFiles": "runtime", "membership": "workspace", "root": "project"},
		// The pins sit in files no project owns: the root's configuration
		// and lock, go.work, and the manifests of every directory.
		"version-pins-validate": {"pins": "workspace", "candidateFiles": "runtime", "root": "project"},
	}
	for _, name := range sortedKeys(wantScopes) {
		task := m.Tasks[name]
		if !task.Cache.IsEnabled() {
			t.Errorf("task %q is uncacheable although its inputs cover its read set", name)
		}
		// specs-validate is the one cacheable task whose output the store must
		// capture: its criteria projection arms the spec gate, and a hit that
		// restored the verdict without the artifact would silently disarm it.
		// architecture-validate stays pure data, so it stays noOutput.
		wantNoOutput := name != "specs-validate"
		if task.Cache == nil || task.Cache.NoOutput != wantNoOutput {
			t.Errorf("task %q noOutput = %v, want %v", name, task.Cache != nil && task.Cache.NoOutput, wantNoOutput)
		}
		if got := sortedKeys(task.Inputs); !reflect.DeepEqual(got, sortedKeys(wantScopes[name])) {
			t.Errorf("task %q declares ports %v, want %v", name, got, sortedKeys(wantScopes[name]))
			continue
		}
		for port, want := range wantScopes[name] {
			declared := task.Inputs[port]
			if declared.From != want {
				t.Errorf("task %q port %q reads from %q, want %q", name, port, declared.From, want)
			}
			if len(declared.Files) == 0 && want != "runtime" {
				t.Errorf("task %q port %q declares no files; an empty port keys on nothing", name, port)
			}
		}
	}
}

// TestTheBreakingMarkerStepIsKeyedOnWhatItReads pins the validation task
// cached under a key that holds everything its verdict reads:
// PUTNAMI_PROPOSAL_MESSAGE, which an env port hashes, and the commits since the
// run's impacted baseline, which the CLI reads once per run, keys and hands the
// job context (contract 36). A new commit, another baseline or another message
// runs it again; an unchanged run restores it. The report is pure data, so the
// entry is status-only.
func TestTheBreakingMarkerStepIsKeyedOnWhatItReads(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "squash-keeps-the-breaking-marker", "the-step-is-keyed-on-what-it-reads")
	m := committedManifest(t)

	const name = "breaking-marker-validate"
	task, found := m.Tasks[name]
	if !found {
		t.Fatalf("the manifest declares no %s task", name)
	}
	if task.Cache == nil || !task.Cache.IsEnabled() || !task.Cache.NoOutput {
		t.Errorf("task %q cache = %+v, want enabled and noOutput: its key holds the message and the history it reads", name, task.Cache)
	}
	if strings.Contains(task.Description, "Uncached") {
		t.Errorf("task %q description = %q, want it to say the step is keyed, not uncached", name, task.Description)
	}
	want := map[string]proto.TaskInputPort{
		"PUTNAMI_PROPOSAL_MESSAGE": {From: "env"},
		"changeHistory":            {From: "runtime"},
		"root":                     rootPort,
	}
	if !reflect.DeepEqual(task.Inputs, want) || len(task.Reads) != 0 {
		t.Errorf("task %q inputs = %+v, reads = %+v, want %+v", name, task.Inputs, task.Reads, want)
	}
	if m.CLIContract < protocolcli.KeyedChangeHistoryContract {
		t.Errorf("cliContract = %d, want at least %d, the contract whose readers key the history", m.CLIContract, protocolcli.KeyedChangeHistoryContract)
	}
}

// TestTheAgentAttributionStepIsKeyedByTheMessageAndTheOption pins the
// agent-attribution step cached under a key that holds everything its verdict
// reads. It reads PUTNAMI_PROPOSAL_MESSAGE, which an env port hashes with the
// value the run sees, and options.sdd.agentAttribution, which putnami.workspace.json
// holds and a workspace port keys. It reads no history and no other file, so a
// changed message or option runs it again and an unchanged one is restored. The
// report is pure data, so the entry is status-only.
func TestTheAgentAttributionStepIsKeyedByTheMessageAndTheOption(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "squash-names-no-agent", "a-changed-message-or-option-runs-the-step-again")
	m := committedManifest(t)

	const name = "agent-attribution-validate"
	task, found := m.Tasks[name]
	if !found {
		t.Fatalf("the manifest declares no %s task", name)
	}
	if task.Cache == nil || !task.Cache.IsEnabled() || !task.Cache.NoOutput {
		t.Errorf("task %q cache = %+v, want enabled and noOutput: its key holds the message and the option it reads", name, task.Cache)
	}
	if strings.Contains(task.Description, "Uncached") {
		t.Errorf("task %q description = %q, want it to say the step is keyed, not uncached", name, task.Description)
	}
	want := map[string]proto.TaskInputPort{
		"PUTNAMI_PROPOSAL_MESSAGE": {From: "env"},
		"workspaceConfig":          {From: "workspace", Files: []string{"putnami.workspace.json"}},
		"root":                     rootPort,
	}
	if !reflect.DeepEqual(task.Inputs, want) {
		t.Errorf("task %q inputs = %+v, want %+v", name, task.Inputs, want)
	}
}

// TestTheCoverageRatchetIsKeyedOnWhatItReads pins the feature-coverage
// ratchet cached under a key that holds what its verdict reads: the change
// history since the run's impacted baseline, the workspace config at the merge
// base included, which the CLI keys and hands the job context (contract 36),
// and putnami.workspace.json, which holds the current lists the job context
// carries. The report is pure data, so the entry is status-only.
func TestTheCoverageRatchetIsKeyedOnWhatItReads(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "coverage-debt-only-shrinks", "the-step-is-keyed-on-what-it-reads")
	m := committedManifest(t)

	task, found := m.Tasks["feature-coverage-ratchet-validate"]
	if !found {
		t.Fatal("the manifest declares no feature-coverage-ratchet-validate task")
	}
	if task.Cache == nil || !task.Cache.IsEnabled() || !task.Cache.NoOutput {
		t.Errorf("cache = %+v, want enabled and noOutput: its key holds the history and the lists it reads", task.Cache)
	}
	if strings.Contains(task.Description, "Uncached") {
		t.Errorf("description = %q, want it to say the step is keyed, not uncached", task.Description)
	}
	want := map[string]proto.TaskInputPort{
		"changeHistory":   {From: "runtime"},
		"workspaceConfig": {From: "workspace", Files: []string{"putnami.workspace.json"}},
		"root":            rootPort,
	}
	if !reflect.DeepEqual(task.Inputs, want) || len(task.Reads) != 0 {
		t.Errorf("inputs = %+v, reads = %+v, want the change history and the workspace config", task.Inputs, task.Reads)
	}
	// The coverage gate keeps its key on the candidate cut:
	// TestCachePolicyMatchesTheDeclaredReadSet pins that key.
	if coverage := m.Tasks["feature-coverage-validate"]; !coverage.Cache.IsEnabled() {
		t.Errorf("feature-coverage-validate cache = %+v, want enabled", coverage.Cache)
	}
}

// TestTheVerdictPolicyStepKeysOnTheFileItNames pins the key of
// verdict-policy-validate: each pattern of its policies port names the policy
// file itself, its layout port names the files that place the root, the
// scopes and the projects, and it declares the candidate cut it lists the
// policy files from, which its key folds and its context carries.
func TestTheVerdictPolicyStepKeysOnTheFileItNames(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "verdict-policies-are-checked", "the-key-names-the-policy-file")
	task, found := committedManifest(t).Tasks["verdict-policy-validate"]
	if !found {
		t.Fatal("the manifest declares no verdict-policy-validate task")
	}
	want := map[string]proto.TaskInputPort{
		"candidateFiles": {From: "runtime"},
		"policies":       {From: "workspace", Files: []string{"putnami.verdict-policy.json", "**/putnami.verdict-policy.json", "!**/.gen/**"}},
		"layout":         {From: "workspace", Files: []string{"putnami.workspace.json", "**/putnami.json", "!**/.gen/**"}},
		"membership":     {From: "workspace", Files: []string{"git:putnami.workspace.json"}},
		"root":           rootPort,
	}
	if !reflect.DeepEqual(task.Inputs, want) {
		t.Errorf("inputs = %+v, want %+v", task.Inputs, want)
	}
	if !task.Cache.IsEnabled() || !task.Cache.NoOutput {
		t.Errorf("cache = %+v, want enabled with noOutput: the key holds every file the task reads", task.Cache)
	}
}

// versionPinFiles is the pins port of version-pins-validate: every file that
// holds a pin, named by its own file name, never a glob such as `**/*.json`.
var versionPinFiles = []string{
	"putnami.workspace.json",
	"putnami.lock.json",
	"go.work",
	"package.json",
	"**/package.json",
	"**/go.mod",
	"!**/.gen/**",
}

// TestTheVersionPinStepKeysTheFilesThatHoldPins pins the key of
// version-pins-validate: its pins port names each file that holds a pin, and
// the task keys the extension pins of putnami.workspace.json and
// putnami.lock.json, since they are what it compares.
func TestTheVersionPinStepKeysTheFilesThatHoldPins(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "declared-inputs-cover-the-read-set", "the-cache-policy-matches-the-declared-read-set")
	task, found := committedManifest(t).Tasks["version-pins-validate"]
	if !found {
		t.Fatal("the manifest declares no version-pins-validate task")
	}
	want := map[string]proto.TaskInputPort{
		"root":           rootPort,
		"candidateFiles": {From: "runtime"},
		"pins":           {From: "workspace", Files: versionPinFiles},
	}
	if !reflect.DeepEqual(task.Inputs, want) {
		t.Errorf("inputs = %+v, want %+v", task.Inputs, want)
	}
	if task.ReadsNoExtensionPin() {
		t.Error("version-pins-validate declares extensionPins none, but it compares the extension pins: a moved pin would replay a stale verdict")
	}
	if !task.Cache.IsEnabled() || !task.Cache.NoOutput {
		t.Errorf("cache = %+v, want enabled with noOutput: the key holds every file the task reads", task.Cache)
	}
}

// TestEveryTaskCarriesAV3Declaration pins that the contract is COMPLETE. v3 is
// additive per task, so a task that quietly loses (or never gains) its
// `declares` block keeps v2 inferred capture while the rest of the manifest is
// declared — the mixed state this contract exists to end. The version itself is
// asserted with it, because a manifest whose tasks all lost the block would
// still validate as v2.
func TestEveryTaskCarriesAV3Declaration(t *testing.T) {
	m := committedManifest(t)
	if got := proto.ManifestProtocolVersion(m); got != proto.ProtocolVersionV3 {
		t.Fatalf("manifest protocol version = %d, want %d (v3 task declarations)", got, proto.ProtocolVersionV3)
	}
	for _, name := range sortedKeys(m.Tasks) {
		if m.Tasks[name].Declares == nil {
			t.Errorf("task %q has no v3 declaration; every task in this manifest must state its outputs, effects and source mutation (an empty object states \"none of the three\")", name)
		}
	}
}

// TestNoTaskDeclaresAnEffectOrOwnsAPath pins HONEST EFFECTS and output
// ownership, and it is universal rather than a per-task table: no task in this
// manifest reaches the network, a registry or the cloud, and only one owns a
// declared output path. A task added later has to justify itself here rather
// than be excused by a row someone remembered to add.
//
// Two tasks own one path each, and the exceptions are the justification:
// specs-validate emits the executable-criteria projection (D9), the
// bounded derivation core joins with run observations, and declaring it is
// exactly what makes a cache hit restore it instead of silently disarming the
// spec gate. features-validate states its findings in the required evidence
// fragment file the CLI's verdict reads after the session, from a run or a
// cache hit alike.
//
// Some tasks nevertheless WRITE into the source tree: the authoring
// subcommands (`specs init`, `contracts generate` and the others
// TestTheTwoWritingSubcommandsSaySo pins), and the codeowners-sync step, which
// rewrites .github/CODEOWNERS (TestCodeownersSyncDeclaresItWritesSources).
// That is `mutatesSources`, not an effect. Whether a task is
// CACHEABLE is a third question, and
// TestCachePolicyMatchesTheDeclaredReadSet answers it.
func TestNoTaskDeclaresAnEffectOrOwnsAPath(t *testing.T) {
	m := committedManifest(t)

	for _, name := range sortedKeys(m.Tasks) {
		declares := m.Tasks[name].Declares
		if declares == nil {
			continue // TestEveryTaskCarriesAV3Declaration owns that failure.
		}
		if len(declares.Effects) > 0 {
			t.Errorf("task %q declares effects %v; nothing here reaches the network, a registry, a toolchain cache or the cloud, and an effect would make the cacheable tasks dishonest", name, declares.Effects)
		}
		if name == "specs-validate" {
			output, owns := declares.Outputs["criteria"]
			if len(declares.Outputs) != 1 || !owns {
				t.Errorf("specs-validate must declare exactly the criteria projection, got %v", sortedKeys(declares.Outputs))
				continue
			}
			if output.Kind != "file" || output.Root != proto.OutputRootCommandOutput ||
				output.Path != "spec-criteria.json" || !output.OptionalEmpty {
				t.Errorf("criteria projection declaration = %+v; it must be an optional file at spec-criteria.json under command-output", output)
			}
			continue
		}
		if name == "features-validate" {
			output, owns := declares.Outputs["evidence"]
			if len(declares.Outputs) != 1 || !owns {
				t.Errorf("features-validate must declare exactly the evidence fragment file, got %v", sortedKeys(declares.Outputs))
				continue
			}
			if output.Kind != "file" || output.Root != proto.OutputRootCommandOutput ||
				output.Path != "putnami-evidence.jsonl" || output.OptionalEmpty {
				t.Errorf("evidence fragment declaration = %+v; it must be a required file at putnami-evidence.jsonl under command-output", output)
			}
			continue
		}
		if len(declares.Outputs) > 0 {
			t.Errorf("task %q claims declared output paths %v; only specs-validate and features-validate own a path here, and those exceptions are justified above", name, sortedKeys(declares.Outputs))
		}
	}
	// The self-check is uncacheable because its whole verdict is about the
	// environment of THIS invocation, so a restored answer from another one
	// would be the single thing it must never report. The breaking-marker,
	// agent-attribution and feature-coverage ratchet steps are the other
	// uncached tasks; TestTheProposalMessageStepsAreNeverServedFromCache and
	// TestTheCoverageRatchetIsNeverServedFromCache pin them.
	if m.Tasks["sdd-selfcheck-exec"].Cache.IsEnabled() {
		t.Error("sdd-selfcheck-exec is cacheable; a restored self-check reports another invocation's environment")
	}

	if diags := proto.ValidateOutputOwnership(m); len(diags) > 0 {
		t.Fatalf("declared outputs are not exclusively owned:\n  %s", formatDiagnostics(diags))
	}
}

// canonicalDocument re-reads a manifest through the protocol's own strict parse
// and normalization, then decodes it into a plain document, so two manifests
// are compared in the shape the CLI holds them in.
func canonicalDocument(t *testing.T, data []byte) map[string]any {
	t.Helper()
	parsed, diags := proto.ParseAndValidateManifest(data)
	if diag.HasErrors(diags) {
		t.Fatalf("manifest failed the protocol's strict parse: %s\n%s", formatDiagnostics(diags), data)
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		t.Fatalf("encode normalized manifest: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	return document
}

// canonical re-encodes a decoded document with every key sorted, so a diff
// shows a real difference and never a field-order difference.
func canonical(t *testing.T, document map[string]any) string {
	t.Helper()
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	return string(data)
}

func sortedKeys[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// cacheEnabledNoOutput is the D8 policy a cacheable validation task with a
// pure-data result carries: the store keeps a status-only entry instead of
// capturing a shared output directory that holds sibling steps' files.
//
// The SDK has NoCache() and no positive counterpart, because "cache this" is
// not one decision — enabled, noOutput, determinism and restore mode are
// independent — so the policy is written out here rather than hidden behind a
// helper that would have to guess three of them.
func cacheEnabledNoOutput() *proto.TaskCachePolicy {
	enabled := true
	return &proto.TaskCachePolicy{Enabled: &enabled, NoOutput: true}
}

// cacheEnabled is the policy for a cacheable task whose declared outputs the
// store must capture and restore. specs-validate moved here when it gained the
// criteria projection (D9): noOutput would keep the verdict and drop the
// artifact, and a cache hit that loses the projection silently disarms the
// spec gate.
func cacheEnabled() *proto.TaskCachePolicy {
	enabled := true
	return &proto.TaskCachePolicy{Enabled: &enabled}
}

// TestCodeownersSyncDeclaresItWritesSources pins both halves of the source
// write codeowners-sync performs. Without them the scheduler keeps the digest
// of the CODEOWNERS it just replaced, and a later task in the same run keys on
// bytes that no longer exist.
//
// It also pins what makes caching the writer sound. The CLI replays a source
// writer only when rehashing its project-side key patterns after the run finds
// the bytes unchanged, and it refuses to replay a writer that has none. The
// task therefore keys on a project-scoped `git:**` port, which holds the
// CODEOWNERS file it rewrites: a run that rewrote it is never replayed.
func TestCodeownersSyncDeclaresItWritesSources(t *testing.T) {
	task := committedManifest(t).Tasks["codeowners-sync"]
	if task.Declares == nil || !task.Declares.MutatesSources {
		t.Errorf("codeowners-sync declares %+v, want mutatesSources", task.Declares)
	}
	writes := false
	for _, resource := range task.Writes {
		if resource.ID == proto.ResourceIDSources {
			writes = true
		}
	}
	if !writes {
		t.Errorf("codeowners-sync writes %+v, want the sources resource", task.Writes)
	}
	if !task.Cache.IsEnabled() || !task.Cache.NoOutput {
		t.Errorf("codeowners-sync cache = %+v, want enabled with noOutput", task.Cache)
	}
	port, found := task.Inputs["owners"]
	if !found || port.From != "project" || !slices.Contains(port.Files, "git:.github/CODEOWNERS") {
		t.Errorf("codeowners-sync inputs = %+v, want the project-scoped port owners naming git:.github/CODEOWNERS, "+
			"the patterns the CLI rehashes to prove a run left CODEOWNERS unchanged", task.Inputs)
	}
}

// TestSpecTasksKeyEveryExtensionAReaderReads: a task input cannot depend on a
// manifest's path, so each extension a format's reader sees has a static input
// on the per-project spec task, and the ratchet keys what the specs:workspace
// selector lists, the external specs the manifests name among them.
func TestSpecTasksKeyEveryExtensionAReaderReads(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "external-spec-files-key-the-spec-tasks", "the-spec-tasks-key-every-extension-a-reader-reads")
	data, err := os.ReadFile("putnami.extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Tasks map[string]struct {
			Inputs map[string]struct {
				Files []string `json:"files"`
			} `json:"inputs"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	ratchet := false
	for _, input := range manifest.Tasks["specs-ratchet-validate"].Inputs {
		ratchet = ratchet || slices.Contains(input.Files, "specs:workspace")
	}
	if !ratchet {
		t.Error("specs-ratchet-validate does not key specs:workspace, which lists the external specs the manifests name")
	}
	for _, task := range []string{"specs-validate"} {
		declared := make(map[string]bool)
		for _, input := range manifest.Tasks[task].Inputs {
			for _, file := range input.Files {
				declared[file] = true
			}
		}
		for _, format := range featureproto.SpecFormats() {
			extensions := featureproto.SpecFileExtensions(format)
			if len(extensions) == 0 {
				t.Errorf("format %s lists no extension", format)
			}
			for _, extension := range extensions {
				if !declared["git:**/*"+extension] {
					t.Errorf("%s does not key git:**/*%s, which the %s reader reads", task, extension, format)
				}
			}
		}
	}
}
