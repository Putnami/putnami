package workspace

import (
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	extproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
)

// ChangeImpactOptions widens the shared change→project mapping for callers that
// see file changes --impacted's git diff cannot express.
type ChangeImpactOptions struct {
	// WorkspaceInputPatterns are the glob patterns declared by task inputs scoped
	// `from: "workspace"` — lockfiles, root compiler/linter config. Those files sit
	// OUTSIDE every project root, so the path-prefix mapping attributes them to no
	// project at all, yet a change to one invalidates every project that may run
	// the task. When a changed file matches one of these patterns, EVERY project is
	// treated as directly affected.
	//
	// `--impacted` passes it empty: its root-file widening comes from each
	// provider's project-level watchedFiles answer. Callers that declare task input
	// patterns, such as watch, set it.
	WorkspaceInputPatterns []string

	// Tasks resolves a change onto the TASKS that read it. Nil keeps the
	// project-level mapping: a changed file claims its project whole and a
	// dependency edge reaches a dependent whole.
	Tasks TaskImpactIndex

	// UnchangedRuntimes names the in-workspace extension projects whose
	// runtime, prepared from this tree, is byte for byte the one the diff's
	// base prepares. Such an extension's runtime moved nothing its consumers
	// execute, so its extension-consumer edge does not fire for a runtime
	// input; the edge a confined manifest change fires still does. A seed is
	// never cut off: a changed file of the extension project itself may be
	// read at run time from the extension root, outside what it prepares. A
	// seed only moved pins claimed is (PinOnlySeeds): it changed no file.
	// The caller proves each entry; an extension it could not compare is
	// absent, and its edge fires as before.
	UnchangedRuntimes map[string]bool

	// PinSeeds are the tasks a moved extension pin re-keys, by project: the
	// tasks of an installed extension whose implementation digest differs
	// between the diff's base pin and the tree's, or, for a moved toolchain
	// pin, the tasks whose key holds that toolchain's identity. Each seeds its
	// project with those tasks, under ImpactSeedExtensionPin or
	// ImpactSeedToolchainPin, and propagates as
	// a changed file's claim on them does. A whole seed, or one with no tasks,
	// makes its project full: a caller without a task index cannot name them.
	// A pin moves no file a runtime is prepared from, so an in-workspace
	// extension only pins seed is no seed to UnchangedRuntimes: its runtime
	// comparison may still cut its consumer edge.
	PinSeeds []PinSeed

	// UnreachedRootFiles names, by changed workspace-root file, the projects
	// whose providers compared the change and found that it reaches no part
	// of the file they read. The file's root-watched-file claim on each of
	// them is dropped; its other claims stand. The caller proves each entry:
	// a project is named only when every provider that watches the file for it
	// answered, and none attributed the change to it.
	UnreachedRootFiles map[string]map[string]bool
}

// PinSeed is one project's share of a moved extension or toolchain pin.
type PinSeed struct {
	// Project is the seeded project's ID.
	Project string
	// File is the changed lock, workspace-relative, in slash form.
	File string
	// Extension names the extension whose pin moved.
	Extension string
	// Tasks are the task scopes of the extension the project may run whose
	// key the move re-keys, spelled as TaskImpactIndex spells them.
	Tasks []string
	// Whole makes the project full: every task of it re-keys, as when the
	// moved extension's probe may answer differently for it.
	Whole bool
	// Toolchain marks the seed of a moved toolchain pin
	// (ImpactSeedToolchainPin) rather than of a moved extension pin.
	Toolchain bool
}

// TaskImpactIndex answers the task-level questions the change→project pass asks
// of the extension manifests the model never loads.
//
// A task scope is a plan name: `<command>~<step>` for a pipeline step, the
// command alone for a command job with no pipeline. That is the spelling
// ScheduledJob.CommandName() and StepID() derive, the one the plan table
// prints, and the one the trace, `--verbose`, `impacted` and `why_impacted`
// report. Every answer is sorted and deduplicated, so one trace reads the same
// on every run.
//
// The index errs WIDE by construction, and an asymmetry is why:
// a task wrongly left out of an answer is a gate that never ran, while one
// wrongly left in costs a job that had nothing to do — and the cache serves it.
type TaskImpactIndex interface {
	// TasksReadingPath returns the tasks of a project whose declared inputs
	// select the workspace-relative path — the same declarations the cache
	// keys on — closed under the tasks that depend on them inside the project,
	// but for a task read there only because a dependent may run its command,
	// which claims itself alone. Empty means no action of the project reads
	// the file, and the file claims nothing there.
	TasksReadingPath(projectID, path string) []string

	// TasksReachedFrom returns the tasks a project runs because the listed
	// tasks of a project it reads moved: the ones whose step declares a `^`
	// reference to one of them, closed under the tasks that depend on those. A
	// nil list stands for every task of the source project.
	//
	// It names no project: which pairs of projects the `^` relation crosses, a
	// dependency edge or a contract edge, is the graph's business.
	TasksReachedFrom(tasks []string) []string

	// TasksReachedIn is TasksReachedFrom for one dependent project: a `^` step
	// reference or a `^command` dependency reaches it only when a command that
	// declares the reference may be planned there, so one stack's `^test`
	// carries no other stack's test step; the prerequisite of a `^command`
	// dependency travels on whatever the dependent plans. A closure scope
	// travels through every dependent, but claims its task and the tasks
	// after it only where a command that declares its closure port may be
	// planned. The walk asks it on every dependency and contract edge.
	TasksReachedIn(projectID string, tasks []string) []string

	// TasksBuildingRuntime returns the entries of tasks that may build what an
	// extension's consumers execute: every entry but one that only commands
	// of a checking kind declare, or a closure entry. A verification, a check
	// against criteria and a tally of diagnostics report on the project; none
	// of them produces the extension's runtime, even when a dependent's step
	// of the same command reads its output. A closure entry marks the files
	// the project's dependents read for a task of their own and builds
	// nothing in the project. An entry the index attributes to no command
	// stays.
	TasksBuildingRuntime(tasks []string) []string

	// TasksOfExtension returns every task an in-workspace extension project's
	// manifest declares, or nil when the project declares no extension
	// manifest. It is the extension-consumer scope said in the vocabulary
	// above.
	TasksOfExtension(extensionProjectID string) []string

	// TasksPlannedIn returns the entries of tasks, qualified as
	// TasksOfExtension qualifies them, that the planner may run in the
	// project: the ones a command of the extension declares and may plan
	// there. A command the workspace-once activation plans runs once for the
	// workspace whatever the selection, so its tasks are planned in no
	// project. An entry the index attributes to no command stays in the
	// answer. Empty means the extension runs none of the tasks in the project.
	TasksPlannedIn(projectID string, tasks []string) []string

	// TasksOfManifestChange answers a change to an in-workspace extension
	// project's own manifest at path. confined reports whether the change
	// stays inside task and step declarations. When it does, tasks lists the
	// steps whose declaration moved, the steps that reference a task whose
	// contract moved, added and removed ones included, and the tasks that
	// depend on those inside a project, qualified as TasksOfExtension
	// qualifies them. confined is false when anything else in the manifest
	// moved, or when the content the change started from cannot be read: the
	// extension then stays whole, and its consumers take every task.
	TasksOfManifestChange(extensionProjectID, path string) (tasks []string, confined bool)

	// ReadsAsExtensionRuntime reports whether a path is part of an
	// in-workspace extension's runtime — built or embedded into the binary its
	// consumers execute — rather than an input of one of its own tasks. Such a
	// path keeps the extension project whole, as its manifest does.
	ReadsAsExtensionRuntime(projectID, path string) bool
}

// ProjectsForChangedFiles maps a set of changed workspace-relative paths onto
// every project that must rebuild: for each path the nearest project whose
// directory holds it, plus every project that claims it as an asset, as a
// declared file input, or as a scope config it inherits from, plus, with a
// task index, every enclosing project whose tasks read it, optionally
// widened by workspace-scoped task inputs, then propagated through the graph's
// impact edges to their transitive dependents.
//
// It is the ONE change→project calculation in the CLI. `--impacted` reaches it
// through ImpactedProjectsWithBaseline (git diff → here) and the watch loop
// reaches it directly (file watcher → here), so a fix to the mapping cannot land
// on one surface and miss the other. Results are ordered by ws.Projects, so the
// map iteration inside stays invisible to callers.
func ProjectsForChangedFiles(ws *Workspace, changedFiles []string, opts ChangeImpactOptions) []*Project {
	projects, _ := ChangeImpact(ws, changedFiles, opts)
	return projects
}

// ChangeImpact is ProjectsForChangedFiles plus the evidence ImpactedSelection
// reports: the changed workspace-root paths that reached no project. Both come
// out of ONE pass over the diff, so the explanation cannot describe a different
// mapping than the one that produced the selection.
func ChangeImpact(ws *Workspace, changedFiles []string, opts ChangeImpactOptions) ([]*Project, []string) {
	r := TraceChangeImpact(ws, changedFiles, opts)
	return r.Projects, r.UnownedRootFiles
}

// dropUnreachedRootFileClaims removes each root-watched-file claim the
// providers proved reaches nothing the project reads, and the projects left
// with no claim.
func dropUnreachedRootFileClaims(seeds map[string][]ImpactSeed, unreached map[string]map[string]bool) {
	if len(unreached) == 0 {
		return
	}
	for id, claims := range seeds {
		kept := slices.DeleteFunc(claims, func(claim ImpactSeed) bool {
			return claim.Kind == ImpactSeedRootWatchedFile && unreached[claim.File][id]
		})
		if len(kept) == 0 {
			delete(seeds, id)
			continue
		}
		seeds[id] = kept
	}
}

// ImpactEdgeKind names the relation that put a project into the impacted set.
type ImpactEdgeKind string

const (
	// Seed kinds: a changed file's direct claim on a project (classifyChangedPaths).

	// ImpactSeedPathOwner is the project or asset path that contains the file;
	// Via is that path.
	ImpactSeedPathOwner ImpactEdgeKind = "path-owner"
	// ImpactSeedRootWatchedFile is a provider's per-project watchedFiles answer
	// claiming a workspace-root entry; Via is the claimed entry.
	ImpactSeedRootWatchedFile ImpactEdgeKind = "root-watched-file"
	// ImpactSeedDeclaredInput is an `options.<layer>.filePatterns` set that
	// selected the file; Via is that set, joined by one space.
	ImpactSeedDeclaredInput ImpactEdgeKind = "declared-input"
	// ImpactSeedWorkspaceInput is a ChangeImpactOptions.WorkspaceInputPatterns
	// entry that matched; Via is that pattern.
	ImpactSeedWorkspaceInput ImpactEdgeKind = "workspace-input"
	// ImpactSeedScopeConfig is a scope's putnami.json the project inherits its
	// tags, extensions or name pattern from (Project.Scope.ConfigPaths); Via is
	// the scope directory.
	ImpactSeedScopeConfig ImpactEdgeKind = "scope-config"
	// ImpactSeedEnclosingProject is a project whose directory holds the
	// nearest owner of the file: the file lies in a project nested in it. It
	// claims only the tasks of the enclosing project whose inputs select the
	// file, and nothing without a task index; Via is the enclosing project's
	// directory.
	ImpactSeedEnclosingProject ImpactEdgeKind = "enclosing-project"
	// ImpactSeedExtensionPin is a moved pin of an installed extension whose
	// implementation digest moved for tasks the project may run
	// (ChangeImpactOptions.PinSeeds); File is the lock, Via the extension.
	ImpactSeedExtensionPin ImpactEdgeKind = "extension-pin"
	// ImpactSeedToolchainPin is a moved toolchain pin whose identity the
	// keys of tasks the project may run hold, read from the toolchains each
	// task declares (ChangeImpactOptions.PinSeeds); File is the lock, Via
	// the extension that declares them.
	ImpactSeedToolchainPin ImpactEdgeKind = "toolchain-pin"

	// Edge kinds: how propagateImpact reached a project from one already in the set.

	// ImpactEdgeDependency is a declared or provider-derived dependency
	// (ws.Graph.ImpactDependentsOf). An activated scope's implicit include
	// edge is not one: it orders the schedule and carries no impact,
	// so it never names a reason here.
	ImpactEdgeDependency ImpactEdgeKind = "dependency"
	// ImpactEdgeExtensionConsumer is an impact-only extension-consumer edge from
	// extensionConsumerIndex. It leaves an extension whose runtime the change
	// rebuilt, and reaches a consumer for every task of that extension; or it
	// leaves an extension whose manifest moved only task and step
	// declarations, and reaches a consumer for those tasks. The consumer is
	// task-scoped (ImpactTrace.Scopes), and nothing propagates out of it.
	ImpactEdgeExtensionConsumer ImpactEdgeKind = "extension-consumer"
	// ImpactEdgeContract is the derived edge from a provider to a generated
	// client of its contract (DependencyGraph.contractClientsOf). The contract
	// is the client's whole provider-side input, so a change reaches the
	// client over this edge only when it moved the provider's COMMITTED
	// contract (Project.ContractPath is one of the changed files); an
	// implementation-only change of the provider leaves every client alone.
	// A provider change that would move the contract without committing it
	// fails the provider's own drift check, and a regenerated client's files
	// seed the client directly. When the edge fires, it reaches the client's
	// tasks the way a dependency edge does: the client's `^` step references
	// resolved against the provider. ImpactReach, which asks about a change to
	// the provider as a whole, fires it unconditionally.
	ImpactEdgeContract ImpactEdgeKind = "contract"
)

// ImpactSeed is one changed file's claim on a project, before propagation.
type ImpactSeed struct {
	// File is the changed path, workspace-relative, as classifyChangedPaths
	// cleaned it, in slash form on every host.
	File string
	// Kind is one of the six seed kinds.
	Kind ImpactEdgeKind
	// Via is the path, watched entry, pattern set, or scope directory that made
	// the claim. A path or directory is in slash form on every host; a pattern
	// set keeps the form it was authored in.
	Via string
}

// ImpactEdge is the edge the walk crossed when it reached a project in the
// state the project ended in: the edge that made it FULL when any did — a
// project that runs everything names the reason it does — and the first edge
// that reached it at all otherwise. A project's scope can still grow after
// that edge through another one; the scope is the union, and Scopes is where
// it is read.
type ImpactEdge struct {
	// From is a project ID already in the set.
	From string
	// Kind is one of the three edge kinds.
	Kind ImpactEdgeKind
	// Via is the changed file the edge rests on, workspace-relative, in slash
	// form. On a contract edge a change fired, it is the provider's committed
	// contract that changed. On an extension-consumer edge, Cause says what it
	// is. It is empty on a dependency edge, and on an edge ImpactReach
	// crossed, which names no changed file.
	Via string
	// ContractSHA256 is, beside Via, the sha256 of that contract as the
	// workspace loaded it (Project.ContractSHA256): the digest a client
	// regenerated from it records.
	ContractSHA256 string
	// Cause is present beside Via on an extension-consumer edge, and names
	// what the edge carries.
	Cause ImpactEdgeCause
}

// ImpactEdgeCause names why an extension-consumer edge fired, and so which
// tasks of the extension it carries.
type ImpactEdgeCause string

const (
	// ImpactCauseRuntimeInput is an extension whose runtime moved: the
	// extension is whole, or the tasks it runs reach a dependent's task. The
	// edge carries every task of the extension. Via is the changed file the
	// walk traced to that runtime: the claim that made the extension whole,
	// else the first claim or edge that gave it a task to carry.
	ImpactCauseRuntimeInput ImpactEdgeCause = "runtime-input"
	// ImpactCauseTaskDeclaration is an extension whose manifest moved task
	// and step declarations and nothing else, while its runtime did not move.
	// The edge carries the tasks whose declaration moved. Via is the manifest.
	ImpactCauseTaskDeclaration ImpactEdgeCause = "task-declaration"
)

// ImpactTrace explains one change-to-project mapping. Every selected project
// has an entry in exactly one of Seeds and Edges: a project with seeds has no
// edge.
type ImpactTrace struct {
	// Seeds maps a project ID to the claims that seeded it, in changedFiles
	// order.
	Seeds map[string][]ImpactSeed
	// Edges maps a propagated project ID to the edge that reached it (ImpactEdge).
	Edges map[string]ImpactEdge
	// Scopes maps a task-scoped project ID to the sorted tasks of it that the
	// change reaches (TaskImpactIndex names the spelling). A project absent
	// from Scopes is fully impacted: every task of every command runs. A
	// present one runs the listed tasks and what those depend on, and nothing
	// else.
	//
	// Without a TaskImpactIndex the entries are the extension project IDs of
	// the extension-consumer scope instead — the same relation at
	// project resolution. The two spellings never collide: a project ID starts
	// with "/" and a task scope never does.
	Scopes map[string][]string
	// RuntimeEdges are, sorted, the extension projects whose runtime fired an
	// extension-consumer edge: the extensions whose consumers run their tasks
	// because a runtime input moved. A caller that compares runtimes
	// (ChangeImpactOptions.UnchangedRuntimes) needs to ask about these alone.
	RuntimeEdges []string
}

// ScopeOf returns the tasks a task-scoped project is limited to, or nil for a
// fully impacted (or unknown) project.
func (t ImpactTrace) ScopeOf(id string) []string {
	return t.Scopes[id]
}

// ImpactStep is one hop of a path through the trace. Kind is "" on the first
// step, which is a seed.
type ImpactStep struct {
	Project string
	Kind    ImpactEdgeKind
}

// PathTo walks Edges back from id to a seed and returns the hops seed-first.
// Nil when id is not in the trace.
func (t ImpactTrace) PathTo(id string) []ImpactStep {
	var reversed []ImpactStep
	seen := make(map[string]bool)
	for current := id; ; {
		if seen[current] {
			return nil
		}
		seen[current] = true
		if _, seeded := t.Seeds[current]; seeded {
			reversed = append(reversed, ImpactStep{Project: current})
			break
		}
		edge, ok := t.Edges[current]
		if !ok {
			return nil
		}
		reversed = append(reversed, ImpactStep{Project: current, Kind: edge.Kind})
		current = edge.From
	}
	path := make([]ImpactStep, len(reversed))
	for i, step := range reversed {
		path[len(reversed)-1-i] = step
	}
	return path
}

// ImpactResult is ChangeImpact's full answer.
type ImpactResult struct {
	// Projects is the impacted set, ordered by ws.Projects.
	Projects []*Project
	// UnownedRootFiles are the changed workspace-root paths that reached no
	// project, sorted and deduplicated.
	UnownedRootFiles []string
	// Trace explains every entry of Projects.
	Trace ImpactTrace
}

// TraceChangeImpact is the one change-to-project pass. ChangeImpact and
// ProjectsForChangedFiles are projections of it.
//
// It keeps the evidence the pass computes anyway: which file claimed which
// project and how, and which edge first reached each propagated project. An
// earlier version of the pass threw both away, so an operator watching `--impacted` select
// 106 of 111 projects had no surface that said why, and the path
// query answered from a narrower graph than the one that had selected them.
func TraceChangeImpact(ws *Workspace, changedFiles []string, opts ChangeImpactOptions) ImpactResult {
	if ws == nil || len(changedFiles) == 0 {
		return ImpactResult{}
	}

	seeds, unownedRootFiles := classifyChangedPaths(ws, changedFiles, ownershipIncludingDeclaredInputs)
	dropUnreachedRootFileClaims(seeds, opts.UnreachedRootFiles)
	if file, pattern, ok := firstMatchingFilePattern(changedFiles, opts.WorkspaceInputPatterns); ok {
		for _, p := range ws.Projects {
			seeds[p.ID] = append(seeds[p.ID], ImpactSeed{File: filepath.ToSlash(file), Kind: ImpactSeedWorkspaceInput, Via: pattern})
		}
		// A caller that declared these patterns HAS an answer for a
		// workspace-root change, so nothing here went unclaimed. Reporting the
		// paths anyway would describe a mapping this call did not perform.
		unownedRootFiles = nil
	}

	// Propagate through dependency edges AND extension-consumer edges together.
	// The extension edges are impact-only: they exist here and nowhere else, so
	// they widen selection without touching scheduling order.
	// They widen to a consumer's tasks of that extension only.
	//
	// The seeds are enqueued in ws.Projects order, never map order: two seeds
	// that reach one project at the same depth must record the same parent on
	// every run, or the trace would name a different edge each time it is read.
	consumers := extensionConsumerIndex(ws)
	seeds, seedScopes := scopeSeedsToTasks(ws, opts.Tasks, consumers, seeds)
	addPinSeeds(ws, opts.Tasks, opts.PinSeeds, seeds, seedScopes)
	directIDs := make([]string, 0, len(seeds))
	for _, p := range ws.Projects {
		if _, seeded := seeds[p.ID]; seeded {
			directIDs = append(directIDs, p.ID)
		}
	}
	affectedSet, edges, scopes, runtimeEdges := propagateImpact(ws, opts.Tasks, consumers, directIDs, seedScopes,
		movedContracts(ws, changedFiles), opts.UnchangedRuntimes, PinOnlySeeds(seeds))

	result := make([]*Project, 0)
	for _, p := range ws.Projects {
		if affectedSet[p.ID] {
			result = append(result, p)
		}
	}

	return ImpactResult{
		Projects:         result,
		UnownedRootFiles: unownedRootFiles,
		Trace:            ImpactTrace{Seeds: seeds, Edges: edges, Scopes: scopes, RuntimeEdges: runtimeEdges},
	}
}

// addPinSeeds merges the seeds of moved extension pins into the task-scoped
// seeds: each claims its tasks, which propagate as a changed file's claim on
// them does, without counting toward an in-workspace extension's runtime
// (addReaders). A whole seed, or one without a task index or without tasks,
// makes the project full. A project only pins seed stays comparable
// (pinOnlySeeds): a pin moves no file a runtime is prepared from.
func addPinSeeds(
	ws *Workspace,
	index TaskImpactIndex,
	pins []PinSeed,
	seeds map[string][]ImpactSeed,
	scopes map[string]*impactScope,
) {
	for _, pin := range pins {
		if ws.ProjectByID(pin.Project) == nil {
			continue
		}
		scope := scopes[pin.Project]
		if scope == nil {
			scope = &impactScope{}
			scopes[pin.Project] = scope
		}
		if index == nil || pin.Whole || len(pin.Tasks) == 0 {
			scope.makeFullBy(pin.File)
		} else {
			scope.addReaders(pin.Tasks)
		}
		kind := ImpactSeedExtensionPin
		if pin.Toolchain {
			kind = ImpactSeedToolchainPin
		}
		seeds[pin.Project] = append(seeds[pin.Project], ImpactSeed{File: pin.File, Kind: kind, Via: pin.Extension})
	}
}

// PinOnlySeeds returns the projects of seeds whose every claim is a moved
// extension or toolchain pin (ImpactSeedExtensionPin, ImpactSeedToolchainPin).
// Such a project is a seed whose runtime comparison counts: a pin moves no
// file a runtime is prepared from, and that comparison holds the toolchains
// the runtime is prepared with.
func PinOnlySeeds(seeds map[string][]ImpactSeed) map[string]bool {
	var only map[string]bool
	for id, claims := range seeds {
		if len(claims) == 0 || slices.ContainsFunc(claims, func(claim ImpactSeed) bool {
			return claim.Kind != ImpactSeedExtensionPin && claim.Kind != ImpactSeedToolchainPin
		}) {
			continue
		}
		if only == nil {
			only = make(map[string]bool)
		}
		only[id] = true
	}
	return only
}

// ImpactReach is the closure a change to one project reaches, with the scope
// of every project in it: the same propagation TraceChangeImpact runs, seeded
// with from alone and fully. Empty when from is unknown.
//
// It is what `why_impacted` answers from. Sharing the one propagation with
// `impacted`, rather than a second walk over the same edges, is what makes the
// two tools agree on the reach AND on the scope by construction, except for
// the extension-consumer edges a selection cuts off because a runtime is
// unchanged (ChangeImpactOptions.UnchangedRuntimes): a reach has no diff to
// compare runtimes against, so it keeps them.
func ImpactReach(ws *Workspace, from string) ImpactResult {
	return ImpactReachWithTasks(ws, from, nil)
}

// ImpactReachWithTasks is ImpactReach resolved onto tasks: the seed runs every
// task of `from`, which is what "a change to this project" means when the
// caller names a project instead of a file, and every project the walk reaches
// carries the tasks that change reaches. A change to a project as a whole
// includes its committed contract, so every contract edge the walk meets
// fires, and names no file.
func ImpactReachWithTasks(ws *Workspace, from string, index TaskImpactIndex) ImpactResult {
	if ws == nil || ws.ProjectByID(from) == nil {
		return ImpactResult{}
	}
	affected, edges, scopes, runtimeEdges := propagateImpact(ws, index, extensionConsumerIndex(ws), []string{from}, nil,
		contractMoves{every: true}, nil, nil)
	result := make([]*Project, 0, len(affected))
	for _, p := range ws.Projects {
		if affected[p.ID] {
			result = append(result, p)
		}
	}
	return ImpactResult{
		Projects: result,
		Trace:    ImpactTrace{Seeds: map[string][]ImpactSeed{from: nil}, Edges: edges, Scopes: scopes, RuntimeEdges: runtimeEdges},
	}
}

// ImpactPath returns the path ImpactReach's trace records from one project to
// another, with each hop's kind. [{from, ""}] when from == to; nil when either
// project is unknown or no path exists.
func ImpactPath(ws *Workspace, from, to string) []ImpactStep {
	return impactPathWithTasks(ws, from, to, nil)
}

// impactPathWithTasks is ImpactPath over the task-level reach.
func impactPathWithTasks(ws *Workspace, from, to string, index TaskImpactIndex) []ImpactStep {
	if ws == nil || ws.ProjectByID(to) == nil {
		return nil
	}
	return ImpactReachWithTasks(ws, from, index).Trace.PathTo(to)
}

// impactScope is one project's place in the closure: full means every task of
// every command runs, tasks the set that does. A scope only ever grows and full
// is its top, which is what makes the walk below a terminating fixpoint rather
// than a breadth-first pass that has to get the order right.
type impactScope struct {
	full  bool
	tasks map[string]bool
	// runtimeTasks are the tasks of tasks that a claim or an edge added, as
	// opposed to the tasks that read a manifest whose change stayed inside
	// task and step declarations. Only they decide whether an extension's
	// runtime moved: such a manifest is no runtime input
	// (TaskImpactIndex.ReadsAsExtensionRuntime keeps one that is whole).
	runtimeTasks map[string]bool
	// toolTasks are the tasks an extension-consumer edge added: the project
	// runs them because the tool that executes them moved, not because
	// anything the project reads changed. They are part of its scope and
	// nothing propagates out of them — an approximation the cache key catches.
	toolTasks map[string]bool
	// declared are, on an extension project, the qualified tasks whose
	// declaration a confined change to its manifest moved
	// (TaskImpactIndex.TasksOfManifestChange). The extension-consumer edge
	// carries them when the runtime did not move. They are in toolTasks too,
	// because an extension that runs under itself runs them on itself; on
	// another extension project they name no job.
	declared map[string]bool
	// declaredBy is the manifest whose confined change the project claimed.
	declaredBy string
	// cause is the changed file the walk traces the project's runtime to: the
	// claim that made it full, else the first claim whose tasks that may build
	// a runtime (TaskImpactIndex.TasksBuildingRuntime) reach a dependent's
	// task, else the cause of the project whose edge first reached it. The
	// runtime extension-consumer edge names it, so a file only checking tasks
	// read is never named.
	cause string
}

// mark identifies the size of what a scope PROPAGATES: -1 for full, the task
// count otherwise, and 0 for a project no edge has reached that way. Because a
// scope only grows, a mark that repeats means nothing new to propagate.
func (s *impactScope) mark() int {
	if s == nil {
		return 0
	}
	if s.full {
		return -1
	}
	return len(s.tasks)
}

// selected reports whether the project is in the impacted set at all, tool
// tasks included.
func (s *impactScope) selected() bool {
	return s != nil && (s.full || len(s.tasks) > 0 || len(s.toolTasks) > 0)
}

// source is the task list to propagate out of this project: nil for a full
// project, which TaskImpactIndex reads as "every task".
func (s *impactScope) source() []string {
	if s == nil || s.full {
		return nil
	}
	return sortedKeys(s.tasks)
}

// scope is everything the project runs: what it propagates plus what a
// rebuilt tool runs on it.
func (s *impactScope) scope() []string {
	if s == nil || s.full {
		return nil
	}
	merged := make(map[string]bool, len(s.tasks)+len(s.toolTasks))
	for task := range s.tasks {
		merged[task] = true
	}
	for task := range s.toolTasks {
		merged[task] = true
	}
	return sortedKeys(merged)
}

func (s *impactScope) makeFull() {
	s.full = true
	s.tasks = nil
	s.runtimeTasks = nil
	s.toolTasks = nil
	s.declared = nil
	s.declaredBy = ""
}

// makeFullBy makes the scope full and names the file that did it as its
// cause, unless it was full already.
func (s *impactScope) makeFullBy(file string) {
	if !s.full || s.cause == "" {
		s.cause = file
	}
	s.makeFull()
}

// declare records a confined change of the project's own manifest and the
// tasks it moved: the extension runs them on itself, and its consumer edge
// carries them.
func (s *impactScope) declare(tasks []string, manifest string) {
	if s.full {
		return
	}
	if s.declaredBy == "" {
		s.declaredBy = manifest
	}
	s.addTool(tasks)
	for _, task := range tasks {
		if task == "" {
			continue
		}
		if s.declared == nil {
			s.declared = make(map[string]bool, len(tasks))
		}
		s.declared[task] = true
	}
}

// add merges tasks a claim or an edge reached; they count toward the runtime.
func (s *impactScope) add(tasks []string) {
	s.merge(tasks, true)
}

// addReaders merges the tasks that read a manifest whose change stayed inside
// task and step declarations; they propagate, and leave the runtime alone.
func (s *impactScope) addReaders(tasks []string) {
	s.merge(tasks, false)
}

func (s *impactScope) merge(tasks []string, runtime bool) {
	if s.full {
		return
	}
	if s.tasks == nil {
		s.tasks = make(map[string]bool, len(tasks))
	}
	if runtime && s.runtimeTasks == nil {
		s.runtimeTasks = make(map[string]bool, len(tasks))
	}
	for _, task := range tasks {
		if task == "" {
			continue
		}
		s.tasks[task] = true
		if runtime {
			s.runtimeTasks[task] = true
		}
	}
}

// carriedCause is the file a project hands its dependents as their cause: its
// own, else the manifest whose readers it propagates.
func (s *impactScope) carriedCause() string {
	if s.cause != "" {
		return s.cause
	}
	return s.declaredBy
}

func (s *impactScope) addTool(tasks []string) {
	if s.full {
		return
	}
	if s.toolTasks == nil {
		s.toolTasks = make(map[string]bool, len(tasks))
	}
	for _, task := range tasks {
		if task != "" {
			s.toolTasks[task] = true
		}
	}
}

func sortedKeys(set map[string]bool) []string {
	list := make([]string, 0, len(set))
	for key := range set {
		list = append(list, key)
	}
	sort.Strings(list)
	return list
}

// scopeSeedsToTasks resolves each changed file's claim on a project onto the
// TASKS of that project which read the file, and drops the claims no task
// reads.
//
// The claim kinds are not equivalent, and which ones the index may narrow is
// the whole decision:
//
//   - path-owner and declared-input NAME A FILE that some task either declares
//     as an input or does not. The index's answer is authoritative, empty
//     included: a `.md` no task reads claims nothing, and its project is not
//     selected.
//   - root-watched-file is a provider's project-level answer over a
//     workspace-root entry. The index narrows it when it can attribute the file
//     to tasks — a `from: "workspace"` input declares exactly these paths — and
//     the project stays full when it cannot.
//   - enclosing-project names a file of a project nested in the claimant. The
//     index's answer is authoritative, as for a path owner: an enclosing
//     project holds the file only because a deeper project does, so it runs
//     the tasks whose inputs select the file — a `from: "project"` pattern
//     that reaches below the nested project's root, an input selector such as
//     a project decision's glob. One more declaration reads it: an
//     in-workspace extension's `runtime.prepare.inputs`, whose digest walks
//     the extension root nested projects included, keeps the extension whole
//     as for its own runtime file. The fallback that keeps an extension whole
//     for a file no task reads does not apply: the file is none of its own.
//     Without an index the claim is dropped: no task can be shown to read the
//     file, and the nearest owner alone keeps the project-level answer.
//   - scope-config and workspace-input keep the project full. A scope's
//     putnami.json decides which extensions apply and which tags fire, so it
//     changes which tasks EXIST rather than what one of them reads; a
//     workspace-input pattern is the caller's own coarse claim over every
//     project.
//
// An in-workspace extension project is the last full case, and for the same
// reason. A file of it no task declares may be the RUNTIME its consumers
// execute — a shell entrypoint, a bundled script — which is not the extension's
// own input but is every consumer's tool, and it keeps the extension whole,
// exactly as an implementation change does. A file of the extension some task
// does read is attributed normally, so a `_test.go` inside it still re-runs its
// tests alone.
//
// Its own putnami.extension.json is the declaration every consumer's jobs are
// planned from, and the index decides how much of it moved
// (TaskImpactIndex.TasksOfManifestChange). A change that stays inside task and
// step declarations moves those tasks, on the extension and through its
// consumer edge, and the tasks that read the manifest run as for any file. Any
// other change keeps the extension whole, as does an extension no `extensions`
// list names, whose consumers reach it as a package dependency.
//
// A file wsproto.IsNamedOnlyInput reports, putnami.verdict-policy.json, is
// read by the CI plane and by no build. Every pattern the index and the claims
// match leaves it out unless the pattern names it, so it claims only the tasks
// whose input names it. Owning it keeps no project whole, an extension project
// included. A declaration that names it still keeps a project whole as for any
// file: an extension's runtime input, a workspace-input pattern, or a
// provider's root-watched-file answer, which names its path exactly.
//
// Each scope also names its cause (impactScope.cause), which the
// extension-consumer edge reports. Without an index every seed is full, and its
// cause is its first claim. An enclosing-project claim, and a path-owner claim
// on a file only a naming pattern reads, are dropped first: without an index
// no task can be shown to read the file.
func scopeSeedsToTasks(
	ws *Workspace,
	index TaskImpactIndex,
	consumers map[string][]string,
	seeds map[string][]ImpactSeed,
) (map[string][]ImpactSeed, map[string]*impactScope) {
	if index == nil {
		kept := make(map[string][]ImpactSeed, len(seeds))
		scopes := make(map[string]*impactScope, len(seeds))
		for id, claims := range seeds {
			named := slices.DeleteFunc(slices.Clone(claims), func(claim ImpactSeed) bool {
				return claim.Kind == ImpactSeedEnclosingProject || ownsNamedOnlyInput(claim)
			})
			if len(named) == 0 {
				continue
			}
			scope := &impactScope{}
			scope.makeFullBy(named[0].File)
			kept[id] = named
			scopes[id] = scope
		}
		return kept, scopes
	}
	kept := make(map[string][]ImpactSeed, len(seeds))
	scopes := make(map[string]*impactScope, len(seeds))
	for _, p := range ws.Projects {
		claims, seeded := seeds[p.ID]
		if !seeded {
			continue
		}
		scope := &impactScope{}
		var keptClaims []ImpactSeed
		for _, claim := range claims {
			if !claimTasks(index, consumers, p, claim, scope) {
				continue
			}
			keptClaims = append(keptClaims, claim)
		}
		if len(keptClaims) == 0 {
			continue
		}
		kept[p.ID] = keptClaims
		scopes[p.ID] = scope
	}
	return kept, scopes
}

// claimTasks merges one claim into a project's seed scope and reports whether
// the claim reached anything. The kind decides whether an index answer of
// "nothing" means "no action reads this" or "this claim is not a task
// declaration"; scopeSeedsToTasks states which is which.
func claimTasks(
	index TaskImpactIndex,
	consumers map[string][]string,
	p *Project,
	claim ImpactSeed,
	scope *impactScope,
) bool {
	if claim.Kind == ImpactSeedEnclosingProject && !index.ReadsAsExtensionRuntime(p.ID, claim.File) {
		return claimReaders(index, p, claim, scope)
	}
	if claim.Kind == ImpactSeedScopeConfig || claim.Kind == ImpactSeedWorkspaceInput ||
		index.ReadsAsExtensionRuntime(p.ID, claim.File) {
		scope.makeFullBy(claim.File)
		return true
	}
	if isExtensionManifestOf(p, claim.File) {
		return claimManifest(index, consumers, p, claim, scope)
	}
	if claimReaders(index, p, claim, scope) {
		return true
	}
	if claim.Kind == ImpactSeedRootWatchedFile {
		scope.makeFullBy(claim.File)
		return true
	}
	// A file only a naming pattern reads claimed no task above, so nothing of
	// the project reads it, whatever the project is.
	if !isExtensionProject(p, consumers) || wsproto.IsNamedOnlyInput(claim.File) {
		return false
	}
	scope.makeFullBy(claim.File)
	return true
}

// claimReaders merges the tasks of a project whose declared inputs select the
// claimed file, and reports whether there were any.
func claimReaders(index TaskImpactIndex, p *Project, claim ImpactSeed, scope *impactScope) bool {
	tasks := index.TasksReadingPath(p.ID, claim.File)
	if len(tasks) == 0 {
		return false
	}
	scope.add(tasks)
	if scope.cause == "" && !scope.full && len(index.TasksReachedFrom(index.TasksBuildingRuntime(tasks))) > 0 {
		scope.cause = claim.File
	}
	return true
}

// ownsNamedOnlyInput reports whether a claim is a path owner's claim on a file
// wsproto.IsNamedOnlyInput reports. Owning such a file says nothing about which
// task reads it.
func ownsNamedOnlyInput(claim ImpactSeed) bool {
	return claim.Kind == ImpactSeedPathOwner && wsproto.IsNamedOnlyInput(claim.File)
}

// claimManifest merges a change to a project's own extension manifest. On an
// extension some `extensions` list names, a change the index confines to task
// and step declarations runs the tasks it moved and the tasks that read the
// manifest, and reports false when there are none. Any other change keeps the
// project whole.
func claimManifest(
	index TaskImpactIndex,
	consumers map[string][]string,
	p *Project,
	claim ImpactSeed,
	scope *impactScope,
) bool {
	if isExtensionProject(p, consumers) {
		if moved, confined := index.TasksOfManifestChange(p.ID, claim.File); confined {
			readers := index.TasksReadingPath(p.ID, claim.File)
			if len(readers) == 0 && len(moved) == 0 {
				return false
			}
			scope.addReaders(readers)
			scope.declare(moved, claim.File)
			return true
		}
	}
	scope.makeFullBy(claim.File)
	return true
}

// isExtensionProject reports whether a project is an in-workspace extension
// SOME project or the workspace document names in its `extensions` list. The
// consumer index's keys are exactly those projects, so the relation is read off
// the index the walk already built.
//
// It is deliberately not the answer to "does this project carry an extension
// manifest": an extension delivered as an ordinary package DEPENDENCY — the
// hook-only TypeScript extensions are the shape — is named in no `extensions`
// list and is absent here. isExtensionManifestOf is the one caller that must
// not inherit that blind spot.
func isExtensionProject(p *Project, consumers map[string][]string) bool {
	_, isExtension := consumers[p.ID]
	return isExtension
}

// isExtensionManifestOf reports whether a changed path is a project's own
// extension manifest.
//
// It asks the FILE, not the consumer index. A putnami.extension.json is the
// declaration every consumer's jobs are planned from — its hooks, its tasks,
// its cache contracts. Deriving "is an extension" from the consumer index here
// would miss every extension a consumer reaches as a package dependency rather
// than through an `extensions` entry: changing such a manifest's preBuild hook
// would then select the declaring project alone and no project that RUNS the
// hook, which is a gate that never ran. claimManifest keeps such a project
// whole.
func isExtensionManifestOf(p *Project, file string) bool {
	return filepath.Base(file) == extproto.ManifestFilename &&
		cleanIndexPath(filepath.Dir(file)) == cleanIndexPath(p.Path)
}

// propagateImpact returns the closure of seed project IDs under the union of
// three reverse-edge families — the dependency graph's impact dependents (its
// dependents minus the implicit include→scope-self ordering edges), the
// derived contract edges from a provider to the generated clients of its
// contract, and the impact-only extension-consumer edges from
// extensionConsumerIndex — with every project in the closure carrying the TASKS
// of it the change reaches.
//
// Selection is task-level. A seed carries the tasks that read the
// changed file; a dependency or contract edge carries into the dependent the
// tasks whose `^` step reference names one of the tasks the source runs, and
// carries nothing when none does. A seeded `test` therefore reaches no
// dependent — no manifest declares `^test` — while a seeded `describe` reaches
// every importer's `describe` and what sits behind it. FULL — every task of
// every command runs — is a SEED state only: it is what a seed whose claim the
// index could not attribute gets, and such a project carries across its edges
// what every one of its tasks would carry. Full dominates, and a project
// reached twice takes the UNION of what reached it.
//
// A contract edge fires only out of a provider listed in moved, the providers
// whose committed contract is one of the changed files: the
// contract is the client's whole provider-side input, so an implementation
// change of the provider reaches no client. moved.every fires every contract
// edge with no evidence, which is ImpactReach's question about a change to a
// project as a whole; the zero value fires none.
//
// The extension-consumer edge carries what the change moved in the tool a
// consumer runs. An extension whose runtime the change moved hands every
// consumer every task it declares and may run in that consumer
// (TaskImpactIndex.TasksPlannedIn); a consumer it may run none in is not
// reached. Whether the runtime moved is the question
// `^` already answers: the extension is full, or the tasks a claim or an edge
// gave it, those a checking command alone does not declare, reach a
// dependent's task at all. A `_test.go` inside an extension
// therefore re-runs that extension's tests and nothing else in the workspace,
// while one byte of its implementation re-runs that extension's tasks on every
// consumer, and the edge names the changed file it traced that runtime to. An
// extension whose manifest moved task and step declarations alone hands every
// consumer the tasks whose declaration moved, and the edge names the manifest.
// Nothing propagates out of the tasks the edge added: the consumer's own
// sources did not change, an approximation the cache key catches.
//
// Without a TaskImpactIndex the walk is project-level: a seed is full, a
// dependency or contract edge makes a dependent full, and an extension-consumer
// edge scopes a consumer to the extension project IDs that reached it.
//
// The second result names, for every non-seed project in the closure, the edge
// that reached it; the third lists, for every task-scoped project, its sorted
// tasks; the fourth names the extensions whose runtime fired an
// extension-consumer edge. The walk is a fixpoint over a queue seeded in ws.Projects order and
// grown in graph order, and a scope only grows, so both are deterministic.
func propagateImpact(
	ws *Workspace,
	index TaskImpactIndex,
	consumers map[string][]string,
	seedIDs []string,
	seedScopes map[string]*impactScope,
	moved contractMoves,
	unchangedRuntimes map[string]bool,
	pinOnlySeeds map[string]bool,
) (map[string]bool, map[string]ImpactEdge, map[string][]string, []string) {
	w := impactWalk{
		ws:                ws,
		index:             index,
		consumers:         consumers,
		moved:             moved,
		unchangedRuntimes: unchangedRuntimes,
		pinOnlySeeds:      pinOnlySeeds,
		runtimeFired:      make(map[string]bool),
		seed:              make(map[string]bool, len(seedIDs)),
		state:             make(map[string]*impactScope, len(seedIDs)),
		edges:             make(map[string]ImpactEdge),
		propagated:        make(map[string]int),
		queue:             append([]string(nil), seedIDs...),
	}
	for _, id := range seedIDs {
		w.seed[id] = true
		if scope := seedScopes[id]; scope != nil {
			w.state[id] = scope
			continue
		}
		w.state[id] = &impactScope{full: true}
	}
	w.run()

	affected := make(map[string]bool, len(w.state))
	scopes := make(map[string][]string, len(w.state))
	for id, scope := range w.state {
		if !scope.selected() {
			continue
		}
		affected[id] = true
		if !scope.full {
			scopes[id] = scope.scope()
		}
	}
	return affected, w.edges, scopes, sortedKeys(w.runtimeFired)
}

// impactWalk is propagateImpact's working state: the queue, the scopes and the
// edges every edge family reads and writes.
type impactWalk struct {
	ws        *Workspace
	index     TaskImpactIndex
	consumers map[string][]string
	// moved gates the contract edge; propagateImpact states the rule.
	moved contractMoves
	// unchangedRuntimes cuts off the runtime extension-consumer edge of the
	// extensions ChangeImpactOptions.UnchangedRuntimes names.
	unchangedRuntimes map[string]bool
	// runtimeFired collects the extensions whose runtime fired an
	// extension-consumer edge (ImpactTrace.RuntimeEdges).
	runtimeFired map[string]bool
	seed         map[string]bool
	// pinOnlySeeds are the seeds only moved extension pins claimed: their
	// runtime comparison counts (runtimeUnchanged).
	pinOnlySeeds map[string]bool
	state        map[string]*impactScope
	edges        map[string]ImpactEdge
	propagated   map[string]int
	queue        []string
}

func (w *impactWalk) run() {
	for len(w.queue) > 0 {
		current := w.queue[0]
		w.queue = w.queue[1:]
		scope := w.state[current]
		mark := scope.mark()
		if last, walked := w.propagated[current]; walked && last == mark {
			continue
		}
		w.propagated[current] = mark
		carried, carries := w.carried(scope)
		if carries {
			// Dependency edges are walked before contract edges so a project
			// both families reach names the dependency edge, the stronger
			// reason: it reads the changed project's own bytes, while a
			// contract edge reads only the contract.
			cause := scope.carriedCause()
			for _, next := range w.ws.Graph.ImpactDependentsOf(current) {
				if into, reaches := w.carriedInto(next, scope, carried); reaches {
					w.reach(next, ImpactEdge{From: current, Kind: ImpactEdgeDependency}, into, cause)
				}
			}
			if edge, fires := w.contractEdgeFrom(current); fires {
				for _, next := range w.ws.Graph.contractClientsOf(current) {
					if into, reaches := w.carriedInto(next, scope, carried); reaches {
						w.reach(next, edge, into, cause)
					}
				}
			}
		}
		consumers := w.consumers[current]
		if len(consumers) == 0 {
			continue
		}
		edge, tasks, fires := w.consumerEdgeFrom(current, scope, carries)
		if !fires {
			continue
		}
		for _, next := range consumers {
			carried := tasks
			if w.index != nil {
				// The edge reaches a consumer for the tasks the extension may
				// run there. A consumer it runs none of them in executes
				// nothing of the tool that moved, and is not selected.
				carried = w.index.TasksPlannedIn(next, tasks)
				if len(carried) == 0 {
					continue
				}
			}
			w.reachConsumer(next, edge, carried)
		}
	}
}

// consumerEdgeFrom returns the extension-consumer edge out of an extension, the
// tasks it carries, and whether it fires at all.
//
// An extension whose whole self is impacted moved the runtime its consumers
// run, whatever its manifest declares about ordering, and so did one whose
// runtime tasks carry across an edge: the edge carries every task the extension
// declares, and names the scope's cause. Otherwise the edge carries the tasks a
// confined change of the extension's manifest moved, and names the manifest. An
// extension with neither moved nothing its consumers run.
func (w *impactWalk) consumerEdgeFrom(extensionID string, scope *impactScope, carries bool) (ImpactEdge, []string, bool) {
	edge := ImpactEdge{From: extensionID, Kind: ImpactEdgeExtensionConsumer}
	if (scope.full || w.runtimeCarries(scope, carries)) && !w.runtimeUnchanged(extensionID) {
		w.runtimeFired[extensionID] = true
		if scope.cause != "" {
			edge.Via, edge.Cause = scope.cause, ImpactCauseRuntimeInput
		}
		if w.index == nil {
			// The project-level scope: the extension project's own ID.
			return edge, []string{extensionID}, true
		}
		return edge, w.index.TasksOfExtension(extensionID), true
	}
	if len(scope.declared) == 0 {
		return ImpactEdge{}, nil, false
	}
	edge.Via, edge.Cause = scope.declaredBy, ImpactCauseTaskDeclaration
	return edge, sortedKeys(scope.declared), true
}

// runtimeUnchanged reports whether the caller proved extensionID's prepared
// runtime identical to the diff base's (ChangeImpactOptions.UnchangedRuntimes).
// A seed is never unchanged: the extension project itself changed, and its root
// holds files its tasks may read at run time beside what it prepares.
func (w *impactWalk) runtimeUnchanged(extensionID string) bool {
	return w.unchangedRuntimes[extensionID] && (!w.seed[extensionID] || w.pinOnlySeeds[extensionID])
}

// runtimeCarries reports whether the tasks a claim or an edge gave a project,
// those that may build its runtime (TaskImpactIndex.TasksBuildingRuntime),
// reach a dependent's task. carries answers the same question for every task
// the project runs, the readers of a confined manifest change and its
// checking tasks included.
//
// A file a dependency's test layer reads, such as a spec every project
// declares, seeds that dependency's test tasks. Their `^` references reach the
// extension's test tasks, and those reach its dependents' tests in turn: the
// extension then carries across its edges, but nothing its consumers execute
// moved.
func (w *impactWalk) runtimeCarries(scope *impactScope, carries bool) bool {
	if !carries || w.index == nil {
		return carries
	}
	building := w.index.TasksBuildingRuntime(sortedKeys(scope.runtimeTasks))
	return len(building) > 0 && len(w.index.TasksReachedFrom(building)) > 0
}

// carried answers what one project hands across an edge: the tasks a dependent
// runs because the tasks this project runs moved. The second result is false
// when the project carries NOTHING — a seeded `test` is the case that matters —
// and the walk then crosses no edge out of it at all.
//
// Without an index the project-level rule stands: every impacted project
// carries its whole self across every edge.
func (w *impactWalk) carried(scope *impactScope) ([]string, bool) {
	if w.index == nil {
		return nil, true
	}
	reached := w.index.TasksReachedFrom(scope.source())
	return reached, len(reached) > 0
}

// carriedInto narrows what a project carries to what one dependent may run
// (TaskImpactIndex.TasksReachedIn). The second result is false when the
// dependent may run none of it, and the edge then selects nothing there.
// Without an index the project carries its whole self.
func (w *impactWalk) carriedInto(next string, scope *impactScope, carried []string) ([]string, bool) {
	if w.index == nil {
		return carried, true
	}
	into := w.index.TasksReachedIn(next, scope.source())
	return into, len(into) > 0
}

// contractEdgeFrom returns the edge a provider's contract edges record, and
// whether they fire at all: always under moved.every, and otherwise only when
// the provider's committed contract is one of the changed files, in which case
// the edge names that file and its digest.
func (w *impactWalk) contractEdgeFrom(provider string) (ImpactEdge, bool) {
	edge := ImpactEdge{From: provider, Kind: ImpactEdgeContract}
	if w.moved.every {
		return edge, true
	}
	move, moved := w.moved.byProvider[provider]
	if !moved {
		return ImpactEdge{}, false
	}
	edge.Via, edge.ContractSHA256 = move.path, move.sha256
	return edge, true
}

// reach merges what a dependency or contract edge carries into a project and
// enqueues it when that changed what the project propagates. The edge is
// recorded on the first reach and rewritten when the project is upgraded to
// full, so a project that runs everything names the reason it does. cause is
// the source's (impactScope.carriedCause): the project takes it on the same
// terms as the edge, or when it has none yet.
func (w *impactWalk) reach(to string, edge ImpactEdge, tasks []string, cause string) {
	if to == edge.From {
		return
	}
	scope := w.scopeOf(to)
	before := scope.mark()
	wasSelected := scope.selected()
	if w.index == nil {
		scope.makeFull()
	} else {
		scope.add(tasks)
	}
	after := scope.mark()
	if after == before {
		return
	}
	if !w.seed[to] && (!wasSelected || after == -1) {
		w.edges[to] = edge
		scope.cause = cause
	}
	if scope.cause == "" {
		scope.cause = cause
	}
	w.queue = append(w.queue, to)
}

// contractMove is one provider's moved contract: the committed file that
// changed, and its digest.
type contractMove struct {
	path   string
	sha256 string
}

// contractMoves is the contract-edge gate of one walk. Its zero value fires no
// contract edge, so a caller that omits it cannot reach the clients of a
// provider whose contract did not move. Only a caller asking about a change to
// a project as a whole sets every.
type contractMoves struct {
	every      bool
	byProvider map[string]contractMove
}

// movedContracts maps each provider whose committed contract is one of the
// changed files to that file and its digest. Each changed path is cleaned the
// way classifyChangedPaths cleans it, so a contract matches in any spelling
// the diff or the watcher produced.
func movedContracts(ws *Workspace, changedFiles []string) contractMoves {
	moved := make(map[string]contractMove)
	changed := make(map[string]bool, len(changedFiles))
	for _, file := range changedFiles {
		changed[filepath.ToSlash(cleanOwnerLookupPath(ws, file))] = true
	}
	for _, p := range ws.Projects {
		if p.ContractPath == "" {
			continue
		}
		contract := path.Clean(filepath.ToSlash(p.ContractPath))
		if changed[contract] {
			moved[p.ID] = contractMove{path: contract, sha256: p.ContractSHA256}
		}
	}
	return contractMoves{byProvider: moved}
}

// reachConsumer applies an extension-consumer edge (consumerEdgeFrom): the
// consumer runs the tasks it carries, the ones the extension may run in it
// (TaskImpactIndex.TasksPlannedIn), and stays where it is. Nothing is enqueued
// — those tasks propagate nothing. The edge is recorded on the first reach, and
// a runtime edge replaces the declaration edge of the same extension, so a
// consumer that runs every task of it names the reason it does.
func (w *impactWalk) reachConsumer(consumerID string, edge ImpactEdge, tasks []string) {
	if consumerID == edge.From {
		return
	}
	scope := w.scopeOf(consumerID)
	if scope.full {
		return
	}
	if !w.seed[consumerID] {
		recorded, reached := w.edges[consumerID]
		upgraded := reached && recorded.From == edge.From &&
			recorded.Cause == ImpactCauseTaskDeclaration && edge.Cause != ImpactCauseTaskDeclaration
		if !scope.selected() || upgraded {
			w.edges[consumerID] = edge
		}
	}
	scope.addTool(tasks)
}

func (w *impactWalk) scopeOf(id string) *impactScope {
	scope := w.state[id]
	if scope == nil {
		scope = &impactScope{}
		w.state[id] = scope
	}
	return scope
}

// extensionConsumerIndex maps each in-workspace extension project's ID to the
// IDs of the projects that may run under it. It is the widest set: with a task
// index, the walk reaches a consumer only for the tasks the extension may run
// in it (TaskImpactIndex.TasksPlannedIn). These are IMPACT-ONLY
// edges: every consuming project's jobs run the tasks the
// extension declares, so a change to the extension must select its consumers'
// tasks of it even though no project declares a build dependency on the
// extension (propagateImpact scopes what the edge selects) — but the
// edges are deliberately NOT added to the scheduling graph, where they would
// reorder runs and create cycles (the workspace-level extension list includes
// the extension projects themselves).
//
// Effective extensions are resolved exactly as discovery understands them:
// workspace-level `extensions` entries apply to every project; a project's own
// `extensions` list adds to that. Entries resolve by project ID (`/go/...`),
// workspace-relative path (`./extensions/local`), or name (`@putnami/go`);
// entries that resolve to no workspace project (registry-installed extensions
// such as `@putnami/cloud`) contribute nothing, because a git diff cannot
// change them.
func extensionConsumerIndex(ws *Workspace) map[string][]string {
	resolve := func(entry string) string {
		var p *Project
		if strings.HasPrefix(entry, "/") {
			p = ws.ProjectByID(entry)
		} else {
			if path, ok := NormalizeWorkspaceExtensionPath(entry); ok {
				p = ws.ProjectByPath(path)
			}
			if p == nil {
				p = ws.ProjectByName(entry)
			}
		}
		if p == nil {
			return ""
		}
		return p.ID
	}

	consumers := make(map[string][]string)
	add := func(extID, consumerID string) {
		if extID == "" || extID == consumerID {
			return
		}
		if !slices.Contains(consumers[extID], consumerID) {
			consumers[extID] = append(consumers[extID], consumerID)
		}
	}

	var workspaceExtIDs []string
	if ws.Config != nil {
		for _, name := range ws.Config.Extensions.Names() {
			if id := resolve(name); id != "" {
				workspaceExtIDs = append(workspaceExtIDs, id)
			}
		}
	}
	for _, p := range ws.Projects {
		for _, extID := range workspaceExtIDs {
			add(extID, p.ID)
		}
		for _, entry := range p.Extensions {
			add(resolve(entry), p.ID)
		}
	}
	return consumers
}

// NormalizeWorkspaceExtensionPath returns ref as a clean workspace-relative
// path, the form extension discovery probes. A leading separator is the
// repo-local shorthand ("/go/extension"). Traversal and a ref that names a volume
// (a Windows drive or UNC share) are rejected, while "./" and transparent physical project paths are cleaned
// before ProjectByPath performs the lookup.
func NormalizeWorkspaceExtensionPath(ref string) (string, bool) {
	if filepath.VolumeName(ref) != "" {
		return "", false
	}
	rel := strings.TrimLeft(ref, `/\`)
	if rel == "" {
		return "", false
	}
	rel = filepath.FromSlash(strings.ReplaceAll(rel, `\`, `/`))
	rel = filepath.Clean(rel)
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// firstMatchingFilePattern returns the first file that matches any pattern,
// and the pattern that matched it. The patterns tolerate `**` so watch
// re-runs on lockfile edits. The match is named rather than reported as a bool so the
// workspace-input seed can say which file and which pattern widened the
// selection to every project.
//
// The probes read the file in slash form, whatever separator the caller used,
// and match with path.Match, so `*` never crosses a `/` on any host.
func firstMatchingFilePattern(files, patterns []string) (file, pattern string, ok bool) {
	if len(patterns) == 0 {
		return "", "", false
	}
	for _, file := range files {
		slashFile := filepath.ToSlash(file)
		namedOnly := wsproto.IsNamedOnlyInput(slashFile)
		for _, pattern := range patterns {
			// A file only a naming pattern reads matches no other pattern.
			if namedOnly && !wsproto.PatternNamesFile(pattern, slashFile) {
				continue
			}
			if matched, _ := path.Match(pattern, slashFile); matched {
				return file, pattern, true
			}
			// Also try matching with ** prefix stripped for recursive globs.
			if strings.HasPrefix(pattern, "**/") {
				subPattern := pattern[3:]
				if matched, _ := path.Match(subPattern, path.Base(slashFile)); matched {
					return file, pattern, true
				}
			}
			// Simple suffix match for patterns like "**/*.go".
			if strings.HasPrefix(pattern, "**") {
				suffix := strings.TrimPrefix(pattern, "**")
				if strings.HasSuffix(slashFile, suffix) {
					return file, pattern, true
				}
			}
		}
	}
	return "", "", false
}

// ProjectOwnersForPath returns the projects that own a workspace-relative path:
// the nearest project whose directory holds the path, plus every project that
// claims it as an asset. It applies the same rules as
// ImpactedProjectsWithBaseline before graph propagation.
func ProjectOwnersForPath(ws *Workspace, path string) []*Project {
	if ws == nil {
		return nil
	}
	ids := directlyAffectedProjectIDs(ws, []string{path})
	out := make([]*Project, 0, len(ids))
	for _, p := range ws.Projects {
		if ids[p.ID] {
			out = append(out, p)
		}
	}
	return out
}

// OwnedChangedFiles returns, for each project that holds a changed file in
// its own directory, those files relative to the project, in slash form,
// sorted and unique. It is the change a project's own step reads: a project
// owns a file here only through its directory, the nearest one that holds a
// project, so a nested project's files are the nested project's, and an asset
// claim, a declared input, a scope config or a watched root file adds no file.
// A file wsproto.IsNamedOnlyInput reports is none of a project's: the CI plane
// reads it, and no step does. A project reached only through a dependency edge
// holds none, and a nil or empty list answers nil.
func OwnedChangedFiles(ws *Workspace, changedFiles []string) map[string][]string {
	if ws == nil || len(changedFiles) == 0 {
		return nil
	}
	seeds, _ := classifyChangedPaths(ws, changedFiles, ownershipByPath)
	var owned map[string][]string
	for _, p := range ws.Projects {
		dir := filepath.ToSlash(cleanIndexPath(p.Path))
		var files []string
		for _, seed := range seeds[p.ID] {
			if seed.Kind != ImpactSeedPathOwner || seed.Via != dir || seed.File == dir ||
				wsproto.IsNamedOnlyInput(seed.File) {
				continue
			}
			rel := seed.File
			if dir != "." {
				rel = strings.TrimPrefix(rel, dir+"/")
			}
			files = append(files, rel)
		}
		if len(files) == 0 {
			continue
		}
		sort.Strings(files)
		if owned == nil {
			owned = make(map[string][]string)
		}
		owned[p.ID] = slices.Compact(files)
	}
	return owned
}

// projectOwnerIndex answers which projects own a workspace-relative path by
// directory and by asset claim.
type projectOwnerIndex struct {
	// dirs maps a project's cleaned directory path to the IDs registered at
	// exactly that directory. A path is owned by the DEEPEST registered
	// ancestor only; a root project (".") is therefore the owner of last resort.
	dirs map[string][]string
	// assets maps a cross-project asset source (file or directory, workspace-
	// relative) to the projects that declared it. Asset claims are additive:
	// every claimant whose source covers the path is selected on top of the
	// directory owner, and a deeper asset claim never displaces that owner.
	assets map[string][]string
}

func directlyAffectedProjectIDs(ws *Workspace, paths []string) map[string]bool {
	seeds, _ := classifyChangedPaths(ws, paths, ownershipByPath)
	affected := make(map[string]bool, len(seeds))
	for id := range seeds {
		affected[id] = true
	}
	return affected
}

// pathOwnership selects which claims over a changed path classifyChangedPaths
// honors.
//
// The two are not interchangeable, which is why the caller has to say. Owning a
// file and reading it are different relations: the project whose directory
// holds a file is where an author edits it, while a project that declared the
// file as a task input merely has to re-run when it changes. `find_owner` and
// the change plan's direct-project list want the first — answering "@putnami/cli"
// for every putnami.json in the workspace would be a worse answer than none.
// Impact selection wants both, because a project that must re-run is affected
// however it came to read the file.
type pathOwnership int

const (
	// ownershipByPath counts only the claims that make a project a path's
	// owner: its own directory, its cross-project assets, and a provider's
	// workspace-root watchedFiles answer.
	ownershipByPath pathOwnership = iota
	// ownershipIncludingDeclaredInputs adds every project that READS the path
	// without holding it: one that declared it as a file input of one of its
	// commands, one that inherits it as a scope config, and one whose
	// directory holds the project that owns it.
	ownershipIncludingDeclaredInputs
)

// classifyChangedPaths maps changed paths onto their owning projects and, in
// the same pass, collects the ones that reached NOBODY while sitting directly
// at the workspace root.
//
// The second return value is not a diagnostic afterthought: an unowned root
// path is the only way a non-empty diff can select an empty project set, and
// core cannot narrow it further. Such a file belongs to no project by PATH, so
// core next consults the per-project watchedFiles paths providers already
// answered over the workspace probe. The provider owns the vocabulary and the
// mapping; core performs only exact path matching. A root path no provider
// claims is reported so the caller can say the remaining uncertainty out loud.
//
// Only root-level paths are collected. A changed file inside a directory that
// no project claims (a repository's CI config, a top-level doc folder) is
// ordinarily unowned and says nothing about the workspace's own inputs, so
// naming it would bury the case that matters in a list nobody reads.
func classifyChangedPaths(ws *Workspace, paths []string, ownership pathOwnership) (map[string][]ImpactSeed, []string) {
	idx := buildProjectOwnerIndex(ws)
	rootFileOwners := buildProviderRootWatchedFileOwnerIndex(ws)
	var declaredInputs declaredInputIndex
	var scopeConfigs scopeConfigIndex
	if ownership == ownershipIncludingDeclaredInputs {
		declaredInputs = buildDeclaredInputIndex(ws)
		scopeConfigs = buildScopeConfigIndex(ws)
	}
	seeds := make(map[string][]ImpactSeed)
	seenUnowned := make(map[string]bool)
	var unownedRoot []string
	for _, file := range paths {
		lookup := cleanOwnerLookupPath(ws, file)
		claimed := false
		claim := func(id string, kind ImpactEdgeKind, via string) {
			claimed = true
			seeds[id] = append(seeds[id], ImpactSeed{File: filepath.ToSlash(lookup), Kind: kind, Via: via})
		}
		for _, owner := range idx.ownersForPath(lookup) {
			claim(owner.ID, ImpactSeedPathOwner, filepath.ToSlash(owner.Via))
		}
		// An enclosing project may read the file through a pattern or a
		// selector that reaches below the nested project's root; the task
		// index decides which of its tasks do (scopeSeedsToTasks).
		if ownership == ownershipIncludingDeclaredInputs {
			for _, enclosing := range idx.enclosingOwnersForPath(lookup) {
				claim(enclosing.ID, ImpactSeedEnclosingProject, filepath.ToSlash(enclosing.Via))
			}
		}
		if isWorkspaceRootPath(lookup) {
			entry := filepath.ToSlash(lookup)
			for _, id := range rootFileOwners[entry] {
				claim(id, ImpactSeedRootWatchedFile, entry)
			}
		}
		// A declared input claims a path wherever it sits, root or not. A root
		// path it claims is therefore no longer unowned: some project answered
		// for it, and the answer is "I read this file".
		for _, reader := range declaredInputs.readersForPath(lookup) {
			claim(reader.ID, ImpactSeedDeclaredInput, reader.Via)
		}
		// A scope config claims every project that inherits from it, the same
		// way: the project reads the file through the scope chain, and is no
		// more its owner than a declared reader is.
		for _, inheritor := range scopeConfigs.inheritorsOfPath(lookup) {
			claim(inheritor.ID, ImpactSeedScopeConfig, filepath.ToSlash(inheritor.Via))
		}
		if claimed || !isWorkspaceRootPath(lookup) || seenUnowned[lookup] {
			continue
		}
		seenUnowned[lookup] = true
		unownedRoot = append(unownedRoot, lookup)
	}
	sort.Strings(unownedRoot)
	return seeds, unownedRoot
}

// declaredInputIndex answers which projects declared a changed path as a file
// input of one of their commands — `options.<layer>.filePatterns` in their
// putnami.json, the same declaration the build cache hashes.
//
// Patterns stay in the project-relative form they are authored in, and each
// changed path is made relative to the declaring project before matching, which
// is exactly the coordinate system the cache hasher resolves them in
// (`filepath.Join(ws.Root, project.Path)` as the pattern root). The matcher is
// the protocol's, for the same reason: one declaration, one grammar.
//
// Patterns that stay inside the declaring project are included rather than
// filtered out, and they widen nothing: path ownership already selects a
// project for every file under its own directory. That also settles the only
// way this could have narrowed a selection — a declared exclusion such as
// "!src/gen/**" makes the project not a READER of that file, never not its
// owner, so the project is selected either way.
type declaredInputIndex struct {
	// projects lists only the projects that declared at least one file input,
	// in ws.Projects order, so the answer for a path is deterministic.
	projects []declaredInputProject
}

type declaredInputProject struct {
	id string
	// path is the project's workspace-relative root, cleaned, which declared
	// patterns are relative to.
	path string
	// patterns is one entry per option layer that declared filePatterns, each
	// as authored. They are kept apart rather than concatenated because a cache
	// key only ever groups the layers that apply to one job; see
	// declaredFilePatterns.
	patterns [][]string
}

func buildDeclaredInputIndex(ws *Workspace) declaredInputIndex {
	var idx declaredInputIndex
	if ws == nil {
		return idx
	}
	for _, p := range ws.Projects {
		patterns := declaredFilePatterns(p)
		if len(patterns) == 0 {
			continue
		}
		root := filepath.Clean(p.Path)
		if root == "" {
			root = "."
		}
		idx.projects = append(idx.projects, declaredInputProject{id: p.ID, path: root, patterns: patterns})
	}
	return idx
}

// declaredFilePatterns reads each option layer's `filePatterns` as its OWN
// pattern set, ordered by layer key so the answer is stable across runs.
//
// Every layer counts, not the ones that apply to one command: selection is per
// project, and a project whose `test` inputs changed has to be selected by a
// run of any command — the plan then decides which of its jobs to schedule.
// Reading all layers is also what makes the rule hold for `lint`, `build` and
// `validate` inputs, and for an extension-keyed layer such as
// `options."/typescript/extension".filePatterns`, without this function having
// to resolve which extension a job would run under.
//
// The layers stay SEPARATE, and that is the whole point of returning a list of
// lists. A cache key concatenates only the layers that apply to its own job —
// `options.{cmd}`, `options.{ext}` and `options.{ext}:{cmd}`, never another
// command's layer — so `options.lint` declaring "!../../shared/**" says nothing
// about what a `test~test` key reads. Flattening all layers into one set would
// let that exclusion cancel `options.test`'s "../../shared/**", and the project
// would go unselected for a change its test key does read: the same bug, one
// layer down.
func declaredFilePatterns(p *Project) [][]string {
	if p == nil || p.Config == nil || len(p.Config.Options) == 0 {
		return nil
	}
	layers := make([]string, 0, len(p.Config.Options))
	for layer := range p.Config.Options {
		layers = append(layers, layer)
	}
	sort.Strings(layers)
	var sets [][]string
	for _, layer := range layers {
		raw, ok := p.Config.Options[layer]["filePatterns"]
		if !ok {
			continue
		}
		values, ok := raw.([]any)
		if !ok {
			continue
		}
		patterns := make([]string, 0, len(values))
		for _, value := range values {
			if s, ok := value.(string); ok && s != "" {
				patterns = append(patterns, s)
			}
		}
		if len(patterns) > 0 {
			sets = append(sets, patterns)
		}
	}
	return sets
}

// inputClaim is one project's declared-input claim on a path: the project, and
// the pattern set that selected the path, joined by one space. The whole set is
// named rather than the one include that matched because wsproto.SelectsPath
// answers per set, and an exclusion in the set can be what decides.
type inputClaim struct {
	ID  string
	Via string
}

// readersForPath returns the projects whose declared inputs select this
// workspace-relative path, each with the layer that selected it.
//
// One matching layer is enough. Selection is deliberately at least as wide as
// every key it stands in for: a real key groups the layers that apply to its
// job and lets any of their exclusions bite, so evaluating each layer alone
// applies strictly weaker exclusions and can never select less than the key
// reads. Erring wide costs a job that had nothing to do; erring narrow is a
// gate that never ran.
func (idx declaredInputIndex) readersForPath(path string) []inputClaim {
	if len(idx.projects) == 0 {
		return nil
	}
	var claims []inputClaim
	for _, p := range idx.projects {
		rel, err := filepath.Rel(p.path, path)
		if err != nil {
			continue
		}
		for _, patterns := range p.patterns {
			if wsproto.SelectsPath(rel, patterns) {
				claims = append(claims, inputClaim{ID: p.id, Via: strings.Join(patterns, " ")})
				break
			}
		}
	}
	return claims
}

// scopeConfigIndex answers which projects inherit from a scope's putnami.json —
// the files LoadScopeChain merged into each project's tags, extensions and name
// pattern, recorded on Project.Scope.ConfigPaths at discovery.
//
// A scope's tags decide which of a child's jobs fire and feed its cache keys,
// its extensions decide which providers contribute jobs at all, and its name
// pattern decides the child's identity: one line in the scope file reconfigures
// every include.
//
// A child cannot say this itself: a `filePatterns` entry would have to name a
// file above its own directory and repeat the scope layout in every include.
// The scope chain is resolved once per project anyway, so the sources of that
// resolution are the declaration. The scope-self, when there is one, stays
// the path's directory owner and is seeded as such by ownersForPath; this
// index adds readers, never owners, so `find_owner` keeps answering the
// scope-self alone.
type scopeConfigIndex struct {
	// inheritors maps a scope config's cleaned workspace-relative path to the
	// IDs of the projects whose chain merged it, in ws.Projects order.
	inheritors map[string][]string
}

func buildScopeConfigIndex(ws *Workspace) scopeConfigIndex {
	idx := scopeConfigIndex{inheritors: make(map[string][]string)}
	if ws == nil {
		return idx
	}
	for _, p := range ws.Projects {
		for _, source := range p.Scope.ConfigPaths {
			key := cleanIndexPath(filepath.FromSlash(source))
			if !slices.Contains(idx.inheritors[key], p.ID) {
				idx.inheritors[key] = append(idx.inheritors[key], p.ID)
			}
		}
	}
	return idx
}

// inheritorsOfPath returns the projects that inherit from this workspace-
// relative path, each naming the scope directory the file configures.
func (idx scopeConfigIndex) inheritorsOfPath(path string) []inputClaim {
	ids := idx.inheritors[cleanIndexPath(path)]
	if len(ids) == 0 {
		return nil
	}
	via := cleanIndexPath(filepath.Dir(path))
	claims := make([]inputClaim, 0, len(ids))
	for _, id := range ids {
		claims = append(claims, inputClaim{ID: id, Via: via})
	}
	return claims
}

// buildProviderRootWatchedFileOwnerIndex projects the workspace-root entries in
// providers' merged per-project watchedFiles answers onto core's project IDs.
// It deliberately performs no filename inference: a path absent from the
// provider view has no special meaning here, regardless of extension or
// language. The view is copied under its probe lock before it is traversed, so
// watch and planning can share the workspace safely.
func buildProviderRootWatchedFileOwnerIndex(ws *Workspace) map[string][]string {
	idx := make(map[string][]string)
	if ws == nil {
		return idx
	}
	view := ws.currentProbeView()
	for _, project := range ws.Projects {
		merged, ok := view[ProbePathOf(project.Path)]
		if !ok {
			continue
		}
		for _, rootFile := range merged.WatchedFiles {
			cleaned, ok := wsproto.NormalizeProbePath(rootFile)
			if !ok || cleaned == wsproto.ProbeRootPath || strings.Contains(cleaned, "/") {
				continue
			}
			if !slices.Contains(idx[cleaned], project.ID) {
				idx[cleaned] = append(idx[cleaned], project.ID)
			}
		}
	}
	return idx
}

// isWorkspaceRootPath reports whether a workspace-relative path names an entry
// sitting directly at the workspace root rather than inside any directory.
func isWorkspaceRootPath(rel string) bool {
	if rel == "" || rel == "." {
		return false
	}
	return filepath.Dir(rel) == "."
}

func buildProjectOwnerIndex(ws *Workspace) projectOwnerIndex {
	idx := projectOwnerIndex{dirs: make(map[string][]string), assets: make(map[string][]string)}
	if ws == nil {
		return idx
	}
	assetPaths := CollectProjectAssetPaths(ws)
	for _, p := range ws.Projects {
		idx.addDir(p.ID, p.Path)
		for _, ap := range assetPaths[p.ID] {
			idx.addAsset(p.ID, ap)
		}
	}
	return idx
}

func (idx *projectOwnerIndex) addDir(projectID, path string) {
	key := cleanIndexPath(path)
	idx.dirs[key] = append(idx.dirs[key], projectID)
}

func (idx *projectOwnerIndex) addAsset(projectID, path string) {
	key := cleanIndexPath(path)
	idx.assets[key] = append(idx.assets[key], projectID)
}

// cleanIndexPath maps "" and "." to "." so a root project and a root-level
// asset both sit at the top of the walk.
func cleanIndexPath(path string) string {
	cleaned := filepath.Clean(path)
	if cleaned == "" {
		return "."
	}
	return cleaned
}

// pathClaim is one project's path-ownership claim on a file: the project, and
// the directory the claim rests on — the project directory that owns the file,
// "." for a root project that owned it by last resort, or the asset path a
// claimant declared.
type pathClaim struct {
	ID  string
	Via string
}

// ownersForPath returns the nearest directory owner plus every asset claimant,
// each naming the directory that makes it an owner. The walk runs from the path
// up to ".", takes the FIRST directory that holds a project and no other, and
// collects asset claims at every level. "." is visited last, so a project
// rooted at the workspace owns only what no deeper project claims.
//
// An earlier version of the walk attributed a path to EVERY ancestor project, so a file
// inside a nested project also seeded its enclosing project whole (and, for an
// activated scope, the scope-self on every child edit). An enclosing project
// is no owner: enclosingOwnersForPath names it, and its claim reaches only the
// tasks whose inputs select the file, so the trace names that reason.
func (idx projectOwnerIndex) ownersForPath(path string) []pathClaim {
	seen := make(map[string]bool)
	var claims []pathClaim
	add := func(id, via string) {
		if !seen[id] {
			seen[id] = true
			claims = append(claims, pathClaim{ID: id, Via: via})
		}
	}
	dir := cleanIndexPath(path)
	owned := false
	for {
		if !owned {
			if matched, ok := idx.dirs[dir]; ok {
				for _, id := range matched {
					add(id, dir)
				}
				owned = true
			}
		}
		for _, id := range idx.assets[dir] {
			add(id, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return claims
		}
		dir = parent
	}
}

// enclosingOwnersForPath returns the projects whose directory holds the
// nearest directory owner of the path, nearest first, each naming its own
// directory. A path no project directory holds, or held by one project only,
// has none.
func (idx projectOwnerIndex) enclosingOwnersForPath(path string) []pathClaim {
	var claims []pathClaim
	owned := false
	for dir := cleanIndexPath(path); ; {
		if matched, ok := idx.dirs[dir]; ok {
			if owned {
				for _, id := range matched {
					claims = append(claims, pathClaim{ID: id, Via: dir})
				}
			}
			owned = true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return claims
		}
		dir = parent
	}
}

// EnclosingProjectsOfPath returns the projects whose directory holds the
// nearest project that owns a workspace-relative path, nearest first: the
// projects an enclosing-project claim may select (ImpactSeedEnclosingProject).
func EnclosingProjectsOfPath(ws *Workspace, path string) []*Project {
	if ws == nil {
		return nil
	}
	claims := buildProjectOwnerIndex(ws).enclosingOwnersForPath(cleanOwnerLookupPath(ws, path))
	out := make([]*Project, 0, len(claims))
	for _, claim := range claims {
		if p := ws.ProjectByID(claim.ID); p != nil {
			out = append(out, p)
		}
	}
	return out
}

func cleanOwnerLookupPath(ws *Workspace, path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return "."
	}
	if filepath.IsAbs(p) && ws != nil && ws.Root != "" {
		if rel, ok := workspaceRelativePath(ws.Root, p); ok {
			p = rel
		}
	}
	p = filepath.Clean(p)
	if p == "." {
		return "."
	}
	return strings.TrimPrefix(p, "."+string(filepath.Separator))
}

func workspaceRelativePath(root, path string) (string, bool) {
	root = CanonicalRoot(root)
	for _, candidate := range []string{filepath.Clean(path), canonicalExistingPrefix(path)} {
		if candidate == "" {
			continue
		}
		rel, err := filepath.Rel(root, candidate)
		if err == nil && isRelativeToWorkspace(rel) {
			return rel, true
		}
	}
	return "", false
}

func canonicalExistingPrefix(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	current := filepath.Clean(abs)
	var suffix []string
	for {
		if real, err := ResolveLinks(current); err == nil {
			parts := append([]string{real}, suffix...)
			return filepath.Join(parts...)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		suffix = append([]string{filepath.Base(current)}, suffix...)
		current = parent
	}
}

func isRelativeToWorkspace(rel string) bool {
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// CollectProjectAssetPaths resolves cross-project asset source paths from
// both build.assets and options.generate.assets in each project's config.
// Returned paths are relative to the workspace root, in slash form on every
// platform, like the declared input roots they are compared with.
func CollectProjectAssetPaths(ws *Workspace) map[string][]string {
	result := make(map[string][]string)
	for _, p := range ws.Projects {
		if p.Config == nil {
			continue
		}
		sources := append(
			buildAssetSources(p.Config.Build),
			generateAssetSources(p.Config.Options["generate"]["assets"])...,
		)
		for _, src := range sources {
			result[p.ID] = append(result[p.ID], resolveAssetSource(p.Path, src))
		}
	}
	return result
}

// buildAssetSources reads the typed build.assets declarations.
func buildAssetSources(build *wsproto.BuildConfig) []string {
	if build == nil {
		return nil
	}
	sources := make([]string, 0, len(build.Assets))
	for _, a := range build.Assets {
		if a.From == "" {
			continue
		}
		sources = append(sources, a.From)
	}
	return sources
}

// generateAssetSources decodes the value at options.generate.assets, which —
// unlike build.assets — arrives as an untyped tree because extension options
// are not part of the project schema. Each level is asserted with an early
// continue, so the shape this accepts is readable as a list rather than
// inferred from an indentation staircase:
//
//	options.generate.assets: [ { "from": "<non-empty string>" }, … ]
//
// A malformed entry is skipped, not an error: this feeds --impacted selection,
// which must not fail every command in a workspace over one bad extension
// option.
func generateAssetSources(assetsRaw any) []string {
	entries, ok := assetsRaw.([]any)
	if !ok {
		return nil
	}
	sources := make([]string, 0, len(entries))
	for _, entry := range entries {
		fields, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		from, ok := fields["from"].(string)
		if !ok || from == "" {
			continue
		}
		sources = append(sources, from)
	}
	return sources
}

// resolveAssetSource makes one declared source workspace-relative, in slash
// form. A leading slash means the workspace root; anything else is relative to
// the declaring project.
func resolveAssetSource(projectPath, src string) string {
	if strings.HasPrefix(src, "/") {
		return path.Clean(filepath.ToSlash(src[1:]))
	}
	return path.Join(filepath.ToSlash(projectPath), filepath.ToSlash(src))
}
