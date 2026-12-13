// Package extension provides types and logic for extension manifest parsing,
// pipeline expansion, expression evaluation, and binding resolution.
//
// Manifest types are provided by the extension protocol module;
// resolved types (ExtensionDescription, JobDefinition) are CLI-specific.
package extension

import (
	"reflect"
	"sync"

	proto "go.putnami.dev/protocol/extension"
)

// ManifestFilename is the extension manifest file name, owned by the protocol.
const ManifestFilename = proto.ManifestFilename

// --- Manifest type aliases (re-exported from protocol) ---

// Manifest is the protocol's root of putnami.extension.json.
type Manifest = proto.Manifest

// Dependencies is the protocol's manifest dependency list: names, or a
// name-to-version map.
type Dependencies = proto.Dependencies

// CommandDefinition is the protocol's user-facing command declaration.
type CommandDefinition = proto.CommandDefinition

// SessionPrerequisiteDefinition is the protocol's command planned in the same
// session before the command that declares it.
type SessionPrerequisiteDefinition = proto.SessionPrerequisiteDefinition

// SessionPrerequisiteParamBinding is the protocol's invocation-local parameter
// of a prerequisite command.
type SessionPrerequisiteParamBinding = proto.SessionPrerequisiteParamBinding

// CommandTraits is the protocol's machine-readable orchestration semantics of a
// command.
type CommandTraits = proto.CommandTraits

// ProviderDeclaration is the protocol's entry of the manifest's `providers`
// member.
type ProviderDeclaration = proto.ProviderDeclaration

// ProviderOperation is the protocol's operation a provider declares.
type ProviderOperation = proto.ProviderOperation

// VerbDefinition is the protocol's verb of an extension's verb vocabulary.
type VerbDefinition = proto.VerbDefinition

// Re-exported trait constants from the extension protocol.
const (
	SideEffectsRegistry = proto.SideEffectsRegistry
	SideEffectsCloud    = proto.SideEffectsCloud
)

// Re-exported task input sources. `task` is the typed producer/consumer edge
// the planner enforces (jobs/planner/plan_producers.go); the rest are cache-key
// contributions.
const (
	TaskInputFromProject   = proto.TaskInputFromProject
	TaskInputFromWorkspace = proto.TaskInputFromWorkspace
	TaskInputFromTask      = proto.TaskInputFromTask
	TaskInputFromParams    = proto.TaskInputFromParams
	TaskInputFromEnv       = proto.TaskInputFromEnv
	TaskInputFromRuntime   = proto.TaskInputFromRuntime
	// TaskInputFoldArtifact is the fold of a task port that keys its
	// consumer on the artifact its step binds.
	TaskInputFoldArtifact = proto.TaskInputFoldArtifact
)

// ArtifactBinding is the step binding of an input port that folds an
// artifact.
type ArtifactBinding = proto.ArtifactBinding

// ArtifactOutputError is why an output port names no artifact.
type ArtifactOutputError = proto.ArtifactOutputError

// StepArtifactBindings returns a step's bindings of the ports that fold an
// artifact.
var StepArtifactBindings = proto.StepArtifactBindings

// ArtifactOutputFor returns the declared output an output port names as an
// artifact.
var ArtifactOutputFor = proto.ArtifactOutputFor

// ArtifactExcludes returns the subpaths an output port's artifact leaves out
// of its digest.
var ArtifactExcludes = proto.ArtifactExcludes

// CommandDependency is one entry of a command's dependsOn, read by
// ParseCommandDependency. Every reader of CommandDependsOn parses through it.
type CommandDependency = proto.CommandDependency

// ParseCommandDependency reads `command`, `command~step`, `!command` or
// `^command`.
var ParseCommandDependency = proto.ParseCommandDependency

// CommandGroupDefinition is the protocol's structured command group of an
// extension.
type CommandGroupDefinition = proto.CommandGroupDefinition

// SubcommandDefinition is the protocol's entry of a command group.
type SubcommandDefinition = proto.SubcommandDefinition

// PositionalDefinition is the protocol's positional argument of an extension
// subcommand.
type PositionalDefinition = proto.PositionalDefinition

// PipelineStep is the protocol's node of a command's execution graph.
type PipelineStep = proto.PipelineStep

// StepActivation is the protocol's plan-time condition that decides whether a
// pipeline step is scheduled.
type StepActivation = proto.StepActivation

// TaskDefinition is the protocol's atomic executable unit.
type TaskDefinition = proto.TaskDefinition

// TaskBatchPolicy is the protocol's opt-in of a cacheable per-project task into
// same-key batching.
type TaskBatchPolicy = proto.TaskBatchPolicy

// TaskRegistryCredential is the protocol's registry endpoint whose native
// credential a task's job reads.
type TaskRegistryCredential = proto.TaskRegistryCredential

// TaskInputPort is the protocol's task input source.
type TaskInputPort = proto.TaskInputPort

// TaskOutputPort is the protocol's task output.
type TaskOutputPort = proto.TaskOutputPort

// ResourceRef is the protocol's name of a resource a task reads or writes.
type ResourceRef = proto.ResourceRef

// TaskDeclaration is the protocol's v3 task contract block: a task's declared
// outputs, its effects beyond them and the source-mutation flag, which the CLI
// recognizes while it infers capture for every task.
type TaskDeclaration = proto.TaskDeclaration

// DeclaredOutput is the protocol's exact task output: a file or a subtree at a
// path relative to a named root.
type DeclaredOutput = proto.DeclaredOutput

// OutputRef is the protocol's owner identity of an output: a root plus a path
// or the port that supplies one.
type OutputRef = proto.OutputRef

// TaskCachePolicy is the protocol's caching policy of a task.
type TaskCachePolicy = proto.TaskCachePolicy

// TaskCacheKey is the protocol's declaration of what contributes to a task's
// cache key.
type TaskCacheKey = proto.TaskCacheKey

// TaskOutputArtifact is the protocol's output a task produces.
type TaskOutputArtifact = proto.TaskOutputArtifact

// FlagDefinition is the protocol's CLI flag declared in a manifest.
type FlagDefinition = proto.FlagDefinition

// InputBinding is the protocol's step input wiring: a value, a source, or
// another step's output.
type InputBinding = proto.InputBinding

// OutputBinding is the protocol's mapping of a command output to a step result.
type OutputBinding = proto.OutputBinding

// StepCacheOverride is the protocol's per-step override of task cache behavior.
type StepCacheOverride = proto.StepCacheOverride

// ContractsDefinition is the protocol's set of JSON schemas that validate task
// inputs and outputs.
type ContractsDefinition = proto.ContractsDefinition

// ManifestHooks is the protocol's set of extension lifecycle hooks.
type ManifestHooks = proto.ManifestHooks

// HookDefinition is the protocol's subprocess-based hook.
type HookDefinition = proto.HookDefinition

// HookCacheConfig is the protocol's incremental build cache of a hook.
type HookCacheConfig = proto.HookCacheConfig

// RuntimeDefinition is the protocol's `runtime` section: the extension's own
// executable and how to obtain it.
type RuntimeDefinition = proto.RuntimeDefinition

// RuntimeEntry is the protocol's further executable of a runtime.
type RuntimeEntry = proto.RuntimeEntry

// RuntimePrepare is the protocol's workspace-independent build of an extension
// runtime.
type RuntimePrepare = proto.RuntimePrepare

// WorkspaceAdapter is the manifest's `workspace` section: the markers that make
// a directory a project this extension owns, the metadata inputs whose content
// decides its probe answer, the directories its scan skips, and the task that
// performs its own workspace mutations.
type WorkspaceAdapter = proto.WorkspaceAdapter

// Resource scope values for ResourceRef.Scope.
const (
	ResourceScopeProject   = proto.ResourceScopeProject
	ResourceScopeWorkspace = proto.ResourceScopeWorkspace
)

// Declared-output kinds and roots, and the source-tree resource id a v3 task
// pairs with its mutatesSources flag.
const (
	OutputKindFile          = proto.OutputKindFile
	OutputKindDirectory     = proto.OutputKindDirectory
	OutputRootProject       = proto.OutputRootProject
	OutputRootWorkspace     = proto.OutputRootWorkspace
	OutputRootCommandOutput = proto.OutputRootCommandOutput
	ResourceIDSources       = proto.ResourceIDSources
	ResourceIDSourceFixes   = proto.ResourceIDSourceFixes
)

// Declared-output drift policies and the diagnostic code the engine reports a
// difference under.
const (
	OutputDriftWarn           = proto.OutputDriftWarn
	OutputDriftFail           = proto.OutputDriftFail
	OutputDriftDiagnosticCode = proto.OutputDriftDiagnosticCode
)

// The command kinds the spec gate, the task-scope narrowing and the session
// report read from a job's resolved traits.
const (
	CommandKindVerification = proto.CommandKindVerification
	CommandKindCriteria     = proto.CommandKindCriteria
)

// The workload lifecycles the watch promotion, the composition, the exit-code
// forwarding and the portable refusals read from a job's resolved traits.
const (
	WorkloadServe = proto.WorkloadServe
	WorkloadOnce  = proto.WorkloadOnce
)

// The closed task-effect vocabulary, so the planner names the same effects a
// manifest declares.
const (
	EffectWorkspaceFiles = proto.EffectWorkspaceFiles
	EffectToolchainCache = proto.EffectToolchainCache
	EffectNetwork        = proto.EffectNetwork
	EffectRegistry       = proto.EffectRegistry
	EffectCloud          = proto.EffectCloud
	EffectProcess        = proto.EffectProcess
)

// IsExternalTaskEffect reports whether an effect makes a task unreplayable from
// cache: restoring a stored result would skip it entirely.
var IsExternalTaskEffect = proto.IsExternalTaskEffect

// NormalizeOutputPath returns the canonical form of a declared output path, or
// an error explaining why the path cannot own a region of the tree.
var NormalizeOutputPath = proto.NormalizeOutputPath

// DeriveTaskCacheKey builds a TaskCacheKey from task input ports.
var DeriveTaskCacheKey = proto.DeriveTaskCacheKey

// ManifestProtocolVersion reports which task-contract version a loaded manifest
// exercises (v3 when any task carries a `declares` block, v2 otherwise).
var ManifestProtocolVersion = proto.ManifestProtocolVersion

// OutputsOverlap reports whether two declared outputs claim the same
// filesystem region — the "one owner per output" predicate. Callers that have
// resolved each root to an absolute directory get the exact cross-root answer.
var OutputsOverlap = proto.OutputsOverlap

// OverlapCandidates returns the pairs of refs OutputsOverlap may report, in
// the order a pairwise scan visits them, at a cost proportional to the refs.
var OverlapCandidates = proto.OverlapCandidates

// DecidableExcludes returns the subpaths a directory output cedes that an
// ownership comparison may honor: normalized, strictly inside the output's own
// path, and sorted. Undecidable entries are dropped, so a defective declaration
// never buys an ownership exemption.
var DecidableExcludes = proto.DecidableExcludes

// DecidablePreserves returns the output-relative subpaths a directory output
// leaves to the workspace: normalized and sorted. Undecidable entries are
// dropped, so the bytes stay captured.
var DecidablePreserves = proto.DecidablePreserves

// LiesWithin reports whether a canonical root-relative path equals a pathFrom
// output's within bound or lies under it.
var LiesWithin = proto.LiesWithin

// --- Resolved types (CLI-specific, used by the planner) ---

// ExtensionDescription is the resolved, in-memory representation of an extension.
type ExtensionDescription struct {
	Name    string
	Version string
	Path    string // absolute filesystem path
	RelPath string // workspace-relative path (e.g., "typescript/extension")

	// LocalSource identifies a mutable development source discovered from a
	// workspace project/ref or an explicit filesystem path. Package and
	// lock-pinned installed extensions leave it false: their cache identity is
	// the content digest of their installed tree, without version metadata.
	LocalSource bool

	// PinnedOver is the workspace-relative path of the project whose manifest
	// of the same name this pinned build replaces, or "" when it replaces none.
	// Impact selection keeps that project the extension's source for the
	// projects that name its path.
	PinnedOver string

	Commands          map[string]string                 // commandName → description
	CommandVisibility map[string]string                 // commandName → "public" or "internal"; empty means public
	CommandGroups     map[string]CommandGroupDefinition // groupName → group definition (for "putnami <group> <subcommand>")
	Jobs              map[string]*JobDefinition         // jobName → definition
	ExtDeps           Dependencies
	Hooks             *ManifestHooks
	AutoServe         bool
	Tasks             map[string]TaskDefinition
	// taskDigests holds, by task name, the contract digest of each task a
	// plan expanded (taskContractDigest). Resolve sets it: the tasks of a
	// resolved description do not change.
	taskDigests *sync.Map
	Contracts   *ContractsDefinition
	Providers   map[string]ProviderDeclaration
	Runtime     *RuntimeDefinition
	// Workspace is the extension's workspace adapter, when it declares one. Nil
	// means the extension contributes nothing to project discovery and is never
	// probed — which is what keeps the probe's cost proportional to the number
	// of extensions that actually own project metadata.
	Workspace *WorkspaceAdapter
	// RuntimeExecutable is populated by the engine's extension-runtime
	// synchronization phase. Job execution only consumes this resolved path; it
	// never prepares or validates a runtime lazily under a task timeout.
	RuntimeExecutable string
	// RuntimeDigest is the content identity computed by synchronization for a
	// mutable local runtime. Cache keys consume this same identity instead of
	// maintaining a second direct-exec hash lifecycle in the planner.
	RuntimeDigest string
	// RuntimeToolchains are resolved before cache-key computation and job
	// execution. The map is keyed by the runtime declaration's local alias.
	RuntimeToolchains map[string]RuntimeToolchainResolution
	// Ecosystems are the ecosystem profiles this extension owns, and Uses the
	// ids it publishes to without owning. Together they are where the CLI
	// learns which ecosystems exist: it names none of them itself, so adding a
	// language is a manifest and a publish job rather than a CLI change.
	Ecosystems []proto.EcosystemProfile
	Uses       []string
	// Verbs is the verb vocabulary the extension declares, in its declared
	// order. MergeVocabulary merges the vocabularies of the loaded extensions.
	Verbs []VerbDefinition
	// Environment is the catalogue of what the extension's tools read from
	// the process environment and from machine files, nil when it declares
	// none.
	Environment *proto.EnvironmentCatalogue
}

// RuntimeToolchainResolution is the provider-neutral result of one exact
// workspace-lock resolution. Host paths affect the child environment while
// Identity remains portable. Identity and Settings, the answer of the
// toolchain's declared settings command, are the values folded into cache
// keys; only Identity enters the prepared runtime's digest.
//
// Executable is the symlink-resolved absolute path that answered the probe. It
// is what lets a child environment be built minimally: the CLI knows both the
// directory to put first on PATH and the exact executable name no other
// directory on that PATH may still offer.
type RuntimeToolchainResolution struct {
	Available   bool
	Executable  string
	Environment map[string]string
	Identity    string
	// Settings is the digest of the answer of the toolchain's declared
	// settings command, run once per run with the environment its jobs
	// receive, or of the failure that command met. It keys the tasks that use
	// the toolchain and never enters Identity. Empty when the toolchain
	// declares no settings or is unavailable.
	Settings string
}

// JobDefinition is the resolved definition of a schedulable job.
type JobDefinition struct {
	ExtensionName string
	ExtensionPath string // workspace-relative path of the extension project, or of the project a pinned build replaces (e.g., "typescript/extension")
	Name          string // display name (e.g., build or build~transpile)
	InternalName  string // scheduler/DAG name when namespacing is required
	CommandName   string // base command name for expanded/namespaced jobs
	StepID        string // pipeline step id for expanded steps
	Visibility    string // "public" or "internal"; empty means public for older manifests
	Kind          string
	Command       string
	Args          []string
	Cwd           string
	Env           map[string]string
	Toolchains    []string
	// RuntimeEntry is the runtime entry the task runs (manifest
	// runtimeEntry): {extensionRuntime} expands to that entry's executable.
	// Empty runs the runtime's main executable.
	RuntimeEntry     string
	TimeoutMs        int
	DependsOn        []string
	CommandDependsOn []string // command-level deps (e.g., ["build"] and ["build~describe"] same-project, ["!build"] session barrier, ["^client-generate"] dependency closure)
	// SessionPrerequisites are dependent-command-owned, same-session command
	// invocations with optional selection, policy, gates, and local params.
	SessionPrerequisites []SessionPrerequisiteDefinition
	// AlsoRuns widens a request for this command to also plan the named
	// companion commands, each with its own activation (request-level
	// expansion, unlike CommandDependsOn and SessionPrerequisites which hang
	// off planned jobs).
	AlsoRuns     []string
	Defaults     map[string]string
	FilePatterns []string
	Writes       []ResourceRef // resources written; conflicting accesses are serialized
	Reads        []ResourceRef // resources read; serialized against conflicting writers
	// Resources are the task's named budget claims (manifest `resources`): units
	// of a scarce shared resource one execution holds while it runs. They gate
	// ADMISSION against the run's `--resource <name>=<units>` budgets and never
	// serialize anything, which is what separates them from Writes/Reads above.
	Resources map[string]int
	// NativeRegistryCredential is the task's manifest member: the registry
	// endpoint whose native credential the engine materializes before the job
	// starts. Nil declares none.
	NativeRegistryCredential *TaskRegistryCredential
	Cache                    bool
	Priority                 int
	Quiet                    bool
	ActivationFiles          []string
	Activation               string
	Channel                  string
	Flags                    map[string]FlagDefinition
	PipelineSteps            []PipelineStep
	PipelineOutputs          map[string]OutputBinding
	TaskCachePolicy          *TaskCachePolicy
	Batchable                *TaskBatchPolicy
	Traits                   CommandTraits // resolved orchestration traits (verb defaults or manifest override)
	Heavy                    *bool         // per-step heavy override from the pipeline step
	CPUWeight                *float64      // per-step relative CPU-demand multiplier
	// NoCommandLayerInputs is set for a pipeline step that declares
	// commandLayerInputs false: the project's command option layers give it no
	// filePatterns and no envInputs.
	NoCommandLayerInputs bool
	// TraitsDeclared is set when the manifest declared the command's traits.
	// ApplyVocabularyTraits leaves such a job alone.
	TraitsDeclared bool
	// BoundParams are literal `with: {value: ...}` bindings and resolved
	// `with: {from: context, ...}` bindings materialized for this expanded
	// pipeline step. They are task-local inputs, not command defaults:
	// execution overlays them after every shared command/config layer so one
	// step's binding cannot leak to, or be overridden by, a sibling.
	BoundParams map[string]any
	// ContractDigest is the canonical task-contract digest
	// (proto.TaskContractDigest) of the manifest task this job executes,
	// stamped at discovery and folded into cache key v5. Empty when the job has no manifest task.
	ContractDigest string
}

// taskContractDigest is proto.TaskContractDigest(task) for the task the
// description names name, computed once per resolved description: every
// project that expands the task digests the same contract.
func (d *ExtensionDescription) taskContractDigest(name string, task TaskDefinition) string {
	if d == nil || d.taskDigests == nil {
		return proto.TaskContractDigest(task)
	}
	// The digest is kept for the task map Resolve set: a copy of the
	// description that holds another map digests its own tasks.
	key := keptTaskDigest{tasks: reflect.ValueOf(d.Tasks).Pointer(), name: name}
	if kept, ok := d.taskDigests.Load(key); ok {
		if digest, ok := kept.(string); ok {
			return digest
		}
	}
	digest := proto.TaskContractDigest(task)
	d.taskDigests.Store(key, digest)
	return digest
}

type keptTaskDigest struct {
	tasks uintptr
	name  string
}
