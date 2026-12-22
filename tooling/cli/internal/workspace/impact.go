package workspace

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	model "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// ImpactedProjects computes which projects are affected by git changes.
// It finds changed files, maps them to projects, then propagates through
// the dependency graph to include transitively affected projects.
func ImpactedProjects(ws *model.Workspace, baseline string) ([]*model.Project, error) {
	projects, _, err := ImpactedProjectsWithBaseline(ws, baseline)
	return projects, err
}

// ImpactedProjectsWithBaseline computes impacted projects and returns the
// resolved baseline ref used for the diff.
func ImpactedProjectsWithBaseline(ws *model.Workspace, baseline string) ([]*model.Project, string, error) {
	selection, err := ImpactedSelectionForBaseline(ws, baseline)
	return selection.Projects, selection.Baseline, err
}

// ImpactedSelection is one --impacted computation with the evidence for its
// outcome, so a caller can say WHY the selection is what it is instead of
// leaving an operator to infer it from the project count.
//
// The field that carries the explanation is UnownedRootFiles. `--impacted` has
// two outcomes that look identical from outside and mean opposite things: it
// selects nothing because nothing changed, or it selects nothing because every
// changed workspace-root path was claimed by neither path ownership nor a
// provider's project-level watchedFiles answer. The evidence distinguishes that
// remaining gap from a genuinely empty diff.
type ImpactedSelection struct {
	// Projects is the selected set, ordered by ws.Projects.
	Projects []*model.Project
	// Baseline is the ref the diff actually resolved to.
	Baseline string
	// BaselineSource is the resolution tier that produced Baseline. Fallback
	// tiers (local-trunk, upstream) carry their own explanation because they can
	// measure against a stale or self-referential ref.
	BaselineSource git.BaselineSource
	// DiffBase is the commit the diff was measured against: the merge base of
	// Baseline and HEAD. Two selections with the same DiffBase, the same HEAD
	// and no UncommittedFiles read the same diff.
	DiffBase string
	// ChangedFiles is the raw diff, workspace-relative.
	ChangedFiles []string
	// UncommittedFiles are the ChangedFiles no commit records — staged,
	// unstaged or untracked. They are why a selection computed on one machine
	// can differ from one computed on another for the same commit: a file the
	// run's own bootstrap rewrote shows up here.
	UncommittedFiles []string
	// UnownedRootFiles are the changed paths that sit DIRECTLY at the workspace
	// root, belong to no project by path, and were claimed by no provider's
	// per-project watchedFiles answer — sorted, deduplicated. They contributed
	// nothing to Projects.
	UnownedRootFiles []string
	// RunWrittenFiles are the uncommitted paths this process wrote before the
	// selection — clean or absent when the run started, and changed by no
	// commit since the base: a lockfile the first-use install wrote, for
	// example. They are not in ChangedFiles and select nothing. Nil when the
	// run recorded no tree state at its start (ImpactedSelectionOptions).
	RunWrittenFiles []string
	// RuntimeComparisons are the extensions the selection compared with the
	// runtime the diff's base prepares (ImpactedSelectionOptions.CompareRuntimes),
	// in the order the comparer answered them. Those whose runtime is
	// unchanged fired no extension-consumer edge. Nil when nothing was compared.
	RuntimeComparisons []RuntimeComparison
	// PinComparisons are the installed extensions whose pin the change moved,
	// compared with the base pin (ImpactedSelectionOptions.ComparePins), sorted
	// by extension. Nil when the lock did not change.
	PinComparisons []PinComparison
	// ToolchainComparisons are the loaded extensions whose runtime
	// toolchains the lock moved (ImpactedSelectionOptions.CompareToolchains),
	// sorted by extension.
	ToolchainComparisons []ToolchainComparison
	// RootFileComparisons are what the shares of the extensions that share
	// out a changed root file said about it (ImpactedSelectionOptions.CompareRootFiles),
	// sorted by file and extension. Nil when none was asked.
	RootFileComparisons []RootFileComparison
	// Trace explains every entry of Projects: which changed file claimed each
	// directly affected project and how, which edge reached each propagated
	// one, and which of them run a subset of their tasks (Trace.Scopes). It is
	// the evidence for a selection that is too LARGE, where UnownedRootFiles is
	// the evidence for one that is too small.
	Trace model.ImpactTrace
}

// TaskScopes is the plan's view of Trace.Scopes: every task-scoped project ID
// mapped to the sorted tasks of it the change reaches (`<command>~<step>`).
// Nil when every selected project is full. The map is the selection's own;
// callers must not mutate it.
func (s ImpactedSelection) TaskScopes() map[string][]string {
	if len(s.Trace.Scopes) == 0 {
		return nil
	}
	return s.Trace.Scopes
}

// unownedRootFilesShown bounds the paths UnownedRootFilesExplanation names. A
// root-level change set is small in practice; the cap exists so a mass root
// edit degrades to a count instead of a wall of text.
const unownedRootFilesShown = 5

// impactTraceSeedsShown and impactTraceEdgesShown bound the lines
// TraceExplanation prints. The block is a notice, not the record: the full
// trace is a run's TraceRecord session event, and `putnami projects why`
// answers any pair, so the caps lose nothing and a hundred-project widening
// degrades to a count.
const (
	impactTraceSeedsShown = 5
	impactTraceEdgesShown = 10
	// impactTraceViaWidth bounds one seed's `Via`. A declared-input claim names
	// the whole pattern set, and a project such as `@putnami/cli` declares
	// twenty patterns — one line long enough to bury the five seeds around it.
	// The full set is in the run's TraceRecord session event.
	impactTraceViaWidth = 80
)

// UnownedRootFilesExplanation renders UnownedRootFiles as one line for a human
// notice stream, or "" when there is nothing to explain.
//
// The rendering lives with the selection rather than in the adapter that prints
// it because every surface owes the same account of the same evidence: the CLI
// run, and any other caller that has to answer why a non-empty diff selected
// what it did. A second adapter writing its own sentence would be a second
// claim about one mapping.
func (s ImpactedSelection) UnownedRootFilesExplanation() string {
	if len(s.UnownedRootFiles) == 0 {
		return ""
	}
	shown, extra := s.UnownedRootFiles, 0
	if len(shown) > unownedRootFilesShown {
		shown, extra = shown[:unownedRootFilesShown], len(shown)-unownedRootFilesShown
	}
	line := "  --impacted: " + strings.Join(shown, ", ")
	if extra > 0 {
		line += fmt.Sprintf(" (+%d more)", extra)
	}
	return line + " changed at the workspace root and belong to no project — they select nothing on their own."
}

// RunWrittenFilesExplanation renders RunWrittenFiles as one line for a human
// notice stream, or "" when the run wrote nothing the diff would have counted.
func (s ImpactedSelection) RunWrittenFilesExplanation() string {
	if len(s.RunWrittenFiles) == 0 {
		return ""
	}
	shown, extra := s.RunWrittenFiles, 0
	if len(shown) > unownedRootFilesShown {
		shown, extra = shown[:unownedRootFilesShown], len(shown)-unownedRootFilesShown
	}
	line := "  --impacted: " + strings.Join(shown, ", ")
	if extra > 0 {
		line += fmt.Sprintf(" (+%d more)", extra)
	}
	return line + " changed during this run, before the selection — not counted as a change."
}

// BaselineExplanation renders the ref the diff measured against, and the tier
// that chose it, as one line for a human notice stream, or "" when no baseline
// resolved. Every --impacted run prints it, a dry run included: the same
// change selects a handful of projects against HEAD~1 and the whole workspace
// against a trunk the branch has not been compared with yet, and the count
// alone does not say which one happened. The fallback tiers say more: a local
// trunk can be stale relative to the remote, and an upstream tracking ref is
// the earlier default that made --impacted select nothing on pushed branches.
func (s ImpactedSelection) BaselineExplanation() string {
	if s.Baseline == "" {
		return ""
	}
	switch s.BaselineSource {
	case git.BaselineSourceLocalTrunk:
		return "  --impacted: baseline resolved to local '" + s.Baseline + "' — no origin/HEAD, remote default branch, origin/main or origin/master ref exists; a stale local trunk under-selects."
	case git.BaselineSourceUpstream:
		return "  --impacted: baseline resolved to the upstream tracking ref '" + s.Baseline + "' — no trunk ref exists. Set the workspace config baseline (or epicBranches) if this ref is not the merge target."
	case git.BaselineSourceRemoteBranch:
		return "  --impacted: baseline resolved to '" + s.Baseline + "', the nearest remote branch this branch forked from — no trunk ref and no usable upstream exist. Fetch the trunk, or pass --baseline, if this ref is not the merge target."
	}
	at := ""
	if len(s.DiffBase) >= 7 && s.DiffBase != s.Baseline {
		at = " at " + s.DiffBase[:7]
	}
	return "  --impacted: diffs against " + s.Baseline + at + " (" + baselineOrigin(s.BaselineSource) + ")."
}

// BaselineIsFallback reports whether the baseline came from a fallback tier,
// whose explanation is a warning rather than a statement of the base.
func (s ImpactedSelection) BaselineIsFallback() bool {
	return s.BaselineSource == git.BaselineSourceLocalTrunk || s.BaselineSource == git.BaselineSourceUpstream ||
		s.BaselineSource == git.BaselineSourceRemoteBranch
}

// baselineOrigin names where a non-fallback baseline came from.
func baselineOrigin(source git.BaselineSource) string {
	switch source {
	case git.BaselineSourceExplicit:
		return "from --baseline"
	case git.BaselineSourceConfig:
		return "from the workspace config baseline"
	case git.BaselineSourceEpic:
		return "the nearest configured epic branch"
	case git.BaselineSourceTrunk:
		return "the remote trunk, by default; --baseline sets another ref"
	default:
		return string(source)
	}
}

// putnamiWrittenDirs are the directory names, at any depth, whose contents a
// Putnami run writes: `.gen` (generated output and the build stamp
// .gen/version.json) and `.putnami` (sessions, caches and command output).
// The init .gitignore lists both, but an adopted repository keeps its own
// .gitignore, and nothing under them is ever a change an operator made.
var putnamiWrittenDirs = map[string]bool{".gen": true, ".putnami": true}

// putnamiWrittenPath reports whether the workspace-relative path sits under a
// directory a Putnami run writes. --impacted leaves such paths out of the diff
// whether or not .gitignore lists them.
func putnamiWrittenPath(rel string) bool {
	segments := strings.Split(filepath.ToSlash(rel), "/")
	for _, segment := range segments[:len(segments)-1] {
		if putnamiWrittenDirs[segment] {
			return true
		}
	}
	return false
}

// TraceExplanation renders Trace as lines for a human notice stream, or nothing
// when there is no trace. It lives with the selection for the reason
// UnownedRootFilesExplanation does: every surface owes the same account of the
// same evidence.
//
// The first line counts: the diff's files, the projects they claimed directly,
// and the projects propagation added, broken down by edge kind. Then one line
// per seed, in ChangedFiles order then Projects order, and one line per
// propagated project in Projects order; each list is capped and closes with a
// count of what it left out.
func (s ImpactedSelection) TraceExplanation() []string {
	if len(s.Trace.Seeds) == 0 && len(s.Trace.Edges) == 0 {
		return nil
	}
	lines := []string{s.traceHeader()}

	seeds := s.orderedSeeds()
	shown := seeds
	if len(shown) > impactTraceSeedsShown {
		shown = shown[:impactTraceSeedsShown]
	}
	for _, seed := range shown {
		lines = append(lines, fmt.Sprintf("    %s → %s  [%s %s]", seed.File, seed.project, seed.Kind, elideVia(seed.Via)))
	}
	if extra := len(seeds) - len(shown); extra > 0 {
		lines = append(lines, fmt.Sprintf("    … +%d more seed(s)", extra))
	}

	edges := 0
	for _, p := range s.Projects {
		edge, ok := s.Trace.Edges[p.ID]
		if !ok {
			continue
		}
		edges++
		if edges > impactTraceEdgesShown {
			continue
		}
		lines = append(lines, fmt.Sprintf("    %s ← %s  [%s%s%s]",
			p.ID, edge.From, edge.Kind, edgeEvidence(edge), scopeSuffix(s.Trace.ScopeOf(p.ID))))
	}
	if extra := edges - impactTraceEdgesShown; extra > 0 {
		lines = append(lines, fmt.Sprintf("    … +%d more edge(s); `putnami projects why <changed> <project>` prints the path to any project.", extra))
	}
	return lines
}

// ImpactTraceRecordType is the session event type that records one --impacted
// selection's complete evidence (TraceRecord).
const ImpactTraceRecordType = "selection:impacted"

// ImpactTraceSeed is one seed line of an ImpactTraceRecord: a changed file's
// claim on a project.
type ImpactTraceSeed struct {
	Project string `json:"project"`
	File    string `json:"file"`
	Kind    string `json:"kind"`
	Via     string `json:"via"`
}

// ImpactTraceEdge is one edge line of an ImpactTraceRecord: the edge that
// first reached a propagated project.
type ImpactTraceEdge struct {
	Project string `json:"project"`
	From    string `json:"from"`
	Kind    string `json:"kind"`
	// Via is the changed file the edge rests on. On a contract edge it is the
	// provider's committed contract that changed, which is the only reason
	// that edge fires. On an extension-consumer edge Cause says what it is.
	Via string `json:"via,omitempty"`
	// ContractSHA256 is present beside a contract edge's Via: the full sha256
	// of that contract in the tree the selection read.
	ContractSHA256 string `json:"contractSha256,omitempty"`
	// Cause is present beside an extension-consumer edge's Via: runtime-input
	// when the edge carries every task of the extension, task-declaration
	// when it carries the tasks a change of its manifest moved.
	Cause string `json:"cause,omitempty"`
}

// ImpactTraceScope is one scope line of an ImpactTraceRecord: a selected
// project that runs the listed tasks of itself only.
type ImpactTraceScope struct {
	Project string `json:"project"`
	// Tasks are the project's task scopes, `<command>~<step>`, sorted.
	Tasks []string `json:"tasks"`
}

// ImpactTraceRecord is one --impacted selection's complete evidence, as the
// data of one ImpactTraceRecordType session event. ChangedFiles, Seeds, Edges
// and Scopes are always present, so a reader can tell "none" from "not
// recorded"; the other lists are omitted when empty.
type ImpactTraceRecord struct {
	Baseline         string             `json:"baseline"`
	BaselineSource   string             `json:"baselineSource,omitempty"`
	DiffBase         string             `json:"diffBase,omitempty"`
	ChangedFiles     []string           `json:"changedFiles"`
	UncommittedFiles []string           `json:"uncommittedFiles,omitempty"`
	UnownedRootFiles []string           `json:"unownedRootFiles,omitempty"`
	RunWrittenFiles  []string           `json:"runWrittenFiles,omitempty"`
	Seeds            []ImpactTraceSeed  `json:"seeds"`
	Edges            []ImpactTraceEdge  `json:"edges"`
	Scopes           []ImpactTraceScope `json:"scopes"`
	// RuntimeComparisons are the extensions the selection compared with the
	// runtime the diff's base prepares, and what it found.
	RuntimeComparisons []impactTraceRuntime `json:"runtimeComparisons,omitempty"`
	// RootFileComparisons are what the shares of the extensions that share
	// out a changed root file said about it.
	RootFileComparisons []impactTraceRootFile `json:"rootFileComparisons,omitempty"`
}

// impactTraceRootFile is one RootFileComparison in the trace record.
type impactTraceRootFile struct {
	File      string   `json:"file"`
	Extension string   `json:"extension"`
	Asked     int      `json:"asked"`
	Reached   []string `json:"reached,omitempty"`
	// Whole and WholeReason: RootFileComparison.
	Whole       int    `json:"whole,omitempty"`
	WholeReason string `json:"wholeReason,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// impactTraceRuntime is one RuntimeComparison in the trace record.
type impactTraceRuntime struct {
	Project   string `json:"project"`
	Unchanged bool   `json:"unchanged"`
	Reason    string `json:"reason,omitempty"`
}

// TraceRecord is TraceExplanation with nothing left out: the baseline ref and
// its resolution tier, the commit the diff measured against, every changed
// file and which of them no commit records, the root files that reached
// nobody, every seed in TraceExplanation's order, every edge in Projects
// order and every task-scoped project in Projects order.
//
// The terminal block is capped because it is read by a person. This record is
// read by a machine — a hosted run viewer, or an operator comparing a hosted
// plan with a local one — so it carries every line, and it is the same lines:
// both render one Trace in one order. Before it, the evidence existed
// only under --verbose on a terminal, elided after ten edges, and a hosted run
// that selected 71 projects where a local run selected 48 left no record of
// why.
func (s ImpactedSelection) TraceRecord() ImpactTraceRecord {
	record := ImpactTraceRecord{
		Baseline:         s.Baseline,
		BaselineSource:   string(s.BaselineSource),
		DiffBase:         s.DiffBase,
		ChangedFiles:     append([]string{}, s.ChangedFiles...),
		UncommittedFiles: s.UncommittedFiles,
		UnownedRootFiles: s.UnownedRootFiles,
		RunWrittenFiles:  s.RunWrittenFiles,
		Seeds:            make([]ImpactTraceSeed, 0, len(s.Trace.Seeds)),
		Edges:            make([]ImpactTraceEdge, 0, len(s.Trace.Edges)),
		Scopes:           make([]ImpactTraceScope, 0, len(s.Trace.Scopes)),
	}
	for _, seed := range s.orderedSeeds() {
		record.Seeds = append(record.Seeds, ImpactTraceSeed{
			Project: seed.project, File: filepath.ToSlash(seed.File), Kind: string(seed.Kind), Via: filepath.ToSlash(seed.Via),
		})
	}
	for _, p := range s.Projects {
		if edge, ok := s.Trace.Edges[p.ID]; ok {
			record.Edges = append(record.Edges, ImpactTraceEdge{
				Project: p.ID, From: edge.From, Kind: string(edge.Kind),
				Via: filepath.ToSlash(edge.Via), ContractSHA256: edge.ContractSHA256, Cause: string(edge.Cause),
			})
		}
		if scope := s.Trace.ScopeOf(p.ID); scope != nil {
			record.Scopes = append(record.Scopes, ImpactTraceScope{Project: p.ID, Tasks: append([]string{}, scope...)})
		}
	}
	for _, comparison := range s.RuntimeComparisons {
		record.RuntimeComparisons = append(record.RuntimeComparisons, impactTraceRuntime(comparison))
	}
	for _, comparison := range s.RootFileComparisons {
		record.RootFileComparisons = append(record.RootFileComparisons, impactTraceRootFile(comparison))
	}
	return record
}

// impactTraceDigestShown bounds the contract digest one edge line prints.
// Twelve hex digits tell two contracts apart at a glance; the session record
// carries all 64.
const impactTraceDigestShown = 12

// edgeEvidence renders the changed file an edge rests on, inside its edge
// line. A contract edge names the contract and its digest:
// ` services/catalog/schema/openapi.json sha256:0123456789ab`. An
// extension-consumer edge names what it carries before the file:
// ` runtime input tooling/extension-sdk/registrycred/install.go`, or
// ` task declaration go/extension/putnami.extension.json`. It is "" for an
// edge that names no file.
func edgeEvidence(edge model.ImpactEdge) string {
	if edge.Via == "" {
		return ""
	}
	evidence := " " + filepath.ToSlash(edge.Via)
	switch edge.Cause {
	case model.ImpactCauseRuntimeInput:
		evidence = " runtime input" + evidence
	case model.ImpactCauseTaskDeclaration:
		evidence = " task declaration" + evidence
	}
	if digest := edge.ContractSHA256; digest != "" {
		if len(digest) > impactTraceDigestShown {
			digest = digest[:impactTraceDigestShown]
		}
		evidence += " sha256:" + digest
	}
	return evidence
}

// impactTraceScopeTasksShown bounds the tasks one edge line names. A tool
// change scopes a consumer to every task that tool declares, which is forty
// entries on one line; the whole list is in the record.
const impactTraceScopeTasksShown = 4

// scopeSuffix renders a task-scoped project's scope inside its edge line, or
// "" for a full project: `[dependency; tasks build~describe, build~compile]`.
func scopeSuffix(scope []string) string {
	if len(scope) == 0 {
		return ""
	}
	shown, extra := scope, 0
	if len(shown) > impactTraceScopeTasksShown {
		shown, extra = shown[:impactTraceScopeTasksShown], len(shown)-impactTraceScopeTasksShown
	}
	suffix := "; tasks " + strings.Join(shown, ", ")
	if extra > 0 {
		suffix += fmt.Sprintf(" (+%d)", extra)
	}
	return suffix
}

// EventData is the record as a session event's data: its JSON members, so the
// live stream and the retained event log carry exactly the documented shape.
func (r ImpactTraceRecord) EventData() (data map[string]any) {
	// Strings and string slices only: the round trip cannot fail.
	encoded, _ := json.Marshal(r)
	_ = json.Unmarshal(encoded, &data)
	return data
}

// elideVia bounds one claim's evidence at impactTraceViaWidth, cutting at a
// pattern boundary so what is shown is a prefix of the real set rather than a
// truncated pattern that looks like a different one.
func elideVia(via string) string {
	if len(via) <= impactTraceViaWidth {
		return via
	}
	cut := strings.LastIndex(via[:impactTraceViaWidth], " ")
	if cut <= 0 {
		cut = impactTraceViaWidth
	}
	return via[:cut] + " …"
}

// traceHeader is TraceExplanation's first line. Per-kind counts omit kinds at
// zero, and a trace propagation added nothing to ends after "directly". The
// file count is the diff's, which is larger than the seeds' when a changed
// file reached nobody; a selection built without its diff counts the seeds'.
func (s ImpactedSelection) traceHeader() string {
	changed := len(s.ChangedFiles)
	if changed == 0 {
		files := make(map[string]bool)
		for _, seeds := range s.Trace.Seeds {
			for _, seed := range seeds {
				files[seed.File] = true
			}
		}
		changed = len(files)
	}
	header := fmt.Sprintf("  --impacted: %d changed file(s) reached %d project(s) directly",
		changed, len(s.Trace.Seeds))
	if len(s.Trace.Edges) == 0 {
		return header
	}
	byKind := make(map[model.ImpactEdgeKind]int)
	for _, edge := range s.Trace.Edges {
		byKind[edge.Kind]++
	}
	var parts []string
	for _, kind := range []model.ImpactEdgeKind{model.ImpactEdgeDependency, model.ImpactEdgeContract, model.ImpactEdgeExtensionConsumer} {
		if byKind[kind] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", kind, byKind[kind]))
		}
	}
	if scoped := len(s.Trace.Scopes); scoped > 0 {
		parts = append(parts, fmt.Sprintf("%d task-scoped", scoped))
	}
	return fmt.Sprintf("%s; propagation added %d (%s)", header, len(s.Trace.Edges), strings.Join(parts, ", "))
}

// orderedSeed is one seed line's worth of evidence: the claim and the project
// it claimed.
type orderedSeed struct {
	model.ImpactSeed
	project string
}

// orderedSeeds flattens Trace.Seeds into ChangedFiles order, then Projects
// order. A file the diff lists first is explained first, and within one file
// the projects come in workspace order — the order every other listing uses.
// A seed whose file is not in ChangedFiles (a hand-built trace) sorts after the
// diff, in first-seen order.
func (s ImpactedSelection) orderedSeeds() []orderedSeed {
	rank := make(map[string]int, len(s.ChangedFiles))
	for i, file := range s.ChangedFiles {
		if _, known := rank[file]; !known {
			rank[file] = i
		}
	}
	var seeds []orderedSeed
	for _, p := range s.Projects {
		for _, seed := range s.Trace.Seeds[p.ID] {
			if _, known := rank[seed.File]; !known {
				rank[seed.File] = len(rank)
			}
			seeds = append(seeds, orderedSeed{ImpactSeed: seed, project: p.ID})
		}
	}
	sort.SliceStable(seeds, func(i, j int) bool {
		return rank[seeds[i].File] < rank[seeds[j].File]
	})
	return seeds
}

// ImpactedSelectionForBaseline computes the impacted set and the evidence for
// it. It is what ImpactedProjectsWithBaseline is built from, and the surface a
// caller reaches for when "nothing was selected" needs a reason.
func ImpactedSelectionForBaseline(ws *model.Workspace, baseline string) (ImpactedSelection, error) {
	return ImpactedSelectionWithOptions(ws, baseline, ImpactedSelectionOptions{})
}

// ImpactedSelectionOptions refine one --impacted computation.
type ImpactedSelectionOptions struct {
	// Tasks resolves the selection onto tasks: each changed file selects the
	// tasks that read it, and propagation carries tasks instead of whole
	// projects. Nil keeps the project-level mapping, which is what a
	// caller that could not load the workspace's extensions gets.
	Tasks model.TaskImpactIndex
	// RunStart is the tree state the process recorded before it wrote anything
	// (git.UncommittedPaths). An uncommitted path that was not uncommitted
	// then, and that no commit since the base changed, was written by this run
	// and is left out of the diff (ImpactedSelection.RunWrittenFiles). Nil when
	// nothing was recorded: every uncommitted path then counts.
	RunStart []string
	// CompareRuntimes, when set, compares the runtime each candidate
	// extension project prepares from this tree with the one the diff's base
	// prepares. The candidates are the extensions whose runtime fired an
	// extension-consumer edge in the first walk without a changed file of
	// their own (runtimeCandidates). An extension it
	// answers Unchanged for fires no extension-consumer edge for a runtime
	// input (ChangeImpactOptions.UnchangedRuntimes); any other answer, and an
	// extension it does not answer for, leaves the edge as it was.
	CompareRuntimes func(candidates []string, diffBase string) []RuntimeComparison
	// ComparePins, when set and the diff changes the workspace lock, compares
	// each installed extension whose pin moved between the diff's base and the
	// tree with its base pin. The tasks of each answer's moved
	// runtime entries, or all of its tasks when the answer is Every, seed the
	// projects that may run them. Unset, a pin move seeds nothing.
	ComparePins func(diffBase string) []PinComparison
	// CompareToolchains, when set and the diff changes the workspace lock,
	// names for each loaded extension the runtime toolchain aliases whose
	// identity moved between the diff's base lock and the tree's. The tasks
	// that declare one, or every task of an answer whose Runtime is set, seed
	// the projects that may run them. Unset, a toolchain pin move seeds
	// nothing.
	CompareToolchains func(diffBase string) []ToolchainComparison
	// CompareRootFiles, when set and the diff changes files at the
	// workspace root, compares each watching project's share of them at the
	// diff base and in the tree (CompareRootFiles). A root-watched-file claim
	// whose shares it proves equal is dropped. Unset, every project
	// that watches a changed root file is claimed.
	CompareRootFiles func(diffBase string, files []string) RootFileImpact
}

// PinComparison is the answer ComparePins gives for one installed extension
// whose pin moved.
type PinComparison struct {
	// Extension is the extension's name.
	Extension string
	// Every is true when every task of the extension may have moved: the
	// files beside its executables changed, or the base pin could not be
	// compared (Reason says why).
	Every bool
	// MovedEntries are, sorted, the runtime entries whose tasks' key moved
	// when Every is false: "" names the main executable.
	MovedEntries []string
	// Reason says why Every is true, or is "" when it is not.
	Reason string
	// ProbeMoved is true when the extension answers the workspace probe and
	// the executable that answers it may have moved (Every, or the main
	// executable among MovedEntries). The probe's answers enter the metadata
	// digest every task of a project keys on, so each project the extension
	// answers for re-keys whole.
	ProbeMoved bool
}

// PinComparisonsExplanation names, in one line, the moved pins and what
// each selected. Empty when no pin moved.
func (s ImpactedSelection) PinComparisonsExplanation() string {
	if len(s.PinComparisons) == 0 {
		return ""
	}
	parts := make([]string, 0, len(s.PinComparisons))
	for _, pin := range s.PinComparisons {
		switch {
		case pin.ProbeMoved:
			parts = append(parts, pin.Extension+" re-keys every task of each project it describes (its workspace probe may answer differently)")
		case pin.Every:
			parts = append(parts, pin.Extension+" re-keys every task ("+pin.Reason+")")
		case len(pin.MovedEntries) == 0:
			parts = append(parts, pin.Extension+" re-keys no task")
		default:
			names := make([]string, len(pin.MovedEntries))
			for i, entry := range pin.MovedEntries {
				if entry == "" {
					entry = "main"
				}
				names[i] = entry
			}
			parts = append(parts, pin.Extension+" re-keys the tasks of its "+strings.Join(names, ", ")+" executable")
		}
	}
	return "  --impacted: the lock moved extension pins: " + strings.Join(parts, "; ") + "."
}

// answersFor reports whether the workspace probe of the extension named
// extensionName may answer for the project: the project carries its metadata
// block, names it among its extensions or dependencies, or may run one of its
// tasks, as a project an extension declared for the whole workspace does
// where its activation files are. A project the probe stopped answering for,
// and that runs none of the extension's tasks, is not found.
func answersFor(project *model.Project, extensionName string, pinned pinnedTasksIndex) bool {
	if _, ok := project.Metadata[extensionName]; ok {
		return true
	}
	if slices.Contains(project.Extensions, extensionName) || slices.Contains(project.Dependencies, extensionName) {
		return true
	}
	return pinned == nil || len(pinned.PinnedTasksIn(project.ID, extensionName, true, nil)) > 0
}

// pinSeeds resolves the answers of ComparePins onto the projects that may run
// the tasks they moved. Without an index that names an extension's tasks, a
// moved pin seeds every project whole.
func pinSeeds(ws *model.Workspace, index model.TaskImpactIndex, pins []PinComparison) []model.PinSeed {
	var seeds []model.PinSeed
	pinned, _ := index.(pinnedTasksIndex)
	for _, pin := range pins {
		if !pin.Every && !pin.ProbeMoved && len(pin.MovedEntries) == 0 {
			continue
		}
		entries := make(map[string]bool, len(pin.MovedEntries))
		for _, entry := range pin.MovedEntries {
			entries[entry] = true
		}
		for _, p := range ws.Projects {
			seed := model.PinSeed{Project: p.ID, File: lockfile.LockFilename, Extension: pin.Extension}
			if pin.ProbeMoved && answersFor(p, pin.Extension, pinned) {
				seed.Whole = true
			} else if pinned != nil {
				seed.Tasks = pinned.PinnedTasksIn(p.ID, pin.Extension, pin.Every, entries)
				if len(seed.Tasks) == 0 {
					continue
				}
			}
			seeds = append(seeds, seed)
		}
	}
	return seeds
}

// RuntimeComparison is the answer CompareRuntimes gives for one extension
// project: whether its prepared runtime is byte for byte the one the diff's
// base prepares, or why it could not say.
type RuntimeComparison struct {
	// Project is the extension project's ID.
	Project string
	// Unchanged is true only when both runtimes were prepared and their
	// contents are identical.
	Unchanged bool
	// Reason says why Unchanged is false: the base runtime is not in the
	// artifact store, a preparation failed, or the contents differ.
	Reason string
}

// ImpactedSelectionWithOptions is ImpactedSelectionForBaseline refined by
// opts. The diff leaves out the paths Putnami writes (putnamiWrittenPath) and
// the paths this run wrote (ImpactedSelectionOptions.RunStart) before any of
// it reaches the mapping.
func ImpactedSelectionWithOptions(
	ws *model.Workspace,
	baseline string,
	opts ImpactedSelectionOptions,
) (ImpactedSelection, error) {
	tasks := opts.Tasks
	resolved, err := ResolveImpactedBaselineDetailed(ws, baseline)
	if err != nil {
		return ImpactedSelection{}, err
	}

	diff, err := git.DiffWorkingTree(ws.Root, resolved.Ref)
	if err != nil {
		return ImpactedSelection{Baseline: resolved.Ref, BaselineSource: resolved.Source}, err
	}
	runWritten := excludeRunWrittenPaths(ws.Root, &diff, opts.RunStart)

	if len(diff.Files) == 0 {
		return ImpactedSelection{
			Baseline: resolved.Ref, BaselineSource: resolved.Source, DiffBase: diff.Base, RunWrittenFiles: runWritten,
		}, nil
	}
	// A moved extension pin re-keys the tasks whose implementation digest
	// moved with it, though no file they read changed.
	var pins []PinComparison
	var seeds []model.PinSeed
	if opts.ComparePins != nil && slices.Contains(diff.Files, lockfile.LockFilename) {
		pins = opts.ComparePins(diff.Base)
		sort.Slice(pins, func(i, j int) bool { return pins[i].Extension < pins[j].Extension })
		seeds = pinSeeds(ws, tasks, pins)
	}
	// A moved toolchain pin re-keys the tasks whose key holds the toolchain's
	// identity, by the toolchains each task declares.
	var toolchains []ToolchainComparison
	if opts.CompareToolchains != nil && slices.Contains(diff.Files, lockfile.LockFilename) {
		toolchains = opts.CompareToolchains(diff.Base)
		seeds = append(seeds, toolchainSeeds(ws, tasks, toolchains)...)
	}
	// A change to an extension's manifest is measured against the manifest the
	// diff's base records (TaskImpactIndex.TasksOfManifestChange).
	tasks = withManifestBaseline(tasks, func(path string) ([]byte, bool) {
		return git.FileAtRevision(ws.Root, diff.Base, path)
	})

	// A changed root file reaches only the projects whose share of it moved.
	var rootFiles RootFileImpact
	if opts.CompareRootFiles != nil {
		var changedRoot []string
		for _, file := range diff.Files {
			if !strings.Contains(file, "/") {
				changedRoot = append(changedRoot, file)
			}
		}
		if len(changedRoot) > 0 {
			rootFiles = opts.CompareRootFiles(diff.Base, changedRoot)
		}
	}

	// An index that expands input selectors asks each extension once for the
	// projects the diff falls in, before the mapping reads them path by path.
	if primer, ok := tasks.(interface{ PrimeChangedPaths(paths []string) }); ok {
		primer.PrimeChangedPaths(diff.Files)
	}

	// The git diff is the only thing --impacted owns; everything after it — the
	// file→project mapping, cross-project assets, and graph propagation — is the
	// shared calculation in the model package, which the watch loop replans
	// against too.
	impact := model.TraceChangeImpact(ws, diff.Files, model.ChangeImpactOptions{
		Tasks: tasks, PinSeeds: seeds, UnreachedRootFiles: rootFiles.Unreached,
	})
	var comparisons []RuntimeComparison
	if opts.CompareRuntimes != nil {
		if candidates := runtimeCandidates(impact); len(candidates) > 0 {
			comparisons = opts.CompareRuntimes(candidates, diff.Base)
			unchanged := make(map[string]bool, len(comparisons))
			for _, comparison := range comparisons {
				if comparison.Unchanged {
					unchanged[comparison.Project] = true
				}
			}
			// A second walk with the proof: the cut-off edges select nothing,
			// and everything they alone reached leaves the selection.
			if len(unchanged) > 0 {
				impact = model.TraceChangeImpact(ws, diff.Files, model.ChangeImpactOptions{
					Tasks: tasks, UnchangedRuntimes: unchanged, PinSeeds: seeds, UnreachedRootFiles: rootFiles.Unreached,
				})
			}
		}
	}
	return ImpactedSelection{
		RuntimeComparisons:   comparisons,
		PinComparisons:       pins,
		ToolchainComparisons: toolchains,
		RootFileComparisons:  rootFiles.Comparisons,
		Projects:             impact.Projects,
		Baseline:             resolved.Ref,
		BaselineSource:       resolved.Source,
		DiffBase:             diff.Base,
		ChangedFiles:         diff.Files,
		UncommittedFiles:     diff.Uncommitted,
		UnownedRootFiles:     impact.UnownedRootFiles,
		RunWrittenFiles:      runWritten,
		Trace:                impact.Trace,
	}, nil
}

// excludeRunWrittenPaths removes from diff the paths Putnami writes and the
// uncommitted paths this run wrote since runStart, and returns the second set,
// sorted. A path the run rewrote that a commit since the base also changed
// stays: the commit is a change on its own.
func excludeRunWrittenPaths(root string, diff *git.WorkingTreeDiff, runStart []string) []string {
	var candidates map[string]bool
	if runStart != nil {
		before := make(map[string]bool, len(runStart))
		for _, path := range runStart {
			before[path] = true
		}
		for _, path := range diff.Uncommitted {
			if !before[path] && !putnamiWrittenPath(path) {
				if candidates == nil {
					candidates = make(map[string]bool)
				}
				candidates[path] = true
			}
		}
	}
	if len(candidates) > 0 {
		// The committed side of the diff keeps a candidate: only a path no
		// commit since the base changed is the run's alone. When git cannot
		// say, every candidate stays.
		committed, err := git.DiffCommitFiles(root, diff.Base, "HEAD")
		if err != nil {
			candidates = nil
		}
		for _, path := range committed {
			delete(candidates, path)
		}
	}
	keep := func(path string) bool { return !putnamiWrittenPath(path) && !candidates[path] }
	diff.Files = slices.DeleteFunc(diff.Files, func(path string) bool { return !keep(path) })
	diff.Uncommitted = slices.DeleteFunc(diff.Uncommitted, func(path string) bool { return !keep(path) })
	if len(diff.Uncommitted) == 0 {
		diff.Uncommitted = nil
	}
	if len(candidates) == 0 {
		return nil
	}
	written := make([]string, 0, len(candidates))
	for path := range candidates {
		written = append(written, path)
	}
	sort.Strings(written)
	return written
}

// ResolveImpactedBaselineDetailed applies Putnami's --impacted baseline
// precedence: explicit flag, workspace config baseline, nearest configured epic
// branch, trunk (origin/HEAD, origin/main, origin/master), local main/master, then the upstream
// tracking ref — never the current branch itself. It returns the resolution
// tier too, for callers that explain fallback choices.
func ResolveImpactedBaselineDetailed(ws *model.Workspace, explicit string) (git.ResolvedBaseline, error) {
	if ws == nil {
		return git.ResolvedBaseline{}, fmt.Errorf("workspace is nil")
	}
	baseline := strings.TrimSpace(explicit)
	fromConfig := false
	var epicBranches []string
	if ws.Config != nil {
		if baseline == "" {
			baseline = strings.TrimSpace(ws.Config.Baseline)
			fromConfig = baseline != ""
		}
		epicBranches = ws.Config.EpicBranches
	}
	resolved, err := git.ResolveBaselineDetailed(ws.Root, baseline, epicBranches)
	if err == nil && fromConfig {
		resolved.Source = git.BaselineSourceConfig
	}
	return resolved, err
}

// runtimeCandidates lists the extensions a selection compares with the diff
// base's: those whose runtime fired an extension-consumer edge in the first
// walk (ImpactTrace.RuntimeEdges), minus the seeds, which are never cut off,
// but for a seed only moved pins claimed (model.PinOnlySeeds).
func runtimeCandidates(impact model.ImpactResult) []string {
	candidates := make([]string, 0, len(impact.Trace.RuntimeEdges))
	pinOnly := model.PinOnlySeeds(impact.Trace.Seeds)
	for _, id := range impact.Trace.RuntimeEdges {
		if _, seeded := impact.Trace.Seeds[id]; !seeded || pinOnly[id] {
			candidates = append(candidates, id)
		}
	}
	return candidates
}

// RuntimeComparisonsExplanation names, in one line, the extensions whose
// unchanged runtime fired no extension-consumer edge, and the ones the
// selection could not compare, with the first reason. Empty when nothing was
// compared.
func (s ImpactedSelection) RuntimeComparisonsExplanation() string {
	if len(s.RuntimeComparisons) == 0 {
		return ""
	}
	var unchanged, other []string
	for _, comparison := range s.RuntimeComparisons {
		if comparison.Unchanged {
			unchanged = append(unchanged, comparison.Project)
			continue
		}
		other = append(other, comparison.Project+" ("+comparison.Reason+")")
	}
	var parts []string
	if len(unchanged) > 0 {
		parts = append(parts, "the runtime of "+strings.Join(unchanged, ", ")+" is the one the diff's base prepares, so their consumers do not re-run their tasks")
	}
	if len(other) > 0 {
		parts = append(parts, "compared and kept: "+strings.Join(other, ", "))
	}
	return "  --impacted: " + strings.Join(parts, "; ") + "."
}
