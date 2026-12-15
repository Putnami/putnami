package scheduler

import (
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	extproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// keysOnTheWorkspaceCut reports whether a job's key reads Git candidates
// anywhere in the workspace: it keys on the candidate cut
// (cachekey.KeysOnCandidateCut) through a workspace `git:` input that holds a
// wildcard, or through a project or closure `git:` input that no "!../**"
// keeps under the directory it is read from, since a `git:` pattern's "*" and
// "**" also match ".." segments (store.FileInputRegion). A job whose every
// `git:` input is so kept reads the cut of its own project and closure members
// only, and a workspace `git:` input that names one file, such as the
// membership port `git:putnami.workspace.json`, reads that file only.
func keysOnTheWorkspaceCut(job *jobmodel.ScheduledJob) bool {
	if !cachekey.KeysOnCandidateCut(job) {
		return false
	}
	key := job.JobDef.TaskCachePolicy.Key
	readsGit := func(patterns []string) bool {
		return slices.ContainsFunc(patterns, func(pattern string) bool {
			_, git := wsproto.GitFilePattern(pattern)
			return git
		})
	}
	globsGit := func(patterns []string) bool {
		return slices.ContainsFunc(patterns, func(pattern string) bool {
			glob, git := wsproto.GitFilePattern(pattern)
			return git && strings.ContainsAny(glob, "*?[")
		})
	}
	unbounded := func(patterns []string) bool {
		return readsGit(patterns) && !slices.Contains(patterns, "!../**")
	}
	return globsGit(key.WorkspaceFiles) || unbounded(key.Files) || unbounded(key.ClosureFiles)
}

// The classification the generate-asset control of
// TestTwoLanesOnOneTreeShareTheirCacheKeys relies on: a workspace `git:`
// input, or a project or closure one that reaches above its directory, reads
// the whole cut; project and closure inputs kept under their directories read
// their own; a job with no `git:` input reads none.
func TestKeysOnTheWorkspaceCutClassifiesEachGitInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  extproto.TaskCacheKey
		want bool
	}{
		{"a workspace git input", extproto.TaskCacheKey{WorkspaceFiles: []string{"git:**"}}, true},
		{"a workspace git input that names one file", extproto.TaskCacheKey{WorkspaceFiles: []string{"git:putnami.workspace.json"}}, false},
		{"a project git input that reaches above the project", extproto.TaskCacheKey{Files: []string{"git:**/*"}}, true},
		{"a closure git input that reaches above each member", extproto.TaskCacheKey{
			Files:        []string{"git:**/*", "!../**"},
			ClosureFiles: []string{"git:**/*", "!node_modules/**"},
		}, true},
		{"project and closure git inputs kept under their directories", extproto.TaskCacheKey{
			Files:        []string{"git:**/*", "!../**"},
			ClosureFiles: []string{"git:**/*", "!../**"},
		}, false},
		{"no git input", extproto.TaskCacheKey{Files: []string{"**/*.ts"}, WorkspaceFiles: []string{"tsconfig*.json"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := tc.key
			job := &jobmodel.ScheduledJob{JobDef: &extensionmodel.JobDefinition{TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &key}}}
			if got := keysOnTheWorkspaceCut(job); got != tc.want {
				t.Errorf("keysOnTheWorkspaceCut(%+v) = %v, want %v", tc.key, got, tc.want)
			}
		})
	}
}

// The shipped build-emit task keys on the cut of its project and closure
// members only, and the shipped specs-validate of @putnami/sdd on the
// workspace's whole cut of Markdown and feature files, so the control
// classifies each by what its key reads.
func TestTheShippedEmitAndSpecsTasksReadTheirCuts(t *testing.T) {
	repotest.Require(t)
	tasks := map[string]map[string]bool{
		"@putnami/typescript": {"build-emit": false},
		"@putnami/sdd":        {"specs-validate": true},
	}
	seen := map[string]bool{}
	for _, ext := range treeKeyedExtensions(t) {
		for name, want := range tasks[ext.Name] {
			seen[ext.Name] = true
			task, ok := ext.Tasks[name]
			if !ok {
				t.Fatalf("%s declares no %s task", ext.Name, name)
			}
			key := extensionmodel.DeriveTaskCacheKey(task.Inputs)
			job := &jobmodel.ScheduledJob{JobDef: &extensionmodel.JobDefinition{TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &key}}}
			if got := keysOnTheWorkspaceCut(job); got != want {
				t.Errorf("%s of %s keys on the workspace's cut = %v, want %v (key %s)", name, ext.Name, got, want, strings.Join(slices.Concat(key.Files, key.ClosureFiles, key.WorkspaceFiles), " "))
			}
		}
	}
	for name := range tasks {
		if !seen[name] {
			t.Errorf("no %s extension loaded", name)
		}
	}
}
