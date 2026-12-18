package cachekey

import (
	"path"
	"slices"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
)

// JobRootShareScope returns the scope a job's key reads root files with
// (store.RootShareScope): the root files the job's extension lists in its
// workspace adapter's rootShares that the task's workspace patterns can
// select, read by the job's project's share through resolver.
//
// It reads none, so every root file keys whole, for a job of the workspace
// root project, whose share is the whole workspace; for a job that observes
// the run's selection or reads its nested projects, which read what other
// projects install; for a source rewriter, whose clean verdict holds only for
// the bytes it found; and without a resolver.
func JobRootShareScope(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, resolver store.RootShareResolver) store.RootShareScope {
	if ws == nil || resolver == nil || job == nil || job.Project == nil || job.Extension == nil || job.Extension.Workspace == nil {
		return store.RootShareScope{}
	}
	if len(job.Extension.Workspace.RootShares) == 0 || len(job.SelectedProjects) > 0 || job.ReadsNestedProjects() || RewritesSourceTree(job) {
		return store.RootShareScope{}
	}
	project := workspacemodel.ProbePathOf(job.Project.Path)
	if project == wsproto.ProbeRootPath {
		return store.RootShareScope{}
	}
	var patterns []string
	if job.JobDef != nil && job.JobDef.TaskCachePolicy != nil && job.JobDef.TaskCachePolicy.Key != nil {
		patterns = job.JobDef.TaskCachePolicy.Key.WorkspaceFiles
	}
	var files []string
	for _, file := range job.Extension.Workspace.RootShares {
		if selectsRootFile(patterns, file) && !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	if len(files) == 0 {
		return store.RootShareScope{}
	}
	slices.Sort(files)
	return store.RootShareScope{Extension: job.Extension.Name, Project: project, Files: files, Resolver: resolver}
}

// selectsRootFile reports whether an include pattern of patterns, relative to
// the workspace root, can select the root file: one that names it, or a glob
// of one segment that matches it. A pattern it cannot judge leaves the file
// whole, the wider key.
func selectsRootFile(patterns []string, file string) bool {
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		if pattern == file {
			return true
		}
		if matched, err := path.Match(pattern, file); err == nil && matched {
			return true
		}
	}
	return false
}

// PrimePlanRootShares names, to the resolver cache carries, the project of
// every planned job, and of the producer whose invocation-scoped resource it
// consumes, that keys a root file by its share, so the first key that reads a
// root file asks its extension for every project at once.
func PrimePlanRootShares(ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob, cache *store.CacheManager) {
	resolver := cache.RootShareResolver()
	if resolver == nil || ws == nil {
		return
	}
	var queries []store.RootShareQuery
	for _, job := range planned {
		for current := job; current != nil; current = current.InvocationProducer {
			scope := JobRootShareScope(ws, current, resolver)
			for _, file := range scope.Files {
				queries = append(queries, store.RootShareQuery{Extension: scope.Extension, Root: ws.Root, Path: file, Project: scope.Project})
			}
		}
	}
	if len(queries) > 0 {
		resolver.PrimeRootShares(queries)
	}
}
