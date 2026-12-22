package cachekey

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
)

// KeyInputs reads the file inputs of a plan's cache keys under one
// invocation's command parameters, with the resolver the keys expand their
// input selectors through.
type KeyInputs struct {
	Workspace     *workspacemodel.Workspace
	CommandParams map[string]any
	Resolver      store.InputResolver
}

// reads returns the selection of every file a job's cache key reads: its
// project and workspace patterns, its closure patterns in every member of the
// closure, its generate assets, and the same inputs of the producing action the
// key of an invocation-scoped resource's consumer folds. It reads the
// declarations ComputeJobCacheHashWith keys, through the same helpers.
func (k KeyInputs) reads(job *jobmodel.ScheduledJob, scanner *selectionScanner) []fileSelection {
	if k.Workspace == nil || job == nil || job.JobDef == nil || job.Project == nil {
		return nil
	}
	files, workspaceFiles := KeyFilePatterns(k.Workspace, job, k.CommandParams)
	expander := JobInputExpander(k.Workspace, job, k.CommandParams, k.Resolver)
	reads := []fileSelection{scanner.Select(filepath.Join(k.Workspace.Root, job.Project.Path), files, expander)}
	if len(workspaceFiles) > 0 {
		reads = append(reads, scanner.Select(k.Workspace.Root, workspaceFiles, nil))
	}
	if patterns := closureKeyPatterns(job); len(patterns) > 0 {
		for _, member := range ProjectDependencyClosure(k.Workspace, job.Project) {
			stopped := workspacemodel.StopAtNestedRoots(k.Workspace, member, patterns, job.ReadsNestedProjects())
			reads = append(reads, scanner.Select(filepath.Join(k.Workspace.Root, member.Path), stopped, nil))
		}
	}
	if assets := GenerateAssetFiles(k.Workspace, job); len(assets) > 0 {
		reads = append(reads, regionSelection(store.PathsRegion(assets)))
	}
	if job.InvocationProducer != nil {
		reads = append(reads, k.reads(job.InvocationProducer, scanner)...)
	}
	return reads
}

// plannedWrites is where a planned job may write a file another job's key
// reads: its declared outputs, resolved before it runs, and for a source
// rewriter the region of every input its own key reads, since it rewrites the
// sources it reads.
type plannedWrites struct {
	outputs   []plannedWrite
	rewritten []store.InputRegion
}

func (k KeyInputs) writes(job *jobmodel.ScheduledJob, scanner *selectionScanner) plannedWrites {
	writes := plannedWrites{outputs: declaredOutputWrites(WorkspaceRoots{Root: k.Workspace.Root}, job, &jobmodel.JobResult{})}
	for i, output := range writes.outputs {
		writes.outputs[i] = output.withRegion()
	}
	switch {
	case RewritesSourcesAnywhere(job):
		// A source rewriter rewrites the sources of its own project, the
		// project-scoped resource the planner serializes it on: a read
		// region wholly outside the project, a workspace config file or a
		// closure member's files, is not one it rewrites.
		project := store.PathsRegion([]string{filepath.Join(k.Workspace.Root, job.Project.Path)})
		for _, read := range k.reads(job, scanner) {
			if region := read.Region(); WritesWorkspaceSources(job) || region.Overlaps(project) {
				writes.rewritten = append(writes.rewritten, region)
			}
		}
	case len(DeclaredRewrites(job)) > 0:
		// A task that names the files it rewrites writes those alone.
		writes.rewritten = append(writes.rewritten, store.PathsRegion(RewrittenFilePaths(k.Workspace.Root, job)))
	}
	return writes
}

// ReadsAny reports whether a write of any of paths, absolute file paths, can
// change a file job's key reads, or which files it reads, as PlanKeyMovement
// decides it for a planned writer of them.
func (k KeyInputs) ReadsAny(job *jobmodel.ScheduledJob, paths []string) bool {
	if k.Workspace == nil || job == nil || job.JobDef == nil || job.Project == nil || len(paths) == 0 {
		return false
	}
	var scanner selectionScanner
	var writes plannedWrites
	for _, path := range paths {
		writes.outputs = append(writes.outputs, plannedWrite{Path: path}.withRegion())
	}
	return reachedBy(widenedFor(k.reads(job, &scanner), []plannedWrites{writes}), writes)
}

// ChangeReach weighs paths changed before a run against the keys of its plan,
// as ReadsAny does for each, with one scanner for every job it weighs, and
// directories no journal names a write below.
type ChangeReach struct {
	inputs    KeyInputs
	scanner   selectionScanner
	writes    []plannedWrites
	unentered []string
	// regions are those of unentered, computed once.
	regions []store.InputRegion
	// reads holds the selections of each job weighed (KeyInputs.reads),
	// computed once: Reached, ReadsWithin and WrittenBy weigh the same
	// job's reads, and Prime computes them ahead.
	reads map[*jobmodel.ScheduledJob][]fileSelection
}

// readsOf returns job's selections, computed once.
func (c *ChangeReach) readsOf(job *jobmodel.ScheduledJob) []fileSelection {
	if reads, ok := c.reads[job]; ok {
		return reads
	}
	reads := c.inputs.reads(job, &c.scanner)
	if c.reads == nil {
		c.reads = make(map[*jobmodel.ScheduledJob][]fileSelection)
	}
	c.reads[job] = reads
	return reads
}

// Prime computes the selections of jobs on up to workers goroutines, ahead
// of the calls that weigh them. The jobs of one project share a goroutine and
// a scanner, which memoizes the regions their patterns share. A selection
// reads the files it weighs the same whichever scanner made it. A
// ChangeReach is otherwise used from one goroutine, and Prime returns once
// every selection is computed.
func (c *ChangeReach) Prime(jobs []*jobmodel.ScheduledJob, workers int) {
	if c.inputs.Workspace == nil {
		return
	}
	var groups [][]*jobmodel.ScheduledJob
	index := map[*workspacemodel.Project]int{}
	for _, job := range jobs {
		if job == nil || job.JobDef == nil || job.Project == nil {
			continue
		}
		if _, done := c.reads[job]; done {
			continue
		}
		i, ok := index[job.Project]
		if !ok {
			i = len(groups)
			index[job.Project] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], job)
	}
	if len(groups) == 0 {
		return
	}
	workers = max(1, min(workers, len(groups)))
	results := make([][][]fileSelection, len(groups))
	next := make(chan int, len(groups))
	for i := range groups {
		next <- i
	}
	close(next)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scanner := &selectionScanner{}
			for i := range next {
				results[i] = make([][]fileSelection, len(groups[i]))
				for j, job := range groups[i] {
					results[i][j] = c.inputs.reads(job, scanner)
				}
			}
		}()
	}
	wg.Wait()
	if c.reads == nil {
		c.reads = make(map[*jobmodel.ScheduledJob][]fileSelection, len(jobs))
	}
	for i, group := range groups {
		for j, job := range group {
			c.reads[job] = results[i][j]
		}
	}
}

// ReadsWithin reports whether every file job's key reads lies at or under
// root, through any link on the roots of its selections: a key that reads
// elsewhere reads files no snapshot of the worktree witnesses.
func (c *ChangeReach) ReadsWithin(job *jobmodel.ScheduledJob, root string) bool {
	if c.inputs.Workspace == nil || job == nil || job.JobDef == nil || job.Project == nil {
		return false
	}
	for _, read := range c.readsOf(job) {
		if !read.Region().Within(root) {
			return false
		}
	}
	return true
}

// NewChangeReach weighs paths, absolute, against the keys inputs reads. A
// path whose trees entry is set may have changed anywhere at or under it.
// Each of unentered is a directory the store's walk does not enter below a
// search root, which may have changed anywhere (fileSelection.readsUnder).
func NewChangeReach(inputs KeyInputs, paths []string, trees []bool, unentered []string) *ChangeReach {
	c := &ChangeReach{inputs: inputs, writes: make([]plannedWrites, len(paths)), unentered: unentered}
	for _, dir := range unentered {
		c.regions = append(c.regions, store.PathsRegion([]string{dir}))
	}
	for i, path := range paths {
		tree := i < len(trees) && trees[i]
		c.writes[i].outputs = []plannedWrite{plannedWrite{Path: path, Tree: tree}.withRegion()}
	}
	return c
}

// Reached returns the indexes of the paths whose write can change a file
// job's key reads, or which files it reads, in order, then len(paths) plus
// the index of each unentered directory it may read under; nil when none.
func (c *ChangeReach) Reached(job *jobmodel.ScheduledJob) []int {
	if c.inputs.Workspace == nil || job == nil || job.JobDef == nil || job.Project == nil {
		return nil
	}
	reads := c.readsOf(job)
	var reached []int
	for i, writes := range c.writes {
		overlaps := false
		for _, read := range reads {
			if read.Region().Overlaps(writes.outputs[0].Region()) {
				overlaps = true
				break
			}
		}
		if overlaps && reachedBy(widenedFor(reads, []plannedWrites{writes}), writes) {
			reached = append(reached, i)
		}
	}
	for i, dir := range c.unentered {
		for _, read := range reads {
			if read.readsUnder(dir, c.regions[i]) {
				reached = append(reached, len(c.writes)+i)
				break
			}
		}
	}
	return reached
}

// WrittenBy reports whether writer, a planned job, may write a file reader's
// key reads, or change which files it reads, as PlanKeyMovement decides it.
func (c *ChangeReach) WrittenBy(writer, reader *jobmodel.ScheduledJob) bool {
	if c.inputs.Workspace == nil || writer == nil || reader == nil || writer == reader ||
		writer.JobDef == nil || writer.Project == nil || reader.JobDef == nil || reader.Project == nil {
		return false
	}
	writes := c.inputs.writes(writer, &c.scanner)
	return reachedBy(widenedFor(c.readsOf(reader), []plannedWrites{writes}), writes)
}

// reachedBy reports whether writes can change a file one of reads selects.
func reachedBy(reads []fileSelection, writes plannedWrites) bool {
	for _, read := range reads {
		for _, output := range writes.outputs {
			if read.Reaches(output) {
				return true
			}
		}
		for _, region := range writes.rewritten {
			if read.Region().Overlaps(region) {
				return true
			}
		}
	}
	return false
}

// widenedFor returns reads with every selection one of whose input selectors
// computed its expansion from a basis one of writes can reach bounded by its
// region alone: its narrower bound holds only while every path that basis
// selects, through a content or a listing set, stays as it is.
func widenedFor(reads []fileSelection, writes []plannedWrites) []fileSelection {
	widened := make([]fileSelection, len(reads))
	for i, read := range reads {
		widened[i] = read
		if basisReached(read, writes) {
			widened[i] = read.Widened()
		}
	}
	return widened
}

func basisReached(read fileSelection, writes []plannedWrites) bool {
	for _, write := range writes {
		for _, output := range write.outputs {
			if read.ReachesBasis(output) {
				return true
			}
		}
		for _, region := range write.rewritten {
			if read.ReachesBasisIn(region) {
				return true
			}
		}
	}
	return false
}

// DeclaredOutputPaths returns the absolute path of every durable output job
// declares. A literal path is joined to its root. A path a port reports is
// read from the result's data; an output whose port reported nothing usable —
// in a task's result, or in the empty result of a task that has not run yet —
// contributes its within bound, or its whole root when it declares none,
// because the task may write anywhere beneath it.
// An output under a root this CLI cannot resolve contributes the workspace
// root. Invocation-scoped outputs live in the invocation's private tree, which
// no key reads.
func DeclaredOutputPaths(roots WorkspaceRoots, job *jobmodel.ScheduledJob, result *jobmodel.JobResult) []string {
	writes := declaredOutputWrites(roots, job, result)
	if writes == nil {
		return nil
	}
	paths := make([]string, 0, len(writes))
	for _, write := range writes {
		paths = append(paths, write.Path)
	}
	return paths
}

// declaredOutputWrites returns DeclaredOutputPaths as planned writes, sorted by
// path: a file output writes its path, and any other output may write anywhere
// at or under its path. A pathFrom output whose port reported no path may write
// anywhere under its within bound, or under its root when it declares none; one
// whose port reported a path it cannot use may write anywhere under its root.
func declaredOutputWrites(roots WorkspaceRoots, job *jobmodel.ScheduledJob, result *jobmodel.JobResult) []plannedWrite {
	declaration := jobmodel.TaskDeclarationOf(job)
	if declaration == nil {
		return nil
	}
	writes := make([]plannedWrite, 0, len(declaration.Outputs))
	for _, output := range declaration.Outputs {
		if output.IsInvocationScoped() {
			continue
		}
		base, ok := roots.OutputRoot(job, output.EffectiveRoot())
		if !ok {
			base = roots.Root
		}
		rel, resolved, err := declaredOutputPath(output, result.Data)
		_, reported := declaredPortPathValue(result.Data, output.PathFrom)
		switch bound := output.WithinBound(); {
		case err == nil && resolved:
			writes = append(writes, plannedWrite{
				Path: filepath.Join(base, filepath.FromSlash(rel)),
				Tree: output.Kind != extensionmodel.OutputKindFile,
			})
		case bound != "" && !reported:
			writes = append(writes, plannedWrite{Path: filepath.Join(base, filepath.FromSlash(bound)), Tree: true})
		default:
			writes = append(writes, plannedWrite{Path: base, Tree: true})
		}
	}
	sort.Slice(writes, func(i, j int) bool { return writes[i].Path < writes[j].Path })
	return writes
}

// RestoredOutputPaths returns the absolute path of every output a task-owned
// entry records, present or recorded empty: every path its restore rewrites or
// clears.
func RestoredOutputPaths(roots WorkspaceRoots, job *jobmodel.ScheduledJob, entry *store.TaskEntry) []string {
	return outputPaths(roots, job, entry, nil)
}

// WrittenOutputPaths is RestoredOutputPaths for the outputs written names, the
// ones a completed restore wrote: none when written is empty.
func WrittenOutputPaths(roots WorkspaceRoots, job *jobmodel.ScheduledJob, entry *store.TaskEntry, written map[string]bool) []string {
	if len(written) == 0 {
		return nil
	}
	return outputPaths(roots, job, entry, written)
}

func outputPaths(roots WorkspaceRoots, job *jobmodel.ScheduledJob, entry *store.TaskEntry, only map[string]bool) []string {
	if entry == nil {
		return nil
	}
	paths := make([]string, 0, len(entry.Outputs))
	for _, output := range entry.Outputs {
		if only != nil && !only[output.ID] {
			continue
		}
		base, ok := roots.OutputRoot(job, output.Root)
		if !ok {
			base = roots.Root
		}
		paths = append(paths, filepath.Join(base, filepath.FromSlash(output.Path)))
	}
	sort.Strings(paths)
	return paths
}

// KeyMovement is one plan's answer to "may the key this job computes before
// any task runs differ from the key it computes when it starts?".
type KeyMovement struct {
	// Writers maps a job key to the other planned jobs that may write a file
	// its key reads, or change which files it reads, sorted.
	Writers map[string][]string
	// Moving holds every job that has such a writer, every job with an
	// artifact input, and every job whose key folds the key of a moving job
	// (CacheKeyDependencies).
	Moving map[string]bool
}

// PlanKeyMovement decides KeyMovement for planned, from the declarations and
// the expansions of their input selectors in the tree as it stands. A writer counts whatever
// its place in the schedule, and when one of its writes can reach a file the
// key selects (fileSelection), so a job is reported moving whenever it
// cannot be shown not to be.
func PlanKeyMovement(inputs KeyInputs, planned []*jobmodel.ScheduledJob) KeyMovement {
	movement := KeyMovement{Writers: make(map[string][]string), Moving: make(map[string]bool)}
	if inputs.Workspace == nil {
		return movement
	}
	keyed := func(job *jobmodel.ScheduledJob) bool {
		return job != nil && job.JobDef != nil && job.Project != nil
	}
	var scanner selectionScanner
	var index store.RegionIndex
	writes := make(map[string]plannedWrites, len(planned))
	for _, job := range planned {
		if !keyed(job) {
			continue
		}
		key := job.Key()
		jobWrites := inputs.writes(job, &scanner)
		writes[key] = jobWrites
		for _, output := range jobWrites.outputs {
			index.Add(key, output.Region())
		}
		for _, region := range jobWrites.rewritten {
			index.Add(key, region)
		}
	}

	dependents := make(map[string][]string, len(planned))
	var queue []string
	for _, job := range planned {
		if !keyed(job) {
			continue
		}
		key := job.Key()
		for _, dependency := range CacheKeyDependencies(job) {
			dependents[dependency] = append(dependents[dependency], key)
		}
		reads := inputs.reads(job, &scanner)
		regions := make([]store.InputRegion, 0, len(reads))
		for _, read := range reads {
			regions = append(regions, read.Region())
		}
		var candidates []string
		var candidateWrites []plannedWrites
		for _, writer := range index.Overlapping(regions...) {
			if writer != key {
				candidates = append(candidates, writer)
				candidateWrites = append(candidateWrites, writes[writer])
			}
		}
		reads = widenedFor(reads, candidateWrites)
		for i, writer := range candidates {
			if reachedBy(reads, candidateWrites[i]) {
				movement.Writers[key] = append(movement.Writers[key], writer)
			}
		}
		// A key that folds an artifact folds its producer's key until the
		// producer published the artifact's digest (artifact_inputs.go), so
		// the key it computes when it starts is another one.
		if len(movement.Writers[key]) > 0 || len(job.ArtifactInputs) > 0 {
			movement.Moving[key] = true
			queue = append(queue, key)
		}
	}
	for len(queue) > 0 {
		key := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, dependent := range dependents[key] {
			if !movement.Moving[dependent] {
				movement.Moving[dependent] = true
				queue = append(queue, dependent)
			}
		}
	}
	return movement
}

// JobsByKey indexes planned by job key.
func JobsByKey(planned []*jobmodel.ScheduledJob) map[string]*jobmodel.ScheduledJob {
	byKey := make(map[string]*jobmodel.ScheduledJob, len(planned))
	for _, job := range planned {
		if job != nil {
			byKey[job.Key()] = job
		}
	}
	return byKey
}

// OutputsReachedBy reports whether a write, a creation or a removal of any of
// paths, absolute, can change a durable output job declares: a path at, under
// or above one, resolved as declaredOutputWrites resolves them before the job
// runs.
func OutputsReachedBy(roots WorkspaceRoots, job *jobmodel.ScheduledJob, paths []string) bool {
	for _, output := range declaredOutputWrites(roots, job, &jobmodel.JobResult{}) {
		for _, path := range paths {
			if pathWithin(path, output.Path) || pathWithin(output.Path, path) {
				return true
			}
		}
	}
	return false
}

// pathWithin reports whether path is dir or lies below it.
func pathWithin(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
