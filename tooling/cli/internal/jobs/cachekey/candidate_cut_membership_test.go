package cachekey

import (
	"path/filepath"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/sdk/extension/gittest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// candidateCutRepo is a repository that commits app/main.go and shared.lock,
// and ignores the tool directory.
func candidateCutRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	treeKeyedGit(t, root, "init", "-q", "-b", "main")
	writeFileAt(t, filepath.Join(root, "app", "main.go"), "package main\n")
	writeFileAt(t, filepath.Join(root, "shared.lock"), "lock\n")
	writeFileAt(t, filepath.Join(root, ".gitignore"), "tool/\n")
	writeFileAt(t, filepath.Join(root, "tool", "main.go"), "package main\n")
	treeKeyedGit(t, root, "add", "-A")
	treeKeyedGit(t, root, "commit", "-q", "-m", "init")
	return root
}

func TestCandidateCutRepoIsTheSameOnAForeignMachine(t *testing.T) {
	gittest.AssertMachineIndependent(t, func() string { return candidateCutRepo(t) })
}

// A task keyed on the Git candidate cut reads the workspace membership from its
// context, so its key moves with the membership even when no candidate file
// moves: a project that user config or an ignored scope manifest adds is a
// different set of projects to judge. A task keyed on ordinary workspace files
// does not read the membership that way, and its key stays put.
func TestCandidateCutKeyMovesWithTheMembership(t *testing.T) {
	t.Parallel()
	root := candidateCutRepo(t)

	ext := &extensionmodel.ExtensionDescription{Name: "@test/ext", Tasks: map[string]extensionmodel.TaskDefinition{"check": {}}}
	// A `git:` pattern reaches the key from the workspace, the project or the
	// closure; the membership must follow it from each.
	key := func(ws *workspacemodel.Workspace, from, pattern string) string {
		t.Helper()
		taskKey := &extensionmodel.TaskCacheKey{}
		switch from {
		case "workspace":
			taskKey.WorkspaceFiles = []string{pattern}
		case "project":
			taskKey.Files = []string{pattern}
		case "closure":
			taskKey.ClosureFiles = []string{pattern}
		}
		def := extensionmodel.JobDefinition{
			Name: "validate~check", ExtensionName: ext.Name, Cache: true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: taskKey},
		}
		job := &jobmodel.ScheduledJob{Project: ws.ProjectByID("/app"), Extension: ext,
			Step: &extensionmodel.PipelineStep{ID: "check", Task: "check"}, JobDef: &def}
		hash, err := ComputeJobCacheHash(ws, job, nil, nil, store.NewCacheManager(store.NewLocalStore(t.TempDir())), nil)
		if err != nil {
			t.Fatalf("key of %s over %s %s: %v", job.Key(), from, pattern, err)
		}
		return hash
	}
	app := func() *workspacemodel.Project { return &workspacemodel.Project{ID: "/app", Name: "app", Path: "app"} }
	before := testWorkspace(root, app())
	after := testWorkspace(root, app(), &workspacemodel.Project{ID: "/tool", Name: "tool", Path: "tool"})

	for _, from := range []string{"workspace", "project", "closure"} {
		if key(before, from, "git:**") == key(after, from, "git:**") {
			t.Errorf("a task keyed on the %s candidate cut kept its key when the membership gained a project", from)
		}
	}
	if key(before, "workspace", "shared.lock") != key(after, "workspace", "shared.lock") {
		t.Error("a task keyed on ordinary workspace files moved its key with the membership")
	}
	if key(before, "workspace", "git:**") != key(testWorkspace(root, app()), "workspace", "git:**") {
		t.Error("a task keyed on the candidate cut moved its key over one membership")
	}
}

// A run derives the membership digest once: every candidate-cut key of one
// cache manager folds the digest of the run's first computation, so a run
// encodes the configuration of every project once, not once per such task.
func TestCandidateCutMembershipDigestIsDerivedOncePerRun(t *testing.T) {
	t.Parallel()
	root := candidateCutRepo(t)
	ext := &extensionmodel.ExtensionDescription{Name: "@test/ext", Tasks: map[string]extensionmodel.TaskDefinition{"check": {}}}
	def := extensionmodel.JobDefinition{
		Name: "validate~check", ExtensionName: ext.Name, Cache: true,
		TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{WorkspaceFiles: []string{"git:**"}}},
	}
	app := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app"}
	ws := testWorkspace(root, app)
	job := &jobmodel.ScheduledJob{Project: app, Extension: ext,
		Step: &extensionmodel.PipelineStep{ID: "check", Task: "check"}, JobDef: &def}
	key := func(cache *store.CacheManager) string {
		t.Helper()
		hash, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}

	run := store.NewCacheManager(store.NewLocalStore(t.TempDir()))
	first := key(run)
	// Only a change no task of a run makes moves the digest: a new run sees it,
	// the running one keeps the digest it derived.
	ws.Projects = append(ws.Projects, &workspacemodel.Project{ID: "/tool", Name: "tool", Path: "tool"})
	if again := key(run); again != first {
		t.Fatal("one run derived the membership digest twice")
	}
	if next := key(store.NewCacheManager(store.NewLocalStore(t.TempDir()))); next == first {
		t.Fatal("a new run kept the previous run's membership digest")
	}
}
