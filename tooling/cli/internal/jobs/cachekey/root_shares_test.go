package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
)

// lineShares answers a project's share of a root file as the digest of the
// file's lines that start with "<project>=", reading the bytes the key read;
// with unattributed set, or for a project with no such line, it answers the
// whole file. It records every query and priming call.
type lineShares struct {
	unattributed bool

	mu     sync.Mutex
	asked  []store.RootShareQuery
	primed []store.RootShareQuery
}

func (r *lineShares) ShareRootFile(query store.RootShareQuery, raw []byte) string {
	r.mu.Lock()
	r.asked = append(r.asked, query)
	r.mu.Unlock()
	if r.unattributed {
		return ""
	}
	content, err := os.ReadFile(filepath.Join(query.Root, query.Path))
	if err != nil {
		return ""
	}
	if sum := sha256.Sum256(content); string(sum[:]) != string(raw) {
		return ""
	}
	var lines []string
	for line := range strings.SplitSeq(string(content), "\n") {
		if strings.HasPrefix(line, query.Project+"=") {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func (r *lineShares) PrimeRootShares(queries []store.RootShareQuery) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.primed = append(r.primed, queries...)
}

// lockExtension is the @test/lock extension: its workspace adapter shares out
// bun.lock, and its compile task reads the project's sources and, from the
// workspace, bun.lock, bun.lockb and package.json.
func lockExtension() *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name: "@test/lock",
		Tasks: map[string]extensionmodel.TaskDefinition{
			"compile": {Inputs: map[string]extensionmodel.TaskInputPort{
				"sources":         {From: extensionmodel.TaskInputFromProject, Files: []string{"src/**"}},
				"workspaceConfig": {From: extensionmodel.TaskInputFromWorkspace, Files: []string{"bun.lock", "bun.lockb", "package.json"}},
			}},
		},
		Workspace: &extensionmodel.WorkspaceAdapter{RootShares: []string{"bun.lock"}},
	}
}

// lockJob is the compile job of ext for project.
func lockJob(ext *extensionmodel.ExtensionDescription, project *workspacemodel.Project) *jobmodel.ScheduledJob {
	derived := extensionmodel.DeriveTaskCacheKey(ext.Tasks["compile"].Inputs)
	return &jobmodel.ScheduledJob{
		Project:   project,
		Extension: ext,
		Step:      &extensionmodel.PipelineStep{Task: "compile"},
		JobDef: &extensionmodel.JobDefinition{
			Name: "build~compile", CommandName: "build", ExtensionName: ext.Name, Cache: true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &derived},
		},
	}
}

// lockFixture is a workspace whose bun.lock lists apps/web and packages/ui,
// with a compile job of @test/lock for each and for the root project.
type lockFixture struct {
	ws            *workspacemodel.Workspace
	web, ui, root *jobmodel.ScheduledJob
}

const lockFixtureLock = "apps/web=react@19\npackages/ui=lit@3\n"

func newLockFixture(t *testing.T) *lockFixture {
	t.Helper()
	dir := t.TempDir()
	web := &workspacemodel.Project{ID: "/apps/web", Name: "web", Path: "apps/web"}
	ui := &workspacemodel.Project{ID: "/packages/ui", Name: "ui", Path: "packages/ui"}
	root := &workspacemodel.Project{ID: "/", Name: "root", Path: ""}
	ws := workspacemodel.NewWorkspace(dir, &wsproto.Config{}, []*workspacemodel.Project{root, web, ui})
	ws.Graph = workspacemodel.BuildGraph(ws.Projects)
	writeProjectFile(t, dir, "apps/web", "src/app.ts", "app")
	writeProjectFile(t, dir, "packages/ui", "src/ui.ts", "ui")
	writeProjectFile(t, dir, "", "package.json", "{}\n")
	writeProjectFile(t, dir, "", "bun.lock", lockFixtureLock)
	ext := lockExtension()
	return &lockFixture{ws: ws, web: lockJob(ext, web), ui: lockJob(ext, ui), root: lockJob(ext, root)}
}

func (f *lockFixture) writeLock(t *testing.T, content string) {
	t.Helper()
	writeProjectFile(t, f.ws.Root, "", "bun.lock", content)
}

// key computes job's key with resolver, nil keeping every root file whole, in
// a fresh CacheManager so no memoized digest predates the edit under test.
func (f *lockFixture) key(t *testing.T, job *jobmodel.ScheduledJob, resolver store.RootShareResolver) string {
	t.Helper()
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	if resolver != nil {
		cache.SetRootShareResolver(resolver)
	}
	key, err := ComputeJobCacheHash(f.ws, job, nil, nil, cache, nil)
	if err != nil {
		t.Fatalf("compute key: %v", err)
	}
	return key
}

// An edit of the lock outside a project's share keeps the project's key,
// though it moves the key that reads the whole file, and moves the key of the
// project whose share it is.
func TestAnUnrelatedShareEditKeepsTheKey(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "root-file-share-keys", "an-unrelated-share-edit-keeps-the-key")
	f := newLockFixture(t)
	resolver := &lineShares{}
	web, ui, whole := f.key(t, f.web, resolver), f.key(t, f.ui, resolver), f.key(t, f.web, nil)
	asked := store.RootShareQuery{Extension: "@test/lock", Root: f.ws.Root, Path: "bun.lock", Project: "apps/web"}
	if !slices.Contains(resolver.asked, asked) {
		t.Fatalf("the key asked %+v, want %+v", resolver.asked, asked)
	}

	f.writeLock(t, "apps/web=react@19\npackages/ui=lit@4\n")
	if got := f.key(t, f.web, resolver); got != web {
		t.Fatal("an edit of another project's share moved the key")
	}
	if got := f.key(t, f.ui, resolver); got == ui {
		t.Fatal("an edit of the project's own share kept its key")
	}
	if got := f.key(t, f.web, nil); got == whole {
		t.Fatal("the edit kept the key that reads the whole file: it proves nothing")
	}
}

// An edit of the lock inside a project's share moves the project's key.
func TestAnOwnShareEditMovesTheKey(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "root-file-share-keys", "an-own-share-edit-moves-the-key")
	f := newLockFixture(t)
	resolver := &lineShares{}
	web := f.key(t, f.web, resolver)
	f.writeLock(t, "apps/web=react@20\npackages/ui=lit@3\n")
	if got := f.key(t, f.web, resolver); got == web {
		t.Fatal("an edit of the project's own share kept its key")
	}
}

// A share the extension cannot give keys the whole file: the key is the one
// computed with no share at all, and any edit of the file moves it.
func TestAnUnattributedShareKeysTheWholeFile(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "root-file-share-keys", "an-unattributed-share-keys-the-whole-file")
	f := newLockFixture(t)
	resolver := &lineShares{unattributed: true}
	web := f.key(t, f.web, resolver)
	if len(resolver.asked) == 0 {
		t.Fatal("the key asked no share")
	}
	if whole := f.key(t, f.web, nil); web != whole {
		t.Fatal("an unattributed share keyed otherwise than the whole file")
	}
	f.writeLock(t, "apps/web=react@19\npackages/ui=lit@4\n")
	if got := f.key(t, f.web, resolver); got == web {
		t.Fatal("an edit of an unattributed file kept the key")
	}
}

// Only a project task of the extension that lists the file keys its share:
// the root project, an extension that lists none, a source rewriter and every
// other root file key whole, exactly as with no resolver.
func TestOnlyAProjectTaskOfTheSharingExtensionKeysItsShare(t *testing.T) {
	f := newLockFixture(t)
	resolver := &lineShares{}
	plain := lockExtension()
	plain.Workspace = nil
	rewriter := lockJob(lockExtension(), f.web.Project)
	rewriter.JobDef.Writes = []extensionmodel.ResourceRef{{ID: extensionmodel.ResourceIDSources}}
	for name, job := range map[string]*jobmodel.ScheduledJob{
		"the root project":    f.root,
		"a plain extension":   lockJob(plain, f.web.Project),
		"a source rewriter":   rewriter,
		"an aggregate":        withSelection(lockJob(lockExtension(), f.web.Project), f.ui.Project),
		"a nested reader":     withNestedProjects(lockJob(lockExtension(), f.web.Project)),
		"no workspace inputs": withoutWorkspaceInputs(lockJob(lockExtension(), f.web.Project)),
	} {
		if JobRootShareScope(f.ws, job, resolver).Active() {
			t.Errorf("%s reads a share", name)
		}
		if with, without := f.key(t, job, resolver), f.key(t, job, nil); with != without {
			t.Errorf("%s keyed otherwise with a resolver", name)
		}
	}
	if len(resolver.asked) != 0 {
		t.Fatalf("keys that read no share asked %+v", resolver.asked)
	}

	// Another root file keys whole beside a share.
	web := f.key(t, f.web, resolver)
	writeProjectFile(t, f.ws.Root, "", "bun.lockb", "binary")
	if got := f.key(t, f.web, resolver); got == web {
		t.Fatal("a root file the extension does not share out kept the key")
	}
}

func withSelection(job *jobmodel.ScheduledJob, projects ...*workspacemodel.Project) *jobmodel.ScheduledJob {
	job.SelectedProjects = projects
	return job
}

func withNestedProjects(job *jobmodel.ScheduledJob) *jobmodel.ScheduledJob {
	job.JobDef.TaskCachePolicy.Key.NestedProjects = true
	return job
}

func withoutWorkspaceInputs(job *jobmodel.ScheduledJob) *jobmodel.ScheduledJob {
	job.JobDef.TaskCachePolicy.Key.WorkspaceFiles = []string{"package.json", "!bun.lock"}
	return job
}

// Two projects keyed by one CacheManager never share the memoized digest of a
// root file read by share: each key is the one a fresh manager computes.
func TestAShareIsMemoizedPerProject(t *testing.T) {
	f := newLockFixture(t)
	resolver := &lineShares{}
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	cache.SetRootShareResolver(resolver)
	for _, job := range []*jobmodel.ScheduledJob{f.web, f.ui, f.web} {
		got, err := ComputeJobCacheHash(f.ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatal(err)
		}
		if want := f.key(t, job, resolver); got != want {
			t.Fatalf("%s keyed %s in a shared manager, %s alone", job.Project.Path, got, want)
		}
	}
	if f.key(t, f.web, resolver) == f.key(t, f.ui, resolver) {
		t.Fatal("two projects keyed alike")
	}
}

// The context of a task that reads a share says so, and no other context
// moves with a resolver.
func TestAShareMarksOnlyTheContextOfATaskThatReadsIt(t *testing.T) {
	f := newLockFixture(t)
	context := func(job *jobmodel.ScheduledJob, resolver store.RootShareResolver) string {
		t.Helper()
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
		if resolver != nil {
			cache.SetRootShareResolver(resolver)
		}
		key, err := ComputeJobContextKey(f.ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	resolver := &lineShares{}
	if context(f.root, resolver) != context(f.root, nil) {
		t.Fatal("the context of a task that reads no share moved")
	}
	if context(f.web, resolver) == context(f.web, nil) {
		t.Fatal("the context of a task that reads a share does not say so")
	}
	if len(resolver.asked) != 0 {
		t.Fatalf("a context asked %+v", resolver.asked)
	}
}

// A plan names to the resolver the project of every job that reads a share,
// once per job, and nothing for the others.
func TestAPlanPrimesTheSharesItsKeysRead(t *testing.T) {
	f := newLockFixture(t)
	resolver := &lineShares{}
	cache := store.NewCacheManager(nil)
	cache.SetRootShareResolver(resolver)
	PrimePlanRootShares(f.ws, []*jobmodel.ScheduledJob{f.root, f.web, f.ui}, cache)
	want := []store.RootShareQuery{
		{Extension: "@test/lock", Root: f.ws.Root, Path: "bun.lock", Project: "apps/web"},
		{Extension: "@test/lock", Root: f.ws.Root, Path: "bun.lock", Project: "packages/ui"},
	}
	if !slices.Equal(resolver.primed, want) {
		t.Fatalf("primed %+v, want %+v", resolver.primed, want)
	}
	PrimePlanRootShares(f.ws, []*jobmodel.ScheduledJob{f.web}, store.NewCacheManager(nil))
	PrimePlanRootShares(f.ws, []*jobmodel.ScheduledJob{f.root}, cache)
	if len(resolver.primed) != len(want) {
		t.Fatalf("a plan with no share primed %+v", resolver.primed[len(want):])
	}
}
