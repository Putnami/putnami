// Declared-output drift.
//
// A declared output carrying `drift` is bytes the repository COMMITS — a
// generated client, a schema sidecar — and the question it asks is whether the
// committed bytes still equal what the current inputs generate. Only the
// writer can answer that, and only at the moment it writes: anything that runs
// later in the session reads a tree the generator, or a cache restore of its
// entry, has already rewritten. So the engine takes the reference IMMEDIATELY
// BEFORE the task writes, on both paths that write:
//
//   - EXECUTED: prepareTask snapshots the output before the subprocess starts (and
//     before the preBuild hook, which is part of the run from the worktree's
//     point of view); closeTask compares after finalizeExecutedJob.
//   - RESTORED: restoreDeclaredCacheHit snapshots the recorded destination
//     before materializeDeclaredOutputs swaps the staged tree in, and compares
//     after it.
//
// Both compare the same two things — the digest of every file at the output
// path before, and after — so a cold run and a warm run reach one verdict. That
// is what lets a fresh CI checkout of stale committed bytes fail from the
// restore path (the entry was published by the run that regenerated them).
//
// # The reference for a pathFrom output
//
// A literal path names its own snapshot. A pathFrom output's path is unknown
// until the task reports it, so its reference is a digest of the whole root the
// output resolves under, taken before the run, and the resolved path is looked
// up in it afterwards. Validation admits the policy on a pathFrom output under
// the PROJECT root only (protocols/extension), so the root walked here is
// always one project tree. Dot-directories and the package's project-walk
// exclusions are skipped on BOTH sides of the comparison, so the two walks see
// the same set.
//
// # A first generation
//
// An output that held no bytes before the run has nothing to drift from: it is
// a new project's first generation, or an output nobody committed. Outside a
// hosted run (SchedulerConfig.FirstGenerationTrackedOnly), the Git index tells
// them apart: when it tracks no file under the output's root, the project is
// one nobody committed yet, as after `putnami init`, and the first generation
// reports nothing. When it tracks one, a developer's machine warns
// and asks for the commit, and CI fails under `fail`
// (SchedulerConfig.FirstGenerationFails). In a hosted run, where the
// checkout is what the repository holds, `fail` keeps failing. A workspace
// outside Git, or a host without git, tracks nothing. An index the run cannot
// read for another reason proves nothing: the first generation warns, or fails
// in CI with the error in the diagnostic.
//
// # What never happens here
//
// The reference and the verdict are facts about the worktree the task ran in,
// not about its inputs: neither is a cache-key input (TestDriftReferenceIs
// NeverACacheKeyInput), the diagnostic is appended AFTER the entry is published
// so it never travels in an entry, and a drift failure is never recorded as a
// replayable failure (recordableFailure). The task's SUCCESSFUL entry is still
// published under `fail`: the next run hits it and judges the — now
// regenerated — worktree again.
package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	runtimeproto "go.putnami.dev/protocol/runtime"
	"go.putnami.dev/sdk/extension/gitread"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
)

// driftReportedPaths bounds how many differing paths one diagnostic lists. The
// counts are always complete; the list is what a terminal reader can use.
const driftReportedPaths = 20

// driftTree is the digest of every regular file under one root, keyed by the
// slash-form path relative to that root. A root that is itself a regular file
// digests under the key "". A symlink digests as its target string, so a
// relinked output is a change without following the link out of the tree.
type driftTree map[string]string

// driftReference is the pre-write snapshot for one task, keyed by declared
// output id. Each entry records the root it was walked from, so a pathFrom
// output resolved afterwards can be located inside it.
type driftReference struct {
	entries map[string]driftReferenceEntry
}

type driftReferenceEntry struct {
	output extensionmodel.DeclaredOutput
	// base is the absolute directory the snapshot was walked from: the output
	// path itself for a literal output, the project root for a pathFrom one.
	base string
	// baseIsRoot reports that base is the output's ROOT (pathFrom): the resolved
	// output path is then a subpath of base, looked up by prefix.
	baseIsRoot bool
	tree       driftTree
	err        error
}

// snapshotExecutedDrift takes the reference for a task about to execute, or
// returns nil when the task polices nothing. The root is resolved exactly as
// declared capture resolves it (cachekey.WorkspaceRoots.OutputRoot), so the snapshot
// and the capture agree about where the output lives.
func (s *Scheduler) snapshotExecutedDrift(job *jobmodel.ScheduledJob) *driftReference {
	ids := cachekey.PolicedOutputs(job)
	if len(ids) == 0 {
		return nil
	}
	declaration := jobmodel.TaskDeclarationOf(job)
	roots := s.outputRoots()
	reference := &driftReference{entries: make(map[string]driftReferenceEntry, len(ids))}
	for _, id := range ids {
		output := declaration.Outputs[id]
		base, ok := roots.OutputRoot(job, output.EffectiveRoot())
		if !ok {
			reference.entries[id] = driftReferenceEntry{output: output, err: fmt.Errorf("unknown root %q", output.EffectiveRoot())}
			continue
		}
		entry := driftReferenceEntry{output: output, base: base}
		if output.PathFrom != "" {
			// The path is unknown until the task reports it: digest the whole root.
			entry.baseIsRoot = true
			entry.tree, entry.err = walkDriftTree(base, nil)
		} else {
			rel, err := extensionmodel.NormalizeOutputPath(output.Path)
			if err != nil {
				entry.err = err
			} else {
				entry.base = filepath.Join(base, filepath.FromSlash(rel))
				entry.tree, entry.err = walkDriftTree(entry.base, cachekey.OutputSkippedSubpaths(rel, output))
			}
		}
		reference.entries[id] = entry
	}
	return reference
}

// judgeExecutedDrift compares the outputs an executed task produced with the
// reference openTask took, and applies the declared policy to the result. It
// runs AFTER finalizeExecutedJob published the entry and recorded the outcome,
// so nothing it adds reaches the cache.
func (s *Scheduler) judgeExecutedDrift(job *jobmodel.ScheduledJob, result *jobmodel.JobResult, reference *driftReference) *jobmodel.JobResult {
	if reference == nil || result == nil || result.Status != string(jobmodel.TaskStatusSuccess) {
		return result
	}
	plans, err := cachekey.ResolveDeclaredOutputs(s.outputRoots(), job, result.Data)
	if err != nil {
		slog.Warn("drift not judged: cannot resolve declared outputs",
			"project", job.Project.Name, "job", job.JobDef.Name, "error", err)
		return result
	}
	appendedFrom := len(result.Events)
	for _, plan := range plans {
		entry, ok := reference.entries[plan.Spec.ID]
		if !ok {
			continue
		}
		before, ok := entry.referenceFor(plan.Spec.Path, plan.Excludes)
		if !ok {
			slog.Warn("drift not judged: no reference for the resolved output path",
				"project", job.Project.Name, "job", job.JobDef.Name, "output", plan.Spec.ID, "path", plan.Spec.Path, "error", entry.err)
			continue
		}
		after, err := walkDriftTree(plan.Src, plan.Excludes)
		if err != nil {
			slog.Warn("drift not judged: cannot read the produced output",
				"project", job.Project.Name, "job", job.JobDef.Name, "output", plan.Spec.ID, "error", err)
			continue
		}
		result = s.applyDriftVerdict(job, result, entry.output, plan.Spec.ID, plan.Spec.Root, plan.Spec.Path, compareDriftTrees(before, after))
	}
	// A WARN verdict leaves the task successful, and the renderers print a
	// successful task's diagnostics only as they stream; these were appended
	// after the stream closed, so hand them over now. A failed task's are
	// rendered with its failure details, and a restored task's are replayed
	// with its entry's events, so neither is repeated here.
	if result.Status == string(jobmodel.TaskStatusSuccess) && s.renderer != nil {
		for _, event := range result.Events[appendedFrom:] {
			s.renderer.JobEvent(job, event)
		}
	}
	return result
}

// snapshotRestoredDrift takes the reference for a cache hit about to be
// materialized: the destination of every recorded output whose current
// declaration polices drift, before the swap. The recorded path is known, so
// no root-wide walk is needed on this path.
func (s *Scheduler) snapshotRestoredDrift(job *jobmodel.ScheduledJob, entry *store.TaskEntry) *driftReference {
	ids := cachekey.PolicedOutputs(job)
	if len(ids) == 0 || entry == nil {
		return nil
	}
	declaration := jobmodel.TaskDeclarationOf(job)
	roots := s.outputRoots()
	reference := &driftReference{entries: make(map[string]driftReferenceEntry, len(ids))}
	for _, output := range entry.Outputs {
		declared, ok := declaration.Outputs[output.ID]
		if !ok || declared.Drift == "" {
			continue
		}
		base, ok := roots.OutputRoot(job, output.Root)
		if !ok {
			continue
		}
		item := driftReferenceEntry{output: declared, base: filepath.Join(base, filepath.FromSlash(output.Path))}
		if declared.PathFrom != "" && underSkippedSegment(output.Path) {
			// The executed path cannot reference a pathFrom output that resolves
			// under a directory the root walk skips (referenceFor); declining it
			// here too keeps the two paths at one verdict for one declaration.
			item.err = fmt.Errorf("output path %q lies under a directory the reference walk skips", output.Path)
			slog.Warn("drift not judged: policed output resolves under a skipped directory",
				"project", job.Project.Name, "job", job.JobDef.Name, "output", output.ID, "path", output.Path)
		} else {
			item.tree, item.err = walkDriftTree(item.base, cededSubpathsOf(job, output))
		}
		reference.entries[output.ID] = item
	}
	return reference
}

// judgeRestoredDrift compares the materialized outputs with the reference
// snapshotRestoredDrift took.
//
// An output the entry recorded EMPTY is judged too, against an EMPTY tree: the
// producing run wrote nothing at that path, so committed bytes found there are
// stale whatever the restore did with them. The restore itself leaves the
// destination of a policed output alone (MaterializeTaskOutput's binding
// invariant for a recorded empty output): it empties a recorded-empty output
// only under the command-output root (materializeDeclaredOutputs), where
// validation refuses a drift policy. So on this path the remedy is to delete,
// not to commit — and the message says so. Without this arm a warm hit passed
// a stale committed client that the same generator, executed cold, removes and
// fails on.
func (s *Scheduler) judgeRestoredDrift(job *jobmodel.ScheduledJob, entry *store.TaskEntry, result *jobmodel.JobResult, reference *driftReference) *jobmodel.JobResult {
	if reference == nil || result == nil || entry == nil {
		return result
	}
	for _, output := range entry.Outputs {
		item, ok := reference.entries[output.ID]
		if !ok || item.err != nil {
			continue
		}
		after := driftTree{}
		if output.Present() {
			walked, err := walkDriftTree(item.base, cededSubpathsOf(job, output))
			if err != nil {
				slog.Warn("drift not judged: cannot read the restored output",
					"project", job.Project.Name, "job", job.JobDef.Name, "output", output.ID, "error", err)
				continue
			}
			after = walked
		}
		result = s.applyDriftVerdict(job, result, item.output, output.ID, output.Root, output.Path, compareDriftTrees(item.tree, after))
	}
	return result
}

// referenceFor returns the pre-write tree of the output at rel (root-relative,
// slash form). For a literal output the snapshot IS that tree; for a pathFrom
// output it is the subtree of the root snapshot at rel, which exists only when
// no segment of rel is one the walk skips. The root walk could not know the
// output's skipped subpaths (cachekey.OutputSkippedSubpaths) before the path was
// reported, so they are dropped from the subtree here, exactly as the
// after-walk skips them: a preserved project document is judged on neither
// side.
func (e driftReferenceEntry) referenceFor(rel string, skipped []string) (driftTree, bool) {
	if e.err != nil {
		return nil, false
	}
	if !e.baseIsRoot {
		return e.tree, true
	}
	if underSkippedSegment(rel) {
		return nil, false
	}
	subtree := driftTree{}
	prefix := rel + "/"
	for walked, digest := range e.tree {
		switch {
		case walked == rel:
			// The resolved output is a single file at the root level.
			subtree[""] = digest
		case strings.HasPrefix(walked, prefix):
			if inner := walked[len(prefix):]; !isExcludedOutputPath(skipped, inner) {
				subtree[inner] = digest
			}
		}
	}
	return subtree, true
}

// underSkippedSegment reports whether a root-relative path has a segment the
// reference walk refuses to descend into, which is the one shape of pathFrom
// output the mechanism cannot judge: the root snapshot never saw it. Both write
// paths decline such an output the same way (a Warn log, no verdict), so a
// warm and a cold run still agree.
func underSkippedSegment(rel string) bool {
	for _, segment := range strings.Split(rel, "/") {
		if skipDriftDir(segment) {
			return true
		}
	}
	return false
}

// skipDriftDir is the ONE walk rule both sides of a comparison apply to a
// directory strictly below the walk root: repository and tool state
// (dot-directories) and the content-probe exclusions every project walk in
// this package refuses to descend into (cachekey.ProjectWalkExcludedDirs: dependency
// installs, vendored trees, build output) are never committed generated
// output, and a generated client that contains one must not report it.
func skipDriftDir(name string) bool {
	return strings.HasPrefix(name, ".") || cachekey.ProjectWalkExcludedDirs[name]
}

// walkDriftTree digests every regular file under root. A missing root is an
// empty tree, not an error: an output that did not exist before the run, or
// that a run removed, compares as such. excludes are output-relative ceded
// subpaths in slash form, skipped like the capture skips them.
func walkDriftTree(root string, excludes []string) (driftTree, error) {
	tree := driftTree{}
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return tree, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		digest, err := digestDriftEntry(root, info)
		if err != nil {
			return nil, err
		}
		tree[""] = digest
		return tree, nil
	}
	err = filepath.WalkDir(root, func(walked string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if walked == root {
			return nil
		}
		rel, err := filepath.Rel(root, walked)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if skipDriftDir(entry.Name()) || isExcludedOutputPath(excludes, rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if isExcludedOutputPath(excludes, rel) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		digest, err := digestDriftEntry(walked, info)
		if err != nil {
			return err
		}
		if digest != "" {
			tree[rel] = digest
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tree, nil
}

// digestDriftEntry digests one non-directory entry: a regular file by content,
// a symlink by target. Anything else (a socket, a device) has no bytes to
// commit and digests to "" so the walk drops it.
func digestDriftEntry(path string, info fs.FileInfo) (string, error) {
	switch {
	case info.Mode().IsRegular():
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer file.Close()
		hash := sha256.New()
		if _, err := io.Copy(hash, file); err != nil {
			return "", err
		}
		return hex.EncodeToString(hash.Sum(nil)), nil
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		return "symlink:" + target, nil
	default:
		return "", nil
	}
}

// driftDiff is the difference between two trees, each list sorted.
type driftDiff struct {
	added, removed, changed []string
	// first reports that the output held no bytes before the task wrote.
	first bool
}

func (d driftDiff) empty() bool {
	return len(d.added) == 0 && len(d.removed) == 0 && len(d.changed) == 0
}

func compareDriftTrees(before, after driftTree) driftDiff {
	diff := driftDiff{first: len(before) == 0 && len(after) > 0}
	for rel, digest := range after {
		previous, existed := before[rel]
		switch {
		case !existed:
			diff.added = append(diff.added, rel)
		case previous != digest:
			diff.changed = append(diff.changed, rel)
		}
	}
	for rel := range before {
		if _, exists := after[rel]; !exists {
			diff.removed = append(diff.removed, rel)
		}
	}
	sort.Strings(diff.added)
	sort.Strings(diff.removed)
	sort.Strings(diff.changed)
	return diff
}

// applyDriftVerdict turns one output's diff into the declared consequence: no
// diff, nothing; `warn`, one warning diagnostic; `fail`, one error diagnostic
// and a failed result whose error carries the same code. A first generation
// takes the verdict firstGenerationVerdict gives: none, a warning, or a
// failure under `fail`. A run with DriftWarns warns where `fail` would fail,
// and so does a run with DriftWarnsLocally, unless a file that differs is a
// planned client's contract.
func (s *Scheduler) applyDriftVerdict(
	job *jobmodel.ScheduledJob,
	result *jobmodel.JobResult,
	output extensionmodel.DeclaredOutput,
	id, root, rel string,
	diff driftDiff,
) *jobmodel.JobResult {
	if diff.empty() {
		return result
	}
	location := driftOutputLocation(job, root, rel)
	message := driftMessage(id, location, diff)
	fails := output.Drift == extensionmodel.OutputDriftFail
	if diff.first {
		report, firstFails, unread := s.firstGenerationVerdict(job, root, fails)
		if !report {
			return result
		}
		fails = firstFails
		if unread != nil {
			message += "; the Git index could not be read, so the output counts as committed: " + driftReadCause(unread)
		}
	}
	if s.cfg.DriftWarns || (s.cfg.DriftWarnsLocally && !s.driftReachesClientContract(location, diff)) {
		fails = false
	}
	severity := runtimeproto.SeverityWarning
	if fails {
		severity = runtimeproto.SeverityError
	}
	result.Events = append(result.Events, driftDiagnosticEvent(severity, message, location, id, diff))
	if result.Canonical != nil {
		result.Canonical.Diagnostics = append(result.Canonical.Diagnostics, jobmodel.TaskDiagnostic{
			Severity: string(severity), Code: extensionmodel.OutputDriftDiagnosticCode, Message: message, File: location,
		})
	}
	if !fails {
		return result
	}
	result.Status = string(jobmodel.TaskStatusFailed)
	result.SourceMutated = false
	result.Error = &jobmodel.JobError{Code: extensionmodel.OutputDriftDiagnosticCode, Message: message}
	if result.Canonical != nil {
		result.Canonical.Status = jobmodel.TaskStatusFailed
		result.Canonical.Error = result.Error
	}
	if s.cfg.Debug {
		slog.Info("declared output drift failed the task", "job", job.Key(), "output", id, "path", location)
	}
	return result
}

// driftReachesClientContract reports whether a file that differs in diff, at
// the output located at location (workspace-relative), is the committed
// contract of a generated client the run planned (SchedulerConfig.
// ClientContracts). That client read the contract as the workspace load found
// it, so only the next run regenerates it: the drift keeps failing, and the
// terminal adapter runs again (jobs_refresh.go).
func (s *Scheduler) driftReachesClientContract(location string, diff driftDiff) bool {
	if len(s.cfg.ClientContracts) == 0 {
		return false
	}
	for _, group := range [][]string{diff.added, diff.removed, diff.changed} {
		for _, rel := range group {
			if s.cfg.ClientContracts[path.Join(location, rel)] {
				return true
			}
		}
	}
	return false
}

// DriftWarnsLocally reports whether a run's `fail` drift verdicts warn unless
// they reach a planned client's contract (SchedulerConfig.DriftWarnsLocally):
// a run on a developer's machine, outside CI and a hosted run, without
// --fail-on-drift, that plans no task with side effects or external effects.
// Running again would only judge the regenerated bytes clean, so the first run
// passes with them in the worktree and asks for their commit. A run that
// publishes or deploys keeps the failure: it must not ship bytes no commit
// holds.
func DriftWarnsLocally(inCI, hosted, failOnDrift, effects bool) bool {
	return !inCI && !hosted && !failOnDrift && !effects
}

// WarnedOnFailingDrift reports whether a planned task's result carries a drift
// warning on an output whose declared policy is `fail`: the run passed with
// refreshed bytes in the worktree that CI fails on until they are committed
// (DriftWarnsLocally, DriftWarnsInServe). A `warn` policy's warning is not
// one: CI warns on it too.
func WarnedOnFailingDrift(planned []*jobmodel.ScheduledJob, results map[string]*jobmodel.JobResult) bool {
	for _, job := range planned {
		if job == nil {
			continue
		}
		result := results[job.Key()]
		declaration := jobmodel.TaskDeclarationOf(job)
		if result == nil || declaration == nil {
			continue
		}
		outputs := declaration.Outputs
		for _, event := range result.Events {
			if event.Type != jobmodel.EventTypeDiagnostic || event.Data == nil {
				continue
			}
			if code, _ := event.Data["code"].(string); code != extensionmodel.OutputDriftDiagnosticCode {
				continue
			}
			if severity, _ := event.Data["severity"].(string); severity != string(runtimeproto.SeverityWarning) {
				continue
			}
			if id, _ := event.Data["output"].(string); outputs[id].Drift == extensionmodel.OutputDriftFail {
				return true
			}
		}
	}
	return false
}

// DriftWarnsInServe reports whether a run's `fail` drift verdicts warn
// (SchedulerConfig.DriftWarns): a serve run on a developer's machine, outside
// CI and a hosted run, without --fail-on-drift. It warns even on a planned
// client's contract, which DriftWarnsLocally keeps failing so the terminal
// adapter runs again (jobs_refresh.go), which a serve run cannot do:
// its supervisor reads a failed step as a failed preparation, and the watch
// loop waits for the next edit. The warned run serves the regenerated bytes,
// the ones a second run would judge clean.
func DriftWarnsInServe(serve, inCI, hosted, failOnDrift bool) bool {
	return serve && !inCI && !hosted && !failOnDrift
}

// FirstGenerationPolicy is the SchedulerConfig a run's context gives a first
// generation: FirstGenerationFails in CI or a
// hosted run, and FirstGenerationTrackedOnly in a run that is not hosted. So a
// run that is not hosted reports nothing in a root Git does not track; in a
// tracked root it warns on a developer's machine and fails in CI under `fail`.
// A hosted run fails under `fail`. A hosted run in CI stays hosted.
func FirstGenerationPolicy(inCI, hosted bool) (fails, trackedOnly bool) {
	return inCI || hosted, !hosted
}

// firstGenerationVerdict decides a first generation of an output under root: whether it is reported at all, whether it
// fails, and the read error a failure names. policyFails is the output's
// `fail` policy.
//
// A hosted run reports it and fails it under `fail`, without reading the
// index. Any other run answers from the run's read of the index
// (outputRootTracked): an untracked root reports nothing; a tracked one
// reports it and fails it under `fail` in CI. A read error proves nothing:
// the first generation is reported, and fails under `fail` in CI with the
// error returned so the diagnostic names it.
func (s *Scheduler) firstGenerationVerdict(job *jobmodel.ScheduledJob, root string, policyFails bool) (report, fails bool, unread error) {
	fails = policyFails && s.cfg.FirstGenerationFails
	if !s.cfg.FirstGenerationTrackedOnly {
		return true, fails, nil
	}
	tracked, err := s.outputRootTracked(job, root)
	switch {
	case err != nil && fails:
		return true, true, err
	case err != nil:
		return true, false, nil
	case !tracked:
		return false, false, nil
	}
	return true, fails, nil
}

// outputRootTracked reports whether the Git index tracks a file under the
// output's root: the workspace root for a workspace output and the project
// directory otherwise. It answers from the run's read of the index
// (trackedIndexPaths). A workspace outside a Git work tree, or a host without
// git (gitread.UnmanagedError), tracks nothing. A Git entry at or above the
// workspace root that Git calls no repository, such as a gitfile naming a
// missing directory, is a broken checkout, not an absent one: it and any other
// error of the read are returned.
func (s *Scheduler) outputRootTracked(job *jobmodel.ScheduledJob, root string) (bool, error) {
	workspaceRoot := s.outputRoots().Root
	if workspaceRoot == "" {
		return false, nil
	}
	paths, err := s.trackedIndexPaths(workspaceRoot)
	var unmanaged *gitread.UnmanagedError
	if errors.As(err, &unmanaged) {
		if _, inside := putnamigit.WorkTreeEntry(workspaceRoot); !inside || errors.Is(err, gitread.ErrNoProgram) {
			return false, nil
		}
	}
	if err != nil {
		return false, err
	}
	rel := "."
	if root != extensionmodel.OutputRootWorkspace {
		rel = cachekey.ProjectRelPath(job)
	}
	if rel == "." {
		return len(paths) > 0, nil
	}
	return len(putnamigit.TrackedPathsUnder(paths, rel)) > 0, nil
}

// driftReadCauseMax bounds the read error a drift diagnostic carries, so the
// message stays one bounded line.
const driftReadCauseMax = 200

// driftReadCause is the first line of a Git index read error, cut to
// driftReadCauseMax runes: git's refusals span several lines and repeat the
// repository path, and the first line names the cause.
func driftReadCause(err error) string {
	cause := strings.TrimSpace(err.Error())
	if line, _, cut := strings.Cut(cause, "\n"); cut {
		cause = strings.TrimSpace(line)
	}
	if runes := []rune(cause); len(runes) > driftReadCauseMax {
		cause = string(runes[:driftReadCauseMax]) + "…"
	}
	return cause
}

// driftOutputLocation is the workspace-relative path of the output in slash
// form — the `file` a diagnostic renders and a reader can open.
func driftOutputLocation(job *jobmodel.ScheduledJob, root, rel string) string {
	switch root {
	case extensionmodel.OutputRootProject:
		return path.Join(filepath.ToSlash(cachekey.ProjectRelPath(job)), rel)
	default:
		return rel
	}
}

// driftMessage is the one human line: what differs, by how much, and the
// remedy. The path list is bounded; the counts are not.
func driftMessage(id, location string, diff driftDiff) string {
	var b strings.Builder
	if diff.first {
		fmt.Fprintf(&b, "generated output %q at %s held no bytes before the task ran: %d added", id, location, len(diff.added))
	} else {
		fmt.Fprintf(&b, "generated output %q at %s differs from the bytes present before the task ran: %d added, %d removed, %d changed",
			id, location, len(diff.added), len(diff.removed), len(diff.changed))
	}
	listed := 0
	for _, group := range []struct {
		label string
		paths []string
	}{{"added", diff.added}, {"removed", diff.removed}, {"changed", diff.changed}} {
		for _, rel := range group.paths {
			if listed == driftReportedPaths {
				break
			}
			if rel == "" {
				rel = "."
			}
			fmt.Fprintf(&b, "; %s %s", group.label, rel)
			listed++
		}
	}
	if total := len(diff.added) + len(diff.removed) + len(diff.changed); total > listed {
		fmt.Fprintf(&b, "; and %d more", total-listed)
	}
	if len(diff.added) == 0 && len(diff.changed) == 0 {
		// Nothing was written and everything present before is gone from the
		// task's view: the generator produces nothing here now. On the executed
		// path the files are already removed; on a restore of an empty entry
		// they are still on disk, so the remedy names both.
		b.WriteString(" — the task produces nothing at this path now; delete the stale files if they remain, and commit")
		return b.String()
	}
	if diff.first {
		b.WriteString(" — commit the generated files so the repository holds them")
		return b.String()
	}
	b.WriteString(" — the worktree now holds the regenerated files; commit them")
	return b.String()
}

// driftDiagnosticEvent projects the verdict onto the runtime event stream in
// the same shape a subprocess diagnostic has, so every consumer — the terminal,
// --output=json, the session record — reads it through the ordinary path. The
// full lists travel in Data for machine readers; the message is bounded.
func driftDiagnosticEvent(severity runtimeproto.DiagnosticSeverity, message, location, id string, diff driftDiff) jobmodel.RawJobEvent {
	data := map[string]any{
		"severity": string(severity),
		"message":  message,
		"code":     extensionmodel.OutputDriftDiagnosticCode,
		"file":     location,
		"output":   id,
		"added":    driftPathList(diff.added),
		"removed":  driftPathList(diff.removed),
		"changed":  driftPathList(diff.changed),
	}
	return jobmodel.RawJobEvent{
		Version: runtimeproto.MaxKnownProtocolVersion,
		Type:    jobmodel.EventTypeDiagnostic,
		Message: message,
		Data:    data,
	}
}

// driftPathList is the JSON-friendly form of a path list: a decoded event
// stream holds []any, and an empty list is an explicit empty array rather than
// an absent key, so the three lists are always all present.
func driftPathList(paths []string) []any {
	list := make([]any, 0, len(paths))
	for _, rel := range paths {
		list = append(list, rel)
	}
	return list
}
