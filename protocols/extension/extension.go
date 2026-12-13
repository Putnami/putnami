// Package extension provides types and loading logic for putnami extension
// manifests (putnami.extension.json).
package extension

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
)

// ManifestFilename is the name of the extension manifest file.
const ManifestFilename = "putnami.extension.json"

// Extension-manifest protocol versions. The manifest carries no on-the-wire
// version field — the strict parser accepts a single shape and rejects unknown
// fields — so these constants are the single anchor a bump has to move.
// Manifest.Version is the extension's own semver, not the protocol version.
// ProtocolVersion is pinned by conformance_test.go so any bump is intentional;
// bumping requires a migration story.
const (
	// ProtocolVersionV2 is the inferred-output contract: a task's filesystem
	// footprint is discovered by capturing a directory and subtracting a
	// baseline, and source mutation is a cache-private result marker.
	ProtocolVersionV2 = 2
	// ProtocolVersionV3 adds the task contract — declared outputs, effects, and
	// the source-mutation flag (see task_contract.go) — plus the runtime and
	// workspace lifecycle declarations. It is ADDITIVE: a manifest without
	// this vocabulary behaves exactly as v2 did, and tasks may still migrate
	// their declarations one at a time.
	// ManifestProtocolVersion reports which one a parsed manifest exercises.
	ProtocolVersionV3 = 3
	// ProtocolVersion is the version this package implements.
	ProtocolVersion = ProtocolVersionV3
)

// Manifest is the root of putnami.extension.json.
type Manifest struct {
	Schema  string `json:"$schema,omitempty"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	// CLIContract is the CLI ↔ extension contract version this manifest was
	// validated against: RequiredCLIContract at package time, the lowest
	// contract whose vocabulary covers the manifest. It is EARNED, not
	// claimed: the package/publish job validates the staged manifest strictly
	// and stamps the field on success. Absent (0) means the pre-registry world,
	// which since contract 3 no longer loads unless the manifest declares no
	// contract surface at all (DeclaresContractSurface). See LoadManifest for
	// the enforce/reject negotiation.
	CLIContract      int               `json:"cliContract,omitempty"`
	ExtensionDeps    Dependencies      `json:"extensionDependencies,omitempty"`
	WorkspaceDevDeps map[string]string `json:"workspaceDevDependencies,omitempty"`
	AutoServe        *bool             `json:"autoServe,omitempty"`
	// Runtime declares the extension's OWN executable and, optionally, how to
	// build it from source. It is the first of the three lifecycle primitives
	// (see runtime.go): the CLI stops classifying extensions by name and asks
	// the manifest instead. Nil means the extension has no prepared runtime and
	// its tasks keep naming their commands explicitly.
	Runtime *RuntimeDefinition `json:"runtime,omitempty"`
	// Workspace declares the workspace adapter: which paths mark a project this
	// extension owns, which files are its metadata inputs, what to skip, and the
	// task that synchronizes native manifests. It is the second lifecycle
	// primitive (see workspace.go). Nil means the extension contributes nothing
	// to project discovery.
	Workspace     *WorkspaceAdapter                 `json:"workspace,omitempty"`
	Hooks         *ManifestHooks                    `json:"hooks,omitempty"`
	Contracts     *ContractsDefinition              `json:"contracts,omitempty"`
	Commands      map[string]CommandDefinition      `json:"commands,omitempty"`
	CommandGroups map[string]CommandGroupDefinition `json:"commandGroups,omitempty"`
	Tasks         map[string]TaskDefinition         `json:"tasks,omitempty"`
	// Providers declares the collaboration providers this extension
	// implements, keyed by contract (see providers.go). Each operation runs in
	// an extension-owned subprocess, so the CLI never imports extension code
	// or takes ownership of extension auth/network behavior. Declaring it
	// requires cliContract ProviderContract.
	Providers map[string]ProviderDeclaration `json:"providers,omitempty"`
	// AgentContent declares the agent instructions this extension ships under
	// its own version: skills, worker profiles, references and helpers with
	// their host adapters (see agent_content.go). Nil means the extension
	// contributes no agent content. Declaring it requires cliContract
	// AgentContentContract, and a workspace receives the content only when it
	// opts in.
	AgentContent *AgentContentContribution `json:"agentContent,omitempty"`
	// HostHooks declares the hooks this extension asks the agent hosts to run
	// (see host_hooks.go). Nil means the extension declares none. Declaring it
	// requires cliContract HostHooksContract, and the CLI writes the hooks only
	// for a workspace that opts into the extension's agent content and binds
	// the collaboration contract the hooks require.
	HostHooks *HostHooksDeclaration `json:"hostHooks,omitempty"`
	// Verbs is the verb vocabulary this extension declares, in display order:
	// each verb's description, aliases, default traits and related commands
	// (see verb_vocabulary.go). Nil means the extension declares none.
	// Declaring it requires cliContract VerbVocabularyContract.
	Verbs []VerbDefinition `json:"verbs,omitempty"`
	// Ecosystems lists the ecosystem profiles this extension owns.
	Ecosystems []EcosystemProfile `json:"ecosystems,omitempty"`
	// Uses lists ecosystem ids another extension owns and this extension publishes to.
	Uses []string `json:"uses,omitempty"`
	// Environment is the catalogue of what the extension's tools read from the
	// process environment and from machine files (environment.go). Nil means
	// the extension declares none. Declaring it requires cliContract
	// EnvironmentContract.
	Environment *EnvironmentCatalogue `json:"environment,omitempty"`
	// OptionNamespaces lists the BARE `options.<name>` blocks of a project
	// config this extension reads for itself — `sdd`, `agent-artifact` — as
	// opposed to the two spellings the CLI already attributes to an extension
	// (`options.<name>` where name is this manifest's name, and the workspace
	// path reference a project declares it by).
	//
	// It exists so a cache key can drop what its task cannot read. A namespace
	// no manifest declares stays in every key, because attributing it would be a
	// guess; a namespace two extensions declare stays in both, because it is an
	// input of both. Declaring a namespace never widens a key — it narrows every
	// OTHER extension's.
	//
	// A command name declared here never narrows the key of an extension that
	// provides the command: the CLI merges `options.<command>` into a task's
	// resolved parameters by the layer contract, so that block stays an input
	// of every provider. Declaring one states a read by an extension that does
	// NOT provide the command — `@putnami/sdd` reads `options.publish`.
	OptionNamespaces []string `json:"optionNamespaces,omitempty"`
}

// CommandGroupDefinition declares a structured command group exposed by an
// extension (e.g. "cloud" with subcommands "login", "logout"). Top-level
// subcommands reference an existing flat command in the same manifest by name,
// so flags, defaults, and pipeline configuration are not duplicated. Nested
// subcommands can inherit that command target and add static completion
// metadata for verbs parsed inside the extension binary.
//
// Flags declares group-level shared flags inherited by every subcommand, so a
// cross-cutting flag (e.g. --env) is written once instead of on every
// subcommand. The effective flag surface of a subcommand merges three layers in
// increasing precedence — the flat command target's flags, these group shared
// flags, then the subcommand's own flags — so the more specific declaration
// wins and a subcommand always overrides the group on a name collision. Names
// that collide with a Putnami global flag (e.g. --output, --dry-run) are
// consumed by the CLI before the extension sees them, so declare only
// extension-owned flag names here.
//
// Default names one of the group's own top-level subcommands. `putnami
// <group>` with no subcommand word runs it, with any flags that follow; `putnami
// <group> --help` still prints the group help. When the default declares
// Positionals (DeclaresDefaultPositionals, contract 15), `putnami <group>
// <word>` also runs it when the word names no subcommand of the group, with the
// word as its first argument. A declared subcommand wins, so a project named
// like a subcommand is addressed by its id. A group without Default prints its
// help when no subcommand is named.
type CommandGroupDefinition struct {
	Description string                          `json:"description,omitempty"`
	Default     string                          `json:"default,omitempty"`
	Flags       map[string]FlagDefinition       `json:"flags,omitempty"`
	Subcommands map[string]SubcommandDefinition `json:"subcommands"`
}

// SubcommandDefinition is one entry in a CommandGroupDefinition.
//
// Command names the flat command in this manifest's "commands" map that the
// subcommand routes to. Nested subcommands may omit Command and inherit the
// nearest ancestor's target. Interactive flags the subprocess as command UX
// rather than job UX: the live renderer is bypassed, stdio is inherited, and
// the extension subprocess receives PUTNAMI_INTERACTIVE=1 in its environment.
//
// Workspace states whether the subcommand needs a workspace:
// SubcommandWorkspaceRequired (the meaning of an absent value) or
// SubcommandWorkspaceOptional. An optional subcommand must be interactive. The
// CLI reads Workspace and Interactive on the top-level subcommand it
// dispatches; on a nested subcommand they are validated the same way and carry
// no dispatch meaning.
//
// WorkspaceState declares the installed workspace state the subcommand reads:
// absent, the subcommand may read any of it, and SubcommandWorkspaceStateNone,
// it reads none, so the CLI runs it without the first-use bootstrap (the
// implicit install and the generated-client restore). The CLI reads it, like
// Workspace, on the top-level subcommand it dispatches.
type SubcommandDefinition struct {
	Description    string                          `json:"description,omitempty"`
	Command        string                          `json:"command,omitempty"`
	Interactive    bool                            `json:"interactive,omitempty"`
	Workspace      string                          `json:"workspace,omitempty"`
	WorkspaceState string                          `json:"workspaceState,omitempty"`
	Flags          map[string]FlagDefinition       `json:"flags,omitempty"`
	Positionals    []PositionalDefinition          `json:"positionals,omitempty"`
	Subcommands    map[string]SubcommandDefinition `json:"subcommands,omitempty"`
	Examples       []ExampleDefinition             `json:"examples,omitempty"`
}

// Subcommand workspace requirements, the closed vocabulary of
// SubcommandDefinition.Workspace.
const (
	// SubcommandWorkspaceRequired runs the subcommand only inside a workspace.
	// It is the meaning of an absent value.
	SubcommandWorkspaceRequired = "required"
	// SubcommandWorkspaceOptional also runs the subcommand outside any
	// workspace, from an extension pinned in the user scope. It is valid only
	// on an interactive subcommand.
	SubcommandWorkspaceOptional = "optional"
)

// SubcommandWorkspaceStateNone is the one value of
// SubcommandDefinition.WorkspaceState: the subcommand reads no installed
// workspace state.
const SubcommandWorkspaceStateNone = "none"

// ReadsNoWorkspaceState reports whether the subcommand declares that it reads
// no installed workspace state, so the CLI skips the first-use bootstrap for
// it. Any other value, including one the strict parser refuses, answers false:
// the bootstrap runs, which is the behavior before the member.
func (s SubcommandDefinition) ReadsNoWorkspaceState() bool {
	return s.WorkspaceState == SubcommandWorkspaceStateNone
}

// RunsWithoutWorkspace reports whether the subcommand may run outside any
// workspace: it declares SubcommandWorkspaceOptional and is interactive. A
// definition that declares optional without interactive fails validation and
// answers false here, so a manifest the strict parser never saw cannot widen
// where a subcommand runs.
func (s SubcommandDefinition) RunsWithoutWorkspace() bool {
	return s.Workspace == SubcommandWorkspaceOptional && s.Interactive
}

// ExampleDefinition is one runnable example shown under the "Examples:" section
// of `putnami <group> <subcommand> --help`. Command is the runnable command
// line; Description is an optional gloss explaining what it does.
type ExampleDefinition struct {
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
}

// PositionalDefinition describes a positional argument accepted by an
// extension subcommand. The CLI parses no positional: it passes the words to
// the subcommand's runtime as arguments and prints each one in the usage line,
// `<name>` when Required and `[<name>]` otherwise. Shell completion runs no
// extension binary: it offers the workspace's project ids after the group word
// of a default whose first positional is named "project", and no value for any
// other positional.
type PositionalDefinition struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
}

// Dependencies can be either []string or map[string]string.
// The JSON unmarshalling is handled by a custom decoder.
type Dependencies struct {
	List map[string]string // name → version constraint ("" if no constraint)
}

// CommandDefinition describes a user-facing command (e.g., "build", "test").
type CommandDefinition struct {
	Description          string                          `json:"description,omitempty"`
	Visibility           string                          `json:"visibility,omitempty"`
	ActivationFiles      []string                        `json:"activationFiles,omitempty"`
	Activation           string                          `json:"activation,omitempty"`
	Channel              string                          `json:"channel,omitempty"`
	DependsOn            []string                        `json:"dependsOn,omitempty"`
	SessionPrerequisites []SessionPrerequisiteDefinition `json:"sessionPrerequisites,omitempty"`
	// AlsoRuns widens a REQUEST for this command to also plan the named
	// companion commands, each with its own activation. The expansion happens
	// at command resolution, not job planning: a workspace-once companion
	// still plans exactly once even when this command activates nowhere,
	// which is what a dependsOn edge or a session prerequisite cannot
	// express. Companions must name commands in the same manifest.
	AlsoRuns []string                  `json:"alsoRuns,omitempty"`
	Flags    map[string]FlagDefinition `json:"flags,omitempty"`
	Defaults map[string]any            `json:"defaults,omitempty"`
	Priority int                       `json:"priority,omitempty"`
	Quiet    bool                      `json:"quiet,omitempty"`
	Traits   *CommandTraits            `json:"traits,omitempty"`
	Run      []PipelineStep            `json:"run"`
	Outputs  map[string]OutputBinding  `json:"outputs,omitempty"`
}

// SessionPrerequisiteDefinition plans another command in the same session
// before the command that owns this declaration. Selectors and policy are
// evaluated from the owning command's resolved parameters; the target command
// and its gates may be contributed by any extension.
type SessionPrerequisiteDefinition struct {
	Command           string                                     `json:"command"`
	If                string                                     `json:"if,omitempty"`
	ProjectsFromParam string                                     `json:"projectsFromParam,omitempty"`
	ProjectIf         string                                     `json:"projectIf,omitempty"`
	DependsOn         []string                                   `json:"dependsOn,omitempty"`
	Params            map[string]SessionPrerequisiteParamBinding `json:"params,omitempty"`
}

// SessionPrerequisiteParamBinding supplies an invocation-local parameter to a
// prerequisite command. Value is a constant; FromProjectParam reads a dotted
// path from the owning command's parameters resolved for the target project.
// Exactly one source is required by strict validation.
type SessionPrerequisiteParamBinding struct {
	Value            any    `json:"value,omitempty"`
	FromProjectParam string `json:"fromProjectParam,omitempty"`
}

// Step run conditions: WHEN in a command's lifecycle a step is executed.
//
// This is the single step-gating vocabulary. `if` and `activation` decide
// whether a step is PLANNED at all; RunOn decides what the scheduler does with
// a planned step once its dependencies have finished. The pair is deliberately
// small: contract v3 deleted the `when` field — a runtime expression evaluated
// against step results — because it had zero consumers and zero manifest usage,
// and two overlapping runtime gates is one more than any pipeline needs.
const (
	// StepRunOnSuccess runs the step only when every dependency succeeded. It
	// is the default, and the behavior of every step written before runOn
	// existed.
	StepRunOnSuccess = "success"
	// StepRunOnFinally marks the containing step as the finalizer in an explicit
	// FinalizesRelation. Producer start arms it exactly once and it waits for
	// each of the Consumers the plan holds, regardless of whether they
	// succeeded, failed, or were canceled.
	StepRunOnFinally = "finally"
)

// ValidStepRunOn is the closed run-condition vocabulary in canonical (sorted)
// order.
var ValidStepRunOn = []string{StepRunOnFinally, StepRunOnSuccess}

// IsValidStepRunOn reports whether value is part of the closed run-condition
// vocabulary. The empty string is NOT a member: it is the absent field, which
// EffectiveRunOn resolves to StepRunOnSuccess.
func IsValidStepRunOn(value string) bool {
	for _, candidate := range ValidStepRunOn {
		if candidate == value {
			return true
		}
	}
	return false
}

// PipelineStep is one node in a command's execution DAG.
type PipelineStep struct {
	ID        string                  `json:"id"`
	Task      string                  `json:"task"`
	DependsOn []string                `json:"dependsOn,omitempty"`
	With      map[string]InputBinding `json:"with,omitempty"`
	Optional  bool                    `json:"optional,omitempty"`
	If        string                  `json:"if,omitempty"`
	// RunOn is the step's run condition: StepRunOnSuccess (default) or
	// StepRunOnFinally. Absent means success, so every manifest written before
	// this field keeps its exact behavior.
	RunOn string `json:"runOn,omitempty"`
	// Finalizes is the explicit invocation-resource relation for a finalizer.
	// Producer arms cleanup when it starts; cleanup waits for each of the
	// Consumers the plan holds. It is required exactly when RunOn is finally.
	Finalizes  *FinalizesRelation `json:"finalizes,omitempty"`
	Activation *StepActivation    `json:"activation,omitempty"`
	Cache      *StepCacheOverride `json:"cache,omitempty"`
	TimeoutMs  *int               `json:"timeoutMs,omitempty"`
	// Heavy overrides the command's heavy trait for this step so worker
	// tuning leaves CPU/memory-heavy steps headroom (e.g. golangci-lint,
	// type generation, cross-compilation).
	Heavy *bool `json:"heavy,omitempty"`
	// CPUWeight is a relative multiplier on the step's deterministic,
	// history-derived CPU demand. 1 is the default; a project-level putnami.json
	// tasks entry overrides it. The machine capacity caps the resulting budget.
	// Execution hint only — never affects cache keys.
	CPUWeight *float64 `json:"cpuWeight,omitempty"`
	// CommandLayerInputs false keeps the project's command option layers
	// (options.<command> and its <extension>:<command> forms) out of the step:
	// their filePatterns and envInputs neither key nor select it. The extension
	// layer still reaches it. Absent or true reads every layer. Declaring it
	// requires protocolcli.CommandLayerInputsContract.
	CommandLayerInputs *bool `json:"commandLayerInputs,omitempty"`
}

// ReadsCommandLayer reports whether the step reads its project's command
// option layers: every step but one that declares commandLayerInputs false.
func (s PipelineStep) ReadsCommandLayer() bool {
	return s.CommandLayerInputs == nil || *s.CommandLayerInputs
}

// FinalizesRelation makes invocation-resource cleanup derivable from the
// manifest without overloading ordinary DAG dependencies.
type FinalizesRelation struct {
	// Producer is the local step whose start arms the finalizer.
	Producer string `json:"producer"`
	// Consumers is the complete set of local steps allowed to use the
	// invocation artifacts. Cleanup waits until each the plan holds reaches a
	// terminal state; a consumer the plan dropped never uses them.
	Consumers []string `json:"consumers"`
	// PruneIf is an optional expression over command params. The producer
	// waits for a consumer that misses the cache, and is skipped with its
	// finalizer when none does, only when it evaluates true. Empty preserves
	// the default: every relation is lazy. A false or malformed expression
	// fails safe by keeping the producer and finalizer, so the skip cannot
	// swallow an explicitly requested side effect.
	PruneIf string `json:"pruneIf,omitempty"`
}

// EffectiveRunOn returns the step's run condition, defaulting to
// StepRunOnSuccess when unset.
func (s PipelineStep) EffectiveRunOn() string {
	if s.RunOn == "" {
		return StepRunOnSuccess
	}
	return s.RunOn
}

// IsFinalizer reports whether the step uses the finalizer run condition.
func (s PipelineStep) IsFinalizer() bool {
	return s.EffectiveRunOn() == StepRunOnFinally
}

// StepActivation declares plan-time conditions that gate whether a pipeline
// step is scheduled at all. Unlike `if` (evaluated against params plus the
// provider/project command set, its resolved command params, and project
// facts), activation probes the target project's files, letting the planner
// drop steps that would deterministically skip at runtime — e.g. a Go
// `describe` step for a project
// that does not import the app framework.
//
// A step is active only when every declared condition holds. An inactive step
// is spliced out of the DAG rather than scheduled-and-skipped: its dependents
// inherit its dependencies, so the ordering and data-flow through the
// remaining steps are preserved exactly (a runtime skip produces no output for
// a dependent to consume). Conditions fail closed — a missing or unreadable
// file makes the step inactive — which mirrors the runtime skip checks, so
// pruning never removes a step that would have done real work.
type StepActivation struct {
	// Files lists glob patterns; the step is active only if at least one
	// project file matches at least one pattern. Empty means no file gate.
	Files []string `json:"files,omitempty"`
	// ClosureFiles lists glob patterns matched against every member of the
	// project's dependency closure (seed included); the step is active only if
	// at least one member has a matching file. Empty means no closure gate.
	//
	// It is the plan-time twin of the `closure` input source, and it exists so a
	// gate can ask the SAME question the step's task will answer at runtime. A
	// step whose task reads the closure but whose gate reads only the project's
	// own files is silently dropped for a project whose need is entirely
	// transitive — the gate and the runtime disagreeing about the same fact.
	ClosureFiles []string `json:"closureFiles,omitempty"`
	// Contains maps a project-relative file path to a required substring; the
	// step is active only if every listed file exists and contains its
	// substring. Empty means no content gate.
	Contains map[string]string `json:"contains,omitempty"`
	// ChangedFiles lists glob patterns matched against the run's changed files
	// that the target project owns, project-relative; the step is active only
	// if at least one of them matches. Empty means no change gate. A run that
	// measured no diff (`--all`, `--projects`) has no changed file, so a gated
	// step is never planned there. It is the vocabulary of
	// protocolcli.ChangedFilesContract.
	ChangedFiles []string `json:"changedFiles,omitempty"`
	// ProjectTypes lists project types; the step is active only if the
	// project's declared type is one of them. The empty string stands for a
	// project that declares no type. Empty means no type gate.
	ProjectTypes []string `json:"projectTypes,omitempty"`
	// AnyOf lists alternative gates; the step is active only if at least one
	// of them holds, in addition to every other condition of this gate. A
	// step whose work has several independent sources (an import, a committed
	// file it reconciles, an output it clears) names each one here. An
	// alternative declares no ChangedFiles: the step binds the files its
	// top-level gate selects, so validation refuses one inside anyOf. Empty
	// means no alternative is required.
	AnyOf []StepActivation `json:"anyOf,omitempty"`
}

// InputBindingFromContext is the `from` of an input binding that reads a
// planner fact. ContextPathChangedFiles is the one fact it resolves.
const InputBindingFromContext = "context"

// ContextPathChangedFiles is the context path of the run's changed files that
// the target project owns: project-relative slash paths, sorted and unique. A
// run that measured no diff binds no value, and the task receives no
// parameter. It is the vocabulary of protocolcli.ChangedFilesContract.
const ContextPathChangedFiles = "selection.changedFiles"

// TaskDefinition describes an atomic executable unit.
type TaskDefinition struct {
	Description string            `json:"description,omitempty"`
	Visibility  string            `json:"visibility,omitempty"`
	Kind        string            `json:"kind"`
	Command     string            `json:"command"`
	Args        []string          `json:"args,omitempty"`
	Cwd         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	// Toolchains adds lock-resolved runtime requirements for this task. Names
	// reference RuntimeDefinition.Toolchains and are resolved before execution.
	Toolchains []string `json:"toolchains,omitempty"`
	// RuntimeEntry names the runtime entry (RuntimeDefinition.Entries) this
	// task runs: {extensionRuntime} in its command and arguments expands to
	// that entry's executable instead of the runtime's Executable. Empty runs
	// the runtime's Executable.
	RuntimeEntry    string                    `json:"runtimeEntry,omitempty"`
	Output          string                    `json:"output,omitempty"`
	TimeoutMs       int                       `json:"timeoutMs,omitempty"`
	InputSchemaRef  string                    `json:"inputSchemaRef,omitempty"`
	OutputSchemaRef string                    `json:"outputSchemaRef,omitempty"`
	Inputs          map[string]TaskInputPort  `json:"inputs,omitempty"`
	Outputs         map[string]TaskOutputPort `json:"outputs,omitempty"`
	Writes          []ResourceRef             `json:"writes,omitempty"`
	Reads           []ResourceRef             `json:"reads,omitempty"`
	// Resources are named BUDGET claims: how many units of a scarce shared
	// resource one execution of this task holds while it runs, e.g.
	// {"db-connections": 230}. It is a divisible quantity, which is what
	// separates it from Writes/Reads: those name a resource two tasks must not
	// touch at once and the planner serializes them, while a claim only has to
	// fit inside what the run says exists (`--resource <name>=<units>`).
	//
	// The scheduler admits a task when the worker count allows it AND every
	// resource it claims still has budget. A resource with no budget declared on
	// the run is unlimited, so a claim never gates a run that never heard of it,
	// and a task that claims nothing is never gated by anyone else's claim.
	// Names are opaque to the CLI — nothing here knows what a database
	// connection is.
	Resources map[string]int   `json:"resources,omitempty"`
	Cache     *TaskCachePolicy `json:"cache,omitempty"`
	Batchable *TaskBatchPolicy `json:"batchable,omitempty"`
	// Declares is the v3 task contract: the exact files and subtrees the task
	// produces, its effects beyond those outputs, and whether it rewrites the
	// sources it reads. Nil means the task uses the v2 contract, where the
	// footprint is inferred — see task_contract.go for what changes and why.
	Declares *TaskDeclaration `json:"declares,omitempty"`
	// NativeRegistryCredential declares that the task's job reaches a registry
	// whose package manager reads a native credential file (`.netrc`,
	// `.npmrc`). The engine materializes that credential once per host for
	// registry.NativeCredentialValidity before the first job that needs it,
	// and tells the job so in NativeRegistryCredentialsEnv. It is an execution
	// fact: it enters no cache key and no task contract digest.
	NativeRegistryCredential *TaskRegistryCredential `json:"nativeRegistryCredential,omitempty"`
	// Selection is TaskSelectionNone when the task reads no run selection:
	// what it does is the same whichever projects the run selected. The CLI
	// then hands it no `selection` and no `selectedProjects` in its job
	// context, and so no selection variable, and keys it on no selected
	// project, so one cache entry serves every selection. Absent, a task may
	// read the selection, and a task that runs once for the workspace is keyed
	// on the projects the run selected. A batchable task does not declare it:
	// a batch hands its members to the task as its selected projects. A task
	// that declares it requires CLI contract protocolcli.SelectionFreeTaskContract.
	Selection string `json:"selection,omitempty"`
	// ExtensionPins is TaskExtensionPinsNone when the task reads and writes no
	// extension pin: no version constraint of an `extensions` entry of the workspace
	// root's putnami.workspace.json and no `extensions` entry of its
	// putnami.lock.json. What the build it runs is already reaches its key
	// through the extension's implementation digest. The CLI then keys those
	// two files, in every input that selects them other than a file an input
	// selector lists, without those members, so moving a pin keeps the key.
	// A task that also reads the project graph of its job context, which the
	// other extensions' builds report, keys it through a git: input.
	// Absent, the task may read every pin, and the key holds every byte of
	// both files. CLI contract protocolcli.ExtensionPinsContract reads it and
	// raises no floor: an older reader drops the member and keys every byte.
	ExtensionPins string `json:"extensionPins,omitempty"`
}

// TaskSelectionNone is the TaskDefinition.Selection of a task that reads no run
// selection.
const TaskSelectionNone = "none"

// ReadsNoSelection reports whether the task declares that it reads no run
// selection.
func (t TaskDefinition) ReadsNoSelection() bool {
	return t.Selection == TaskSelectionNone
}

// TaskExtensionPinsNone is the TaskDefinition.ExtensionPins of a task that
// reads no extension pin.
const TaskExtensionPinsNone = "none"

// ReadsNoExtensionPin reports whether the task declares that it reads no
// extension pin.
func (t TaskDefinition) ReadsNoExtensionPin() bool {
	return t.ExtensionPins == TaskExtensionPinsNone
}

// TaskRegistryCredential names the endpoint of a native registry credential:
// the member Endpoint of the project's effective `registries.<Registry>`
// entry, a URL or a bare host. An absent entry, member or value declares
// nothing.
type TaskRegistryCredential struct {
	Registry string `json:"registry"`
	Endpoint string `json:"endpoint"`
}

// TaskBatchPolicy opts a cacheable per-project task into opportunistic
// same-key batching. ConfigFiles is an ordered list of template-expanded
// candidates; the first existing regular file supplies the source-qualified
// configuration digest. Projects with identical task/tool identity, effective
// parameters, toolchain version, and resolved config may share one subprocess.
type TaskBatchPolicy struct {
	Tool        string   `json:"tool"`
	ConfigFiles []string `json:"configFiles,omitempty"`
	// MaxProjects caps projects in one shared invocation. Zero is unbounded.
	MaxProjects int `json:"maxProjects,omitempty"`
	// MaxProjectsParam names a parameter that lets a workspace or project set
	// the cap instead of MaxProjects, for example through
	// options["@putnami/go:test"]. The scheduler reads it from the job's
	// resolved parameters. When the parameter is absent, MaxProjects applies
	// unchanged. A positive integer replaces it, and 1 runs every project
	// alone. Any other value fails the plan. The parameter only decides how
	// jobs are grouped, so it must never key a task: the task may not declare
	// it as an input or cache key param, a command that runs the task may not
	// declare it as a flag, and a step may not bind it, because the CLI keys a
	// task on each of those.
	MaxProjectsParam string `json:"maxProjectsParam,omitempty"`
	// MaxWorkers disables batching above this resolved scheduler concurrency.
	// Zero enables batching at every worker count.
	MaxWorkers int `json:"maxWorkers,omitempty"`
	// Kind names the per-project tally the batch scheduler reconstructs from
	// the shared invocation's result, one of ValidBatchKinds:
	// CommandKindVerification or CommandKindDiagnostics. Empty means only the
	// result's metrics are replayed. Like every field of the task, it enters
	// the task's contract digest. A task that declares it requires CLI
	// contract protocolcli.CommandKindContract.
	Kind string `json:"kind,omitempty"`
	// Phase is the phase name of each project's reconstructed run: lowercase
	// letters, digits and hyphens, starting with a letter. Empty means the
	// step id names it. A task that declares it requires CLI contract
	// protocolcli.CommandKindContract.
	Phase string `json:"phase,omitempty"`
}

// ValidBatchKinds is the TaskBatchPolicy.Kind vocabulary in canonical order:
// the command kinds whose per-project tally a batch reconstructs.
var ValidBatchKinds = []string{CommandKindDiagnostics, CommandKindVerification}

// DeclaresCommandKind reports whether the policy declares a kind or a phase,
// the fields protocolcli.CommandKindContract adds.
func (p *TaskBatchPolicy) DeclaresCommandKind() bool {
	return p != nil && (p.Kind != "" || p.Phase != "")
}

// Resource scope values for ResourceRef.Scope.
const (
	// ResourceScopeProject confines a resource to the owning project, so two
	// accesses conflict only when they belong to the same project.
	ResourceScopeProject = "project"
	// ResourceScopeWorkspace makes a resource shared across the whole workspace,
	// so any two accesses to the same id conflict regardless of project.
	ResourceScopeWorkspace = "workspace"
)

// ResourceRef names a write/read resource a task touches — a generated tree, a
// shared output directory, or any path that must not be written by two jobs at
// once. It expresses write serialization independently of functional
// dependencies: the planner orders jobs whose resource accesses conflict
// (writer/writer or writer/reader) without adding a data dependency between
// them.
//
// A bare JSON string is shorthand for a project-scoped resource, so "gen" is
// equivalent to {"id": "gen", "scope": "project"}.
type ResourceRef struct {
	ID    string `json:"id"`
	Scope string `json:"scope,omitempty"`
}

// EffectiveScope returns the resource scope, defaulting to project scope when
// unset.
func (r ResourceRef) EffectiveScope() string {
	if r.Scope == "" {
		return ResourceScopeProject
	}
	return r.Scope
}

// UnmarshalJSON accepts either a bare string (project-scoped shorthand) or a
// full {"id", "scope"} object.
func (r *ResourceRef) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		r.ID = s
		r.Scope = ""
		return nil
	}

	type alias ResourceRef
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return fmt.Errorf("resource ref must be a string or object: %w", err)
	}
	*r = ResourceRef(a)
	return nil
}

// MarshalJSON emits the bare-string shorthand for project-scoped resources and
// the full object form otherwise, so round-tripping a manifest is stable.
func (r ResourceRef) MarshalJSON() ([]byte, error) {
	if r.EffectiveScope() == ResourceScopeProject {
		return json.Marshal(r.ID)
	}
	type alias ResourceRef
	return json.Marshal(alias(r))
}

// Task input sources: where a declared input port gets its value.
const (
	// TaskInputFromProject reads project-relative files matched by Files.
	TaskInputFromProject = "project"
	// TaskInputFromWorkspace reads workspace-relative files matched by Files.
	TaskInputFromWorkspace = "workspace"
	// TaskInputFromClosure reads the files matched by Files in EVERY member of
	// the project's dependency closure — the same set the job context delivers
	// as project.dependencyClosure, the seed project included.
	//
	// It exists because a task can legitimately read its dependencies' COMMITTED
	// manifests: an aggregation over a workload's graph, or the provisioning of a
	// resource the whole closure declares a need for. A `project` port cannot
	// state that. Declaring it as a closure port is what makes such a task's
	// cache key move when a DEPENDENCY's manifest changes — without it, the key
	// is blind to the very inputs the task read, and a stored verdict is served
	// against a different world.
	TaskInputFromClosure = "closure"
	// TaskInputFromTask consumes another task's output — the typed
	// producer/consumer edge. The consuming pipeline step supplies the
	// producer with a `with` binding; a port that is not Optional and has no
	// producer in the plan is a plan-time error, not a runtime surprise.
	TaskInputFromTask = "task"
	// TaskInputFromParams reads the resolved command parameter of the same name.
	TaskInputFromParams = "params"
	// TaskInputFromEnv reads the environment variable of the same name.
	TaskInputFromEnv = "env"
	// TaskInputFromRuntime reads a runtime identity value (toolchain version).
	TaskInputFromRuntime = "runtime"
)

// Recognized `from: "runtime"` input names.
//
// A runtime input names an AMBIENT fact — something true of the machine, the
// running toolchain or the checkout's git history rather than of the
// checked-out sources — that a task's output depends on. Declaring one is a
// statement with two consequences: the value enters the task's cache key, and
// the plan's keys stop being recomputable from a revision alone
// (CacheKeysRecomputableAtRevision).
const (
	// RuntimeInputHostPlatform is the GOOS/GOARCH of the machine running the
	// CLI. A task declares it when its output or its VERDICT is host-specific:
	// a host-platform compile emits Mach-O on darwin and ELF on linux, and a
	// host-platform compile check accepts sources on one OS that do not build
	// on another (`//go:build linux` files are compiled only on linux). Other
	// cache key fields differ between platforms only as a consequence of what
	// they identify: the runtime toolchain identity of a task that uses a
	// runtime toolchain, and the implementation digest of an installed
	// extension that ships platform executables. A task with neither shares
	// cache entries between developer laptops and CI, so without this
	// declaration a darwin verdict can be served to linux.
	RuntimeInputHostPlatform = "hostPlatform"
	// RuntimeInputExtensionVersion is the resolved extension version. It is
	// accepted for documentation value only and adds no key material: every
	// cache key already names the extension's implementation, by its version
	// or by the implementation digest that replaces the version.
	RuntimeInputExtensionVersion = "extensionVersion"
	// RuntimeInputReleaseBaseline is the project's release baseline, which the
	// CLI reads from the checkout's git repository before the task runs: the
	// repository state (no work tree, no commit, a shallow clone, or no tag of
	// the project's version line), the line's tag pattern, the line's last tag
	// HEAD reaches, the object that tag holds at the project directory, and
	// whether a commit since that tag that touches the project directory
	// declares a breaking change. It names no commit HEAD reaches, so two
	// histories that share these values share the key. A task declares it when
	// its verdict compares the working tree with the line's last release.
	// Declaring it requires protocol/cli ReleaseBaselineInputContract.
	RuntimeInputReleaseBaseline = "releaseBaseline"
	// RuntimeInputTrackedFiles is the list of paths the Git index tracks at or
	// below the task's directory: its project's directory, or the workspace
	// root for a workspace task. The CLI reads the index once per run, keys the
	// list and writes it to the job context's `tree.trackedFiles`
	// (go.putnami.dev/protocol/job). An older CLI resolves
	// nothing for it, and the SDK accessor then asks Git, so declaring it
	// needs no contract rung.
	RuntimeInputTrackedFiles = "trackedFiles"
	// RuntimeInputIgnoredDirectories is the list of directories Git ignores
	// entirely at or below the task's directory, keyed and written to
	// `tree.ignoredDirectories` as RuntimeInputTrackedFiles is.
	RuntimeInputIgnoredDirectories = "ignoredDirectories"
	// RuntimeInputRepository is the repository state of the workspace: outside
	// a work tree, without a commit, shallow, or complete. It is keyed and
	// written to `tree.repository` as RuntimeInputTrackedFiles is.
	RuntimeInputRepository = "repository"
	// RuntimeInputReleaseBaselineFiles asks for the files of the release
	// baseline: beside RuntimeInputReleaseBaseline, the CLI extracts the files
	// the line's last tag holds at the project directory and names that
	// directory in the job context's `tree.releaseBaseline.directory`. It adds
	// nothing to the cache key: the directory is derived from the baseline the
	// key already holds, the tag's object at the project directory. Without
	// RuntimeInputReleaseBaseline it names nothing.
	RuntimeInputReleaseBaselineFiles = "releaseBaselineFiles"
	// RuntimeInputCandidateFiles is the candidate cut a `git:` input
	// enumerates, with each path's index mode, at or below the task's
	// directory and, when a closure input holds a `git:` pattern, each member
	// of its dependency closure. The CLI reads the workspace's cut once per
	// run, keys the listing and writes it to the job context's
	// `tree.candidateFiles` (go.putnami.dev/protocol/job). An
	// older CLI resolves nothing for it, and the SDK then asks Git.
	RuntimeInputCandidateFiles = "candidateFiles"
	// RuntimeInputWorkspaceCandidateFiles is the workspace's candidate cut,
	// for a project task that reads the whole workspace: the CLI writes it
	// once per run to a file, keys the file's digest and names the file in the
	// job context's `tree.workspaceCandidates`. A task declares it only beside
	// a workspace `git:**` input (ValidateTreeFactInputs).
	RuntimeInputWorkspaceCandidateFiles = "workspaceCandidateFiles"
	// RuntimeInputChangeHistory is the history of the change since the run's
	// impacted baseline: whether the clone is shallow, the merge base, the
	// commits since the baseline and the workspace config at the merge base,
	// written to the job context's `tree.changeHistory`. A cached task's key
	// holds the history and the baseline, which raises the manifest's floor to
	// KeyedChangeHistoryContract; an uncached task's adds nothing.
	RuntimeInputChangeHistory = "changeHistory"
)

// TaskInputFoldArtifact is the TaskInputPort.Fold of a `from: "task"` port
// whose consumer keys on the digest of the producer output its step binds,
// not on the producer's cache key.
const TaskInputFoldArtifact = "artifact"

// ValidTaskInputFolds is the closed TaskInputPort.Fold vocabulary in canonical
// order. The empty string is not a member: it is the absent field, which folds
// the producer's cache key.
var ValidTaskInputFolds = []string{TaskInputFoldArtifact}

// TaskInputPort declares a task input source.
type TaskInputPort struct {
	From     string   `json:"from"`               // "project", "workspace", "closure", "task", "params", "env", "runtime", "setting", "registries"
	Files    []string `json:"files,omitempty"`    // file globs (for "project", "workspace" or "closure")
	Optional bool     `json:"optional,omitempty"` // only for "task" inputs
	// Fold is how a `from: "task"` port's producer enters the consumer's
	// cache key. Empty folds the producer's cache key. TaskInputFoldArtifact
	// folds the digest of the producer output the consuming step binds
	// (ArtifactOutputFor), so a producer edit that writes the same bytes keeps
	// the consumer's key. Valid only on a task port. Declaring it requires
	// protocolcli.ArtifactInputsContract.
	Fold string `json:"fold,omitempty"`
	// NestedProjects states that a `project` or `closure` port reads below the
	// root of every workspace project nested in the project it reads. Without
	// it, the task's project patterns stop at each nested root no pattern
	// names, and an input selector that answers a file below one fails the
	// task. Valid only on a project or closure port. CLI contract
	// protocolcli.NestedProjectInputsContract names it and raises no floor: an
	// older reader stops at no nested root, the wider key.
	NestedProjects bool `json:"nestedProjects,omitempty"`
	// Ecosystem names the registry entry a `from: "registries"` port reads:
	// the project's effective `registries.<ecosystem>`. Valid and required
	// only on that port.
	Ecosystem string `json:"ecosystem,omitempty"`
}

// FoldsArtifact reports whether the port keys its consumer on the digest of
// the artifact its step binds.
func (p TaskInputPort) FoldsArtifact() bool {
	return p.From == TaskInputFromTask && p.Fold == TaskInputFoldArtifact
}

// RequiresProducer reports whether the port states a HARD dependency on
// another task's output: a `from: "task"` port that is not optional.
//
// This is the typed replacement for the orchestrator-side preflight trait epic
// contract v3 deleted. Before it, "this command needs an artifact somebody
// else produces" was expressed by core walking the project's sources and
// looking for the file; now the consuming task states it, the producing task
// is named by the step binding, and a missing producer is a plan error citing
// both identities. An optional port keeps the opposite meaning it always had:
// the consumer handles absence itself.
func (p TaskInputPort) RequiresProducer() bool {
	return p.From == TaskInputFromTask && !p.Optional
}

// TaskOutputPort declares a task output.
type TaskOutputPort struct {
	Kind        string `json:"kind,omitempty"`        // "file", "directory", or empty for data
	Path        string `json:"path,omitempty"`        // output path (for file/directory)
	Description string `json:"description,omitempty"` // human-readable description
	// ArtifactExcludes are the subpaths, relative to the directory output the
	// port names as an artifact (ArtifactOutputFor), that the artifact's
	// digest leaves out: bytes the output holds that no consumer's verdict
	// reads, such as a record that names the project's source binding. They
	// are still captured and restored with the output. Each entry is a
	// canonical relative path (NormalizeOutputPath), declared once. Declaring
	// one requires protocolcli.ArtifactInputsContract.
	ArtifactExcludes []string `json:"artifactExcludes,omitempty"`
}

// TaskCachePolicy controls caching for a task. The JSON "cache" field
// can be a boolean (false = disabled) or an object. Custom unmarshalling
// handles both.
type TaskCachePolicy struct {
	Enabled       *bool `json:"enabled,omitempty"`
	Deterministic bool  `json:"deterministic,omitempty"`
	// VersionAware marks a task whose output embeds the full publish version
	// (e.g. an npm package.json version, a Go module zip path, or a
	// version-stamped archive). Such tasks must vary their cache key with the
	// per-commit version suffix so that repackaging at a new release id is a
	// cache miss even when the upstream build content is unchanged. Distinct
	// from the Go `version-var` param signal, which only covers binaries that
	// inject the version via ldflags.
	VersionAware bool                 `json:"versionAware,omitempty"`
	Key          *TaskCacheKey        `json:"key,omitempty"`
	Outputs      []TaskOutputArtifact `json:"outputs,omitempty"`
	// RestoreMode is accepted and ignored.
	//
	// Deprecated: it was the opt-in a `package` task had to declare to earn
	// declared capture while the command's shared channel index had no owner.
	// Every package output now has an owner, so the opt-in decides nothing:
	// eligibility is the declaration itself, in every command. The field is
	// RETAINED rather than deleted because ParseManifest rejects unknown fields,
	// and manifests published before that change still carry it — deleting it
	// would make a CLI one release ahead of its extensions refuse to load them.
	// Remove it once no pinned manifest declares it.
	RestoreMode string `json:"restoreMode,omitempty"`
	AtomicWrite bool   `json:"atomicWrite,omitempty"`
	// NoOutput declares that the task never writes output files — its result
	// is pure data (a go mod tidy, a lint, a format check). Two consumers:
	// the store path keeps successful results status-only instead of
	// capturing the shared per-command output directory (which may hold
	// SIBLING steps' files, making the entry both wrong — a hit restores
	// stale sibling artifacts — and heavy: tens of MB keyed to a sub-second
	// task); and the remote required-input guard treats the task's files-less
	// hits as legitimate instead of rebuilding them locally on every run.
	NoOutput bool `json:"noOutput,omitempty"`
	// SourceBound declares that the task's outputs embed the source binding
	// of its own project: the source-v1 digest the CLI stamps into
	// .gen/version.json, which covers every project file, tests and specs
	// included. The binding is not a key input, so an edit the task does not
	// read leaves the key, and every dependent key, unchanged. Instead, the CLI
	// stores and looks up the task's entry at a key derived from its cache key
	// and the binding: the binding the execution was stamped with when
	// storing, the project's current one when looking up. A binding the CLI
	// cannot compute inside a repository gives no hit and no store, so the
	// task executes. A task that declares it requires CLI contract
	// protocolcli.SourceBoundCacheContract.
	SourceBound bool `json:"sourceBound,omitempty"`
	// RecordsSkips declares that a deterministic task's skips are recorded
	// under its key only when the key explains them: the task marks every
	// other skip, one a host or the network caused, with the result error code
	// host-unsupported, which the CLI never records. A task that declares it
	// requires CLI contract protocolcli.RecordedSkipContract, since an older
	// reader would record the marked skip; it requires deterministic, the only
	// policy under which the CLI records a skip.
	RecordsSkips bool `json:"recordsSkips,omitempty"`
}

// IsEnabled returns whether caching is enabled for this task.
func (p *TaskCachePolicy) IsEnabled() bool {
	if p == nil {
		return true // default enabled
	}
	if p.Enabled != nil {
		return *p.Enabled
	}
	return true
}

// TaskCacheKey defines what contributes to a cache key.
type TaskCacheKey struct {
	Files          []string `json:"files,omitempty"`
	WorkspaceFiles []string `json:"workspaceFiles,omitempty"`
	// ClosureFiles are project-relative globs hashed across EVERY member of the
	// project's dependency closure, seed included. A task that reads its
	// dependencies' committed manifests keys on them here; a `files` entry would
	// cover only the task's own project and leave the key blind to the rest.
	ClosureFiles []string `json:"closureFiles,omitempty"`
	// NestedProjects says Files and ClosureFiles read below the roots of the
	// workspace projects nested in the project they read: a project or
	// closure input port declares it (TaskInputPort.NestedProjects).
	NestedProjects bool     `json:"nestedProjects,omitempty"`
	Inputs         []string `json:"inputs,omitempty"`
	Params         []string `json:"params,omitempty"`
	Env            []string `json:"env,omitempty"`
	Runtime        []string `json:"runtime,omitempty"`
	// Settings are the catalogued settings the task reads through
	// `from: "setting"` ports.
	Settings []string `json:"settings,omitempty"`
	// Registries are the ecosystems whose registry entry the task reads
	// through `from: "registries"` ports.
	Registries []string `json:"registries,omitempty"`
}

// TaskOutputArtifact describes an output produced by a task.
type TaskOutputArtifact struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Path     string         `json:"path"`
	Required bool           `json:"required,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// DeriveTaskCacheKey builds a TaskCacheKey from task input ports.
// Output slices are sorted for deterministic results regardless of map iteration order.
func DeriveTaskCacheKey(inputs map[string]TaskInputPort) TaskCacheKey {
	// Iterate in sorted key order for determinism.
	names := make([]string, 0, len(inputs))
	for name := range inputs {
		names = append(names, name)
	}
	sort.Strings(names)

	var files, workspaceFiles, closureFiles, params, env, runtime, settings, registries []string
	nested := false
	for _, name := range names {
		input := inputs[name]
		if input.NestedProjects && (input.From == TaskInputFromProject || input.From == TaskInputFromClosure) {
			nested = true
		}
		switch input.From {
		case TaskInputFromProject:
			files = append(files, input.Files...)
		case TaskInputFromWorkspace:
			workspaceFiles = append(workspaceFiles, input.Files...)
		case TaskInputFromClosure:
			closureFiles = append(closureFiles, input.Files...)
		case TaskInputFromParams:
			params = append(params, name)
		case TaskInputFromEnv:
			env = append(env, name)
		case TaskInputFromRuntime:
			runtime = append(runtime, name)
		case TaskInputFromSetting:
			settings = append(settings, name)
		case TaskInputFromRegistries:
			if input.Ecosystem != "" && !slices.Contains(registries, input.Ecosystem) {
				registries = append(registries, input.Ecosystem)
			}
		case TaskInputFromTask:
			// Task inputs contribute via dependency hashes
		}
	}

	sort.Strings(files)
	sort.Strings(workspaceFiles)
	sort.Strings(closureFiles)
	sort.Strings(params)
	sort.Strings(env)
	sort.Strings(runtime)
	sort.Strings(settings)
	sort.Strings(registries)

	return TaskCacheKey{
		Files:          files,
		WorkspaceFiles: workspaceFiles,
		ClosureFiles:   closureFiles,
		NestedProjects: nested,
		Params:         params,
		Env:            env,
		Runtime:        runtime,
		Settings:       settings,
		Registries:     registries,
	}
}

// FlagDefinition describes a CLI flag declared in a manifest.
type FlagDefinition struct {
	Type        string `json:"type"`
	Short       string `json:"short,omitempty"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	// CIDefault replaces Default when the CI environment variable is set, so a
	// check run in CI can default to a read-only step. A flag that declares it
	// keys only the tasks that declare it as an input: keying every task of
	// the command would split each of them between CI and local runs.
	CIDefault any      `json:"ciDefault,omitempty"`
	Required  bool     `json:"required,omitempty"`
	Choices   []string `json:"choices,omitempty"`
}

// DefaultFor returns the default a run uses: CIDefault when ci is true and the
// flag declares one, Default otherwise.
func (f FlagDefinition) DefaultFor(ci bool) any {
	if ci && f.CIDefault != nil {
		return f.CIDefault
	}
	return f.Default
}

// InputBinding is a union type for step input wiring.
// Exactly one of Value, From, or FromStep should be set.
type InputBinding struct {
	// Literal value binding
	Value    any  `json:"value,omitempty"`
	HasValue bool `json:"-"` // set by custom unmarshaller

	// Context binding: From is InputBindingFromContext and Path names the
	// planner fact (ContextPathChangedFiles).
	From    string `json:"from,omitempty"`
	Path    string `json:"path,omitempty"`
	Default any    `json:"default,omitempty"`

	// Step result binding. FromStep names a step of the same command in the
	// same project, or, as UpstreamStepPrefix+step, that step in every direct
	// dependency that runs it (only for a port that folds an artifact).
	FromStep string `json:"fromStep,omitempty"`
	Output   string `json:"output,omitempty"` // v2: named output port (replaces Path for step bindings)
	Required bool   `json:"required,omitempty"`
}

// OutputBinding maps a command output to a step result.
type OutputBinding struct {
	FromStep string `json:"fromStep"`
	Path     string `json:"path"`
	Required bool   `json:"required,omitempty"`
}

// StepCacheOverride allows a pipeline step to override task cache behavior.
type StepCacheOverride struct {
	Enabled *bool    `json:"enabled,omitempty"`
	BustOn  []string `json:"bustOn,omitempty"`
}

// ContractsDefinition holds JSON schemas for task I/O validation.
type ContractsDefinition struct {
	Schemas map[string]map[string]any `json:"schemas,omitempty"`
}

// ManifestHooks defines extension lifecycle hooks.
//
// The cache lifecycle is NOT here. `cacheClean` / `cacheGC` were hooks until
// contract v3 moved them to the reserved cache COMMANDS (cache.go): a
// hook is an untyped side vocabulary — no declared task, no contract digest, no
// effects — and cache collection is exactly the kind of provider behavior the
// epic expresses as a typed task behind a hidden command. A manifest that still
// declares them fails strict parsing rather than silently never being asked.
type ManifestHooks struct {
	PreBuild  *HookDefinition `json:"preBuild,omitempty"`
	OnInstall *HookDefinition `json:"onInstall,omitempty"`
}

// HookDefinition describes a subprocess-based hook.
//
// Order is the invocation rank of this hook among all extensions that declare
// the same hook kind for one project. Hooks of a kind run in ascending Order,
// ties broken by extension name in byte order, so the sequence is a pure
// function of the manifests and never depends on map iteration or filesystem
// order. Absent (0) is the default "producer" rank: a hook that only writes
// generated sources. A hook that must observe what the other hooks generated —
// e.g. one that imports the workload entry point, or inventories the whole
// generated tree — declares a higher Order and runs last.
type HookDefinition struct {
	Kind      string            `json:"kind"`
	Command   string            `json:"command"`
	Args      []string          `json:"args,omitempty"`
	Cwd       string            `json:"cwd,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Output    string            `json:"output,omitempty"`
	TimeoutMs int               `json:"timeoutMs,omitempty"`
	Cache     *HookCacheConfig  `json:"cache,omitempty"`
	DependsOn []string          `json:"dependsOn,omitempty"`
	Order     int               `json:"order,omitempty"`
}

// HookCacheConfig defines incremental build cache for hooks.
type HookCacheConfig struct {
	Inputs  []string `json:"inputs"`
	Outputs []string `json:"outputs"`
}

// --- Custom JSON unmarshalling ---

// UnmarshalJSON handles the extensionDependencies field which can be
// either a JSON array of strings or a JSON object of name→constraint.
func (d *Dependencies) UnmarshalJSON(data []byte) error {
	d.List = make(map[string]string)

	// Try array first
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		for _, name := range arr {
			d.List[name] = ""
		}
		return nil
	}

	// Try object
	var obj map[string]string
	if err := json.Unmarshal(data, &obj); err == nil {
		d.List = obj
		return nil
	}

	return fmt.Errorf("extensionDependencies must be an array or object")
}

// MarshalJSON serializes Dependencies back to JSON.
func (d Dependencies) MarshalJSON() ([]byte, error) {
	if d.List == nil {
		return []byte("null"), nil
	}
	return json.Marshal(d.List)
}

// UnmarshalJSON handles the task cache field which can be a boolean or
// a TaskCachePolicy object.
func (t *TaskDefinition) UnmarshalJSON(data []byte) error {
	// Use an alias to prevent infinite recursion.
	type Alias TaskDefinition
	type Raw struct {
		Alias
		RawCache json.RawMessage `json:"cache,omitempty"`
	}

	var raw Raw
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	*t = TaskDefinition(raw.Alias)

	if raw.RawCache != nil {
		// Try boolean first
		var b bool
		if err := json.Unmarshal(raw.RawCache, &b); err == nil {
			t.Cache = &TaskCachePolicy{Enabled: &b}
			return nil
		}
		// Try object
		var policy TaskCachePolicy
		if err := json.Unmarshal(raw.RawCache, &policy); err != nil {
			return fmt.Errorf("task cache must be boolean or object: %w", err)
		}
		t.Cache = &policy
	}

	return nil
}

// UnmarshalJSON handles the InputBinding union type.
func (b *InputBinding) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	if v, ok := raw["value"]; ok {
		b.HasValue = true
		if err := json.Unmarshal(v, &b.Value); err != nil {
			return err
		}
	}
	if v, ok := raw["from"]; ok {
		if err := json.Unmarshal(v, &b.From); err != nil {
			return fmt.Errorf("unmarshal input binding 'from': %w", err)
		}
	}
	if v, ok := raw["path"]; ok {
		if err := json.Unmarshal(v, &b.Path); err != nil {
			return fmt.Errorf("unmarshal input binding 'path': %w", err)
		}
	}
	if v, ok := raw["default"]; ok {
		if err := json.Unmarshal(v, &b.Default); err != nil {
			return fmt.Errorf("unmarshal input binding 'default': %w", err)
		}
	}
	if v, ok := raw["fromStep"]; ok {
		if err := json.Unmarshal(v, &b.FromStep); err != nil {
			return fmt.Errorf("unmarshal input binding 'fromStep': %w", err)
		}
	}
	if v, ok := raw["output"]; ok {
		if err := json.Unmarshal(v, &b.Output); err != nil {
			return fmt.Errorf("unmarshal input binding 'output': %w", err)
		}
	}
	if v, ok := raw["required"]; ok {
		if err := json.Unmarshal(v, &b.Required); err != nil {
			return fmt.Errorf("unmarshal input binding 'required': %w", err)
		}
	}
	if b.FromStep != "" {
		if _, hasPath := raw["path"]; hasPath {
			return fmt.Errorf("unmarshal input binding: 'path' is not valid with 'fromStep'; use the named 'output' port")
		}
	}

	return nil
}
