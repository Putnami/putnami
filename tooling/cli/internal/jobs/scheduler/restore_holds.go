package scheduler

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
)

// TreeForecast answers, for a reader that runs no scheduler, what a run's
// writes before and between its tasks do to the tree as it stands: the build
// stamps the run rewrites before it computes any key (prepareRun), and
// whether serving a job from an entry leaves the tree as it stands
// (restoreDeclaredCacheHit). It reads, writes nothing and starts no task; it
// reads each project's build stamp once. It is for one goroutine.
type TreeForecast struct {
	ws       *workspacemodel.Workspace
	cache    *store.CacheManager
	versions cachekey.RunVersions
	bindings *capabilitySourceBindingMemo
	// stamps holds, by project ID, whether the project's build stamp already
	// matches this build in every field but its time (versionFileMatchesBuild).
	stamps map[string]bool
}

// NewTreeForecast returns the forecast of a run over ws, keyed with versions,
// whose store cache reads.
func NewTreeForecast(ws *workspacemodel.Workspace, cache *store.CacheManager, versions cachekey.RunVersions) *TreeForecast {
	return &TreeForecast{ws: ws, cache: cache, versions: versions, bindings: newCapabilitySourceBindingMemo(), stamps: map[string]bool{}}
}

// stampHolds reports whether project's build stamp already matches this build,
// so neither prepareRun nor a restore's restamp writes it.
func (f *TreeForecast) stampHolds(project *workspacemodel.Project) bool {
	held, read := f.stamps[project.ID]
	if !read {
		var spawned int
		stamp := projectVersionStamp(f.ws, project, f.versions, "", f.bindings, &spawned)
		held = versionFileMatchesBuild(filepath.Join(f.ws.Root, project.Path, filepath.FromSlash(versionStampRelPath)), stamp)
		f.stamps[project.ID] = held
	}
	return held
}

// RewrittenStamps returns the build stamps of the projects planned holds a
// job of that the run rewrites before it computes any key (prepareRun): a
// stamp that does not already match this build. moved holds those whose
// rewrite moves a file-pattern input's digest, which leaves out the commit and
// invocation fields (store.VersionStampNonTreeFields): the stamp is absent or
// not a JSON object, or the document the run writes differs from it in
// another field. all holds every rewritten stamp, which a generate asset reads
// with its commit fields.
func (f *TreeForecast) RewrittenStamps(planned []*jobmodel.ScheduledJob) (moved, all []string) {
	if f == nil || f.ws == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, job := range planned {
		if job == nil || job.Project == nil || seen[job.Project.ID] {
			continue
		}
		seen[job.Project.ID] = true
		if _, err := os.Stat(filepath.Join(f.ws.Root, job.Project.Path)); err != nil || f.stampHolds(job.Project) {
			continue
		}
		path := filepath.Join(f.ws.Root, job.Project.Path, filepath.FromSlash(versionStampRelPath))
		all = append(all, path)
		// The document the run writes is the scheduler's fields over every
		// other field the stamp holds (writeVersionStamp).
		current, written := readVersionStampDocument(path), readVersionStampDocument(path)
		var spawned int
		owned, err := json.Marshal(projectVersionStamp(f.ws, job.Project, f.versions, "", f.bindings, &spawned))
		for field := range written {
			if versionStampOwnedFields[field] {
				delete(written, field)
			}
		}
		if current == nil || err != nil || json.Unmarshal(owned, &written) != nil {
			moved = append(moved, path)
			continue
		}
		for _, field := range store.VersionStampNonTreeFields {
			delete(current, field)
			delete(written, field)
		}
		before, _ := json.Marshal(current)
		after, _ := json.Marshal(written)
		if string(before) != string(after) {
			moved = append(moved, path)
		}
	}
	return moved, all
}

// RestoreHolds reports whether serving job from entry would leave the
// workspace tree as it stands, as restoreDeclaredCacheHit would serve it: the
// entry is one the restore serves (a source rewriter's mutated entry is not),
// every output the restore empties is already absent, the command output
// directory is already a directory of its own (detachCommandOutput writes
// nothing), the build stamp an entry replaces already matches this build's
// (restampRestoredVersionStamp), and every other recorded output's
// destination already holds what the restore writes
// (store.CacheManager.OutputHeld). A hit that holds the tree writes no path a
// later key reads, so that key is the one computed before the run. Whenever it
// cannot tell, it answers false.
func (f *TreeForecast) RestoreHolds(job *jobmodel.ScheduledJob, entry *store.TaskEntry) bool {
	if f == nil || f.ws == nil || f.cache == nil || job == nil || job.Project == nil || entry == nil {
		return false
	}
	if cachekey.DeclaredSourceRewriter(job) && entry.ResultHead.SourceMutated {
		return false
	}
	if restoreReplacesVersionStamp(entry) && !f.stampHolds(job.Project) {
		return false
	}
	roots := cachekey.WorkspaceRoots{Root: f.ws.Root}
	emptied := emptiedByRestore(job, entry)
	for _, output := range entry.Outputs {
		declared, empties := emptied[output.ID]
		if output.Root == extensionmodel.OutputRootCommandOutput && (output.Present() || empties) {
			info, err := os.Lstat(cachekey.CommandOutputDir(f.ws.Root, job.Project.Path, jobmodel.JobCommandName(job)))
			if err != nil || !info.IsDir() {
				return false
			}
		}
		if empties {
			base, ok := roots.OutputRoot(job, declared.Output.EffectiveRoot())
			if !ok {
				return false
			}
			if _, err := os.Lstat(filepath.Join(base, filepath.FromSlash(declared.Rel))); !errors.Is(err, fs.ErrNotExist) {
				return false
			}
			continue
		}
		base, ok := roots.OutputRoot(job, output.Root)
		if !ok {
			return false
		}
		if !f.cache.OutputHeld(entry, output.ID, filepath.Join(base, filepath.FromSlash(output.Path)), cededSubpathsOf(job, output)...) {
			return false
		}
	}
	return true
}
