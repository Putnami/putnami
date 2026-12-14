package cachekey

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/gittest"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/store"
)

const treeFactsFeature = "cli/job-planning-execution"

// treeFactsRepo is a repository with two projects of one version line, app
// and lib, tagged v1.0.0, that ignores app/dist. Its attributes drop one file
// of app from an archive and rewrite another.
func treeFactsRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	treeKeyedGit(t, root, "init", "-q", "-b", "main")
	writeFileAt(t, filepath.Join(root, "app", "main.go"), "package main\n")
	writeFileAt(t, filepath.Join(root, "lib", "lib.go"), "package lib\n")
	writeFileAt(t, filepath.Join(root, "other", "other.go"), "package other\n")
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\n")
	writeFileAt(t, filepath.Join(root, ".gitattributes"), "app/dropped.txt export-ignore\napp/subst.txt export-subst\n")
	writeFileAt(t, filepath.Join(root, "app", "dropped.txt"), "kept\n")
	writeFileAt(t, filepath.Join(root, "app", "subst.txt"), "$Format:%H$\n")
	treeKeyedGit(t, root, "add", "-A")
	treeKeyedGit(t, root, "commit", "-q", "-m", "feat: the workspace")
	treeKeyedGit(t, root, "tag", "-a", "v1.0.0", "-m", "release 1.0.0")
	writeFileAt(t, filepath.Join(root, "app", "dist", "out.js"), "built\n")
	return root
}

func TestTreeFactsRepoIsTheSameOnAForeignMachine(t *testing.T) {
	gittest.AssertMachineIndependent(t, func() string { return treeFactsRepo(t) })
}

// treeFactsJob is a job of project whose task declares the runtime inputs.
func treeFactsJob(project *workspacemodel.Project, inputs ...string) *jobmodel.ScheduledJob {
	ext := &extensionmodel.ExtensionDescription{Name: "@test/ext", Tasks: map[string]extensionmodel.TaskDefinition{"check": {}}}
	def := extensionmodel.JobDefinition{
		Name: "lint~check", ExtensionName: ext.Name, Cache: true,
		TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{Files: []string{"main.go"}, Runtime: inputs}},
	}
	return &jobmodel.ScheduledJob{Project: project, Extension: ext,
		Step: &extensionmodel.PipelineStep{ID: "check", Task: "check"}, JobDef: &def}
}

func treeFactsWorkspace(root string) *workspacemodel.Workspace {
	return testWorkspace(root,
		&workspacemodel.Project{ID: "/app", Name: "app", Path: "app"},
		&workspacemodel.Project{ID: "/lib", Name: "lib", Path: "lib"},
		&workspacemodel.Project{ID: "/other", Name: "other", Path: "other"})
}

func newRunCache(t *testing.T) *store.CacheManager {
	t.Helper()
	return store.NewCacheManager(store.NewLocalStore(t.TempDir()))
}

func keyOf(t *testing.T, ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, cache *store.CacheManager) string {
	t.Helper()
	hash, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
	if err != nil {
		t.Fatalf("key of %s: %v", job.Key(), err)
	}
	return hash
}

// A run reads each fact once, whatever the number of tasks that declare it,
// and the key and the context of each task answer from that read.
func TestARunReadsEachTreeFactOnce(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-run-reads-each-tree-fact-once")
	root := treeFactsRepo(t)
	ws := treeFactsWorkspace(root)
	var trackedReads, ignoredReads atomic.Int32
	savedTracked, savedIgnored := trackedPaths, ignoredDirectories
	trackedPaths = func(dir string) ([]string, error) { trackedReads.Add(1); return savedTracked(dir) }
	ignoredDirectories = func(dir string) ([]string, error) { ignoredReads.Add(1); return savedIgnored(dir) }
	t.Cleanup(func() { trackedPaths, ignoredDirectories = savedTracked, savedIgnored })

	cache := newRunCache(t)
	for _, project := range ws.Projects {
		job := treeFactsJob(project, extproto.RuntimeInputTrackedFiles, extproto.RuntimeInputIgnoredDirectories)
		keyOf(t, ws, job, cache)
		facts := RunTreeFacts(cache, root)
		if tracked, err := facts.TrackedUnder(TreeDirectory(job)); err != nil || len(tracked) == 0 {
			t.Fatalf("%s: tracked files %v, %v", project.ID, tracked, err)
		}
		if _, err := facts.IgnoredUnder(TreeDirectory(job)); err != nil {
			t.Fatal(err)
		}
	}
	if trackedReads.Load() != 1 || ignoredReads.Load() != 1 {
		t.Fatalf("a run of three tasks read the index %d times and the ignored directories %d times, want once each",
			trackedReads.Load(), ignoredReads.Load())
	}
}

// The files a line's last tag holds are extracted once per tag commit for
// every project of the line that declares releaseBaseline, and each project's
// context names its directory as the tag holds it.
func TestAReleaseBaselineIsExtractedOncePerTagCommit(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-release-baseline-is-extracted-once-per-tag-commit")
	root := treeFactsRepo(t)
	// A change after the tag that the baseline must not show.
	writeFileAt(t, filepath.Join(root, "app", "main.go"), "package main\n\nconst Changed = true\n")
	treeKeyedGit(t, root, "commit", "-q", "-am", "feat(app)!: change")
	ws := treeFactsWorkspace(root)
	app := treeFactsJob(ws.ProjectByID("/app"), extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles)
	lib := treeFactsJob(ws.ProjectByID("/lib"), extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles)

	var archives atomic.Int32
	saved := writeFilesAtCommit
	writeFilesAtCommit = func(root, commit string, paths []string, target string) error {
		archives.Add(1)
		return saved(root, commit, paths, target)
	}
	t.Cleanup(func() { writeFilesAtCommit = saved })

	cache := newRunCache(t)
	facts := RunTreeFacts(cache, root)
	facts.SetPlanned(ws, []*jobmodel.ScheduledJob{app, lib})
	keyOf(t, ws, app, cache)
	baselineOf := func(job *jobmodel.ScheduledJob) (putnamigit.ReleaseBaseline, string) {
		t.Helper()
		dir := filepath.Join(root, job.Project.Path)
		baseline, err := facts.ReleaseBaseline(dir, LineTagPattern(ws, ""))
		if err != nil {
			t.Fatal(err)
		}
		extracted, err := facts.BaselineDirectory(dir, LineTagPattern(ws, ""), baseline)
		if err != nil {
			t.Fatal(err)
		}
		return baseline, extracted
	}
	appBaseline, appDir := baselineOf(app)
	libBaseline, libDir := baselineOf(lib)
	if archives.Load() != 1 {
		t.Fatalf("two projects of one line extracted the tag %d times, want once", archives.Load())
	}
	for name, baseline := range map[string]putnamigit.ReleaseBaseline{"app": appBaseline, "lib": libBaseline} {
		if baseline.State != putnamigit.ReleaseBaselineTagged || baseline.Tag != "v1.0.0" {
			t.Fatalf("%s baseline = %+v, want the tagged baseline", name, baseline)
		}
	}
	if appDir == "" || libDir == "" {
		t.Fatalf("baseline directories = %q, %q; want both", appDir, libDir)
	}
	if !appBaseline.Breaking || libBaseline.Breaking {
		t.Errorf("breaking = app %v, lib %v; want only app's commit since the tag to declare a break",
			appBaseline.Breaking, libBaseline.Breaking)
	}
	// The files are the blobs the tag's tree names: no export attribute
	// drops or rewrites one.
	for name, want := range map[string]string{"main.go": "package main\n", "dropped.txt": "kept\n", "subst.txt": "$Format:%H$\n"} {
		data, err := os.ReadFile(filepath.Join(appDir, name))
		if err != nil || string(data) != want {
			t.Fatalf("app/%s at the tag = %q (%v), want %q", name, data, err, want)
		}
	}
	facts.Close()
	if _, err := os.Stat(appDir); !os.IsNotExist(err) {
		t.Errorf("the extraction outlived the run: %v", err)
	}
}

// A Git failure is not a fact: the key of a task that declares the fact fails,
// so the task runs uncached, and the fact is not answered.
func TestAGitFailureIsNotATreeFact(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-declared-tree-fact-is-keyed-and-carried")
	root := treeFactsRepo(t)
	ws := treeFactsWorkspace(root)
	failure := errors.New("git cannot run")
	savedTracked, savedIgnored := trackedPaths, ignoredDirectories
	trackedPaths = func(string) ([]string, error) { return nil, failure }
	ignoredDirectories = func(string) ([]string, error) { return nil, failure }
	t.Cleanup(func() { trackedPaths, ignoredDirectories = savedTracked, savedIgnored })

	for _, input := range []string{extproto.RuntimeInputTrackedFiles, extproto.RuntimeInputIgnoredDirectories} {
		cache := newRunCache(t)
		job := treeFactsJob(ws.ProjectByID("/app"), input)
		if _, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil); !errors.Is(err, failure) {
			t.Errorf("%s: key error = %v, want the Git failure", input, err)
		}
	}
	facts := RunTreeFacts(newRunCache(t), root)
	if paths, err := facts.TrackedUnder("app"); err == nil {
		t.Errorf("tracked files = %v with no error, want the failure", paths)
	}
	if paths, err := facts.IgnoredUnder("app"); err == nil {
		t.Errorf("ignored directories = %v with no error, want the failure", paths)
	}
}

// A project reached through a symbolic link is placed by the path Git names
// it by, so its release baseline directory holds the tagged files; a project
// whose directory the tag holds as a link names no directory and fails.
func TestAReleaseBaselineThroughALinkIsExtracted(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-release-baseline-is-extracted-once-per-tag-commit")
	if runtime.GOOS == "windows" {
		t.Skip("the fixture needs a symbolic link")
	}
	root := t.TempDir()
	treeKeyedGit(t, root, "init", "-q", "-b", "main")
	writeFileAt(t, filepath.Join(root, "shared", "app", "main.go"), "package tagged\n")
	if err := os.Symlink(filepath.Join("shared", "app"), filepath.Join(root, "app")); err != nil {
		t.Fatal(err)
	}
	treeKeyedGit(t, root, "add", "-A")
	treeKeyedGit(t, root, "commit", "-q", "-m", "feat: the workspace")
	treeKeyedGit(t, root, "tag", "-a", "v1.0.0", "-m", "release 1.0.0")
	ws := testWorkspace(root, &workspacemodel.Project{ID: "/app", Name: "app", Path: "app"})
	job := treeFactsJob(ws.ProjectByID("/app"), extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles)

	facts := RunTreeFacts(newRunCache(t), root)
	facts.SetPlanned(ws, []*jobmodel.ScheduledJob{job})
	t.Cleanup(facts.Close)
	dir := filepath.Join(root, "app")
	baseline, err := facts.ReleaseBaseline(dir, LineTagPattern(ws, ""))
	if err != nil || baseline.State != putnamigit.ReleaseBaselineTagged {
		t.Fatalf("baseline = %+v, %v; want tagged", baseline, err)
	}
	extracted, err := facts.BaselineDirectory(dir, LineTagPattern(ws, ""), baseline)
	if err != nil {
		t.Fatalf("baseline directory: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(extracted, "main.go")); err != nil || string(data) != "package tagged\n" {
		t.Fatalf("main.go in %s = %q (%v), want the tagged content", extracted, data, err)
	}

	// The tag holds the link itself, not a directory, at a project path.
	linked := baseline
	linked.Prefix = "app"
	if got, err := facts.BaselineDirectory(filepath.Join(root, "other"), LineTagPattern(ws, ""), linked); err == nil {
		t.Fatalf("a path the tag holds as a link named the directory %q, want an error", got)
	}
}

// Prime reads each declared work-tree fact before the run's first task: a
// directory a task creates afterwards is in neither the fact nor the key. The
// run asks for no fact and no key before the task writes, so only Prime can
// have read them first.
func TestPrimeReadsTheTreeFactsBeforeTheFirstTask(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-run-reads-each-tree-fact-once")
	root := treeFactsRepo(t)
	ws := treeFactsWorkspace(root)
	job := treeFactsJob(ws.ProjectByID("/app"), extproto.RuntimeInputIgnoredDirectories, extproto.RuntimeInputTrackedFiles)
	// The key of another run, which read the tree before the task wrote.
	before := keyOf(t, ws, job, newRunCache(t))
	cache := newRunCache(t)
	facts := RunTreeFacts(cache, root)
	facts.Prime([]*jobmodel.ScheduledJob{job})

	// A task of the run writes an ignored directory and stages a file.
	writeFileAt(t, filepath.Join(root, "app", "later", "dist", "x"), "x\n")
	writeFileAt(t, filepath.Join(root, "app", "staged.go"), "package main\n")
	treeKeyedGit(t, root, "add", "app/staged.go")

	ignored, err := facts.IgnoredUnder("app")
	if err != nil || slices.Contains(ignored, "app/later/dist") {
		t.Errorf("ignored directories = %v, %v; want the run's first read", ignored, err)
	}
	tracked, err := facts.TrackedUnder("app")
	if err != nil || slices.Contains(tracked, "app/staged.go") {
		t.Errorf("tracked files = %v, %v; want the run's first read", tracked, err)
	}
	if after := keyOf(t, ws, job, cache); after != before {
		t.Error("the key of one run moved with a change a task made")
	}
}

// A line's extraction holds a sibling's directory only when the sibling's
// baseline names the same tag commit: a project whose baseline names another
// commit extracts its own directory alone.
func TestAReleaseBaselineExtractsOnlySiblingsOfTheSameCommit(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-release-baseline-is-extracted-once-per-tag-commit")
	root := treeFactsRepo(t)
	first := treeKeyedGit(t, root, "rev-parse", "v1.0.0^{commit}")
	writeFileAt(t, filepath.Join(root, "lib", "lib.go"), "package lib\n\nconst Next = true\n")
	treeKeyedGit(t, root, "commit", "-q", "-am", "feat(lib): next")
	treeKeyedGit(t, root, "tag", "-a", "v1.1.0", "-m", "release 1.1.0")
	ws := treeFactsWorkspace(root)
	app := treeFactsJob(ws.ProjectByID("/app"), extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles)
	lib := treeFactsJob(ws.ProjectByID("/lib"), extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles)

	var extracted [][]string
	saved := writeFilesAtCommit
	writeFilesAtCommit = func(root, commit string, paths []string, target string) error {
		extracted = append(extracted, slices.Clone(paths))
		return saved(root, commit, paths, target)
	}
	t.Cleanup(func() { writeFilesAtCommit = saved })

	facts := RunTreeFacts(newRunCache(t), root)
	facts.SetPlanned(ws, []*jobmodel.ScheduledJob{app, lib})
	t.Cleanup(facts.Close)
	pattern := LineTagPattern(ws, "")
	libBaseline, err := facts.ReleaseBaseline(filepath.Join(root, "lib"), pattern)
	if err != nil || libBaseline.State != putnamigit.ReleaseBaselineTagged || libBaseline.Tag != "v1.1.0" {
		t.Fatalf("lib baseline = %+v, %v; want v1.1.0", libBaseline, err)
	}
	// app's baseline names the first release's commit, which lib's does not.
	appBaseline := putnamigit.ReleaseBaseline{
		State: putnamigit.ReleaseBaselineTagged, Pattern: pattern, Tag: "v1.0.0",
		Object: "tree " + treeKeyedGit(t, root, "rev-parse", "v1.0.0:app"), Commit: first, Prefix: "app",
	}
	if _, err := facts.BaselineDirectory(filepath.Join(root, "app"), pattern, appBaseline); err != nil {
		t.Fatalf("baseline directory: %v", err)
	}
	if len(extracted) != 1 || !slices.Equal(extracted[0], []string{"app"}) {
		t.Fatalf("extracted %v, want app alone: lib's baseline names another commit", extracted)
	}
}

// One project's failed baseline read drops only its own fact: a sibling of
// the line whose read fails is left out of the extraction, every other
// project of the line is still given its directory, and the extraction holds
// the same projects whichever of them asks first.
func TestASiblingsFailedBaselineReadFailsNoOtherProject(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-release-baseline-is-extracted-once-per-tag-commit")
	root := treeFactsRepo(t)
	ws := treeFactsWorkspace(root)
	inputs := []string{extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles}
	// lib, which fails, is planned between the two projects that ask.
	planned := []*jobmodel.ScheduledJob{
		treeFactsJob(ws.ProjectByID("/app"), inputs...),
		treeFactsJob(ws.ProjectByID("/lib"), inputs...),
		treeFactsJob(ws.ProjectByID("/other"), inputs...),
	}

	var extracted [][]string
	saved := writeFilesAtCommit
	writeFilesAtCommit = func(root, commit string, paths []string, target string) error {
		extracted = append(extracted, slices.Clone(paths))
		return saved(root, commit, paths, target)
	}
	t.Cleanup(func() { writeFilesAtCommit = saved })

	facts := RunTreeFacts(newRunCache(t), root)
	facts.SetPlanned(ws, planned)
	t.Cleanup(facts.Close)
	pattern := LineTagPattern(ws, "")
	// lib's read fails, and the run answers that failure every time.
	failure := errors.New("git cannot read lib's baseline")
	failed := &onceBaseline{}
	failed.once.Do(func() { failed.err = failure })
	facts.baselines[filepath.Join(root, "lib")+"\x00"+pattern] = failed
	if _, err := facts.ReleaseBaseline(filepath.Join(root, "lib"), pattern); !errors.Is(err, failure) {
		t.Fatalf("lib baseline error = %v, want the injected failure", err)
	}

	// app asks first, and lib lies between it and other in the line: other
	// is then given the extraction app's request filled.
	for _, project := range []string{"app", "other"} {
		dir := filepath.Join(root, project)
		baseline, err := facts.ReleaseBaseline(dir, pattern)
		if err != nil || baseline.State != putnamigit.ReleaseBaselineTagged {
			t.Fatalf("%s baseline = %+v, %v; want tagged", project, baseline, err)
		}
		got, err := facts.BaselineDirectory(dir, pattern, baseline)
		if err != nil {
			t.Fatalf("%s's baseline directory failed with its sibling's read: %v", project, err)
		}
		if _, err := os.Stat(got); err != nil {
			t.Fatalf("%s's baseline directory %q: %v", project, got, err)
		}
	}
	if len(extracted) != 1 {
		t.Fatalf("the line was extracted %d times (%v), want once", len(extracted), extracted)
	}
	paths := slices.Sorted(slices.Values(extracted[0]))
	if !slices.Equal(paths, []string{"app", "other"}) {
		t.Fatalf("extracted %v, want app and other: lib's baseline could not be read", extracted[0])
	}
}

// A tagged baseline of a workspace outside every work tree names no
// directory: the extraction has no repository to read, and says so.
func TestAReleaseBaselineOutsideAWorkTreeIsAnError(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-release-baseline-is-extracted-once-per-tag-commit")
	root := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(root))
	facts := RunTreeFacts(newRunCache(t), root)
	t.Cleanup(facts.Close)
	baseline := putnamigit.ReleaseBaseline{State: putnamigit.ReleaseBaselineTagged, Tag: "v1.0.0", Object: "tree 0", Commit: "0"}
	got, err := facts.BaselineDirectory(root, "v*", baseline)
	if err == nil || !strings.Contains(err.Error(), "outside a work tree") {
		t.Fatalf("baseline directory = %q, %v; want the outside-a-work-tree error", got, err)
	}
}

// releaseBaselineFiles adds nothing to a key: the directory it names is
// derived from the baseline the key already holds, so a task that asks for the
// files keys as the task that reads only the baseline.
func TestReleaseBaselineFilesMovesNoKey(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-release-baseline-is-extracted-once-per-tag-commit")
	root := treeFactsRepo(t)
	ws := treeFactsWorkspace(root)
	baseline := treeFactsJob(ws.ProjectByID("/app"), extproto.RuntimeInputReleaseBaseline)
	files := treeFactsJob(ws.ProjectByID("/app"), extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles)
	if a, b := keyOf(t, ws, baseline, newRunCache(t)), keyOf(t, ws, files, newRunCache(t)); a != b {
		t.Fatalf("releaseBaselineFiles moved the key (%s != %s)", a, b)
	}
}

// A lint keyed on the Go lint tasks' source patterns keeps its key when the
// project builds into its ignored output directories: the key's file walk
// never enters dist, its patterns leave .gen out, bin holds no Go file, and
// the task declares no tree fact that lists the directories Git ignores.
func TestABuildOutputDirectoryDoesNotMoveTheGoLintKey(t *testing.T) {
	root := treeFactsRepo(t)
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\nbin/\n.gen/\n")
	ws := treeFactsWorkspace(root)
	ext := &extensionmodel.ExtensionDescription{Name: "@test/ext", Tasks: map[string]extensionmodel.TaskDefinition{"check": {}}}
	def := extensionmodel.JobDefinition{
		Name: "lint~check", ExtensionName: ext.Name, Cache: true,
		TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
			Files: []string{"**/*.go", "!**/.gen/**", "go.mod"}}},
	}
	job := &jobmodel.ScheduledJob{Project: ws.ProjectByID("/app"), Extension: ext,
		Step: &extensionmodel.PipelineStep{ID: "check", Task: "check"}, JobDef: &def}
	if err := os.RemoveAll(filepath.Join(root, "app", "dist")); err != nil {
		t.Fatal(err)
	}
	fresh := keyOf(t, ws, job, newRunCache(t))
	writeFileAt(t, filepath.Join(root, "app", "dist", "gen.go"), "package dist\n")
	writeFileAt(t, filepath.Join(root, "app", ".gen", "api", "api.go"), "package api\n")
	writeFileAt(t, filepath.Join(root, "app", "bin", "app"), "binary\n")
	if built := keyOf(t, ws, job, newRunCache(t)); built != fresh {
		t.Fatalf("building into dist, .gen and bin moved the lint key (%s != %s)", built, fresh)
	}
}

// A task that reads a release baseline, as validate-api does, keeps
// its key when it starts declaring releaseBaselineFiles, and moves it only when
// it declares candidateFiles, which adds the candidate cut of its directory.
func TestAReleaseBaselineTaskMovesItsKeyOnlyByDeclaringTheCandidateCut(t *testing.T) {
	root := treeFactsRepo(t)
	ws := treeFactsWorkspace(root)
	project := ws.ProjectByID("/app")
	baseline := keyOf(t, ws, treeFactsJob(project, extproto.RuntimeInputReleaseBaseline), newRunCache(t))
	files := keyOf(t, ws, treeFactsJob(project, extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles), newRunCache(t))
	candidates := keyOf(t, ws, treeFactsJob(project, extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles,
		extproto.RuntimeInputCandidateFiles), newRunCache(t))
	if baseline != files {
		t.Errorf("releaseBaselineFiles moved the key (%s != %s)", baseline, files)
	}
	if candidates == files {
		t.Error("candidateFiles left the key where the baseline alone puts it")
	}
	again := keyOf(t, ws, treeFactsJob(project, extproto.RuntimeInputReleaseBaseline, extproto.RuntimeInputReleaseBaselineFiles,
		extproto.RuntimeInputCandidateFiles), newRunCache(t))
	if candidates != again {
		t.Errorf("one tree gave two keys with candidateFiles (%s != %s)", candidates, again)
	}
}

// A lint keyed on ordinary source patterns, as the TypeScript lint tasks are,
// keeps its key when the project builds into an ignored output directory:
// the key's file walk never enters dist, and the task declares no tree fact
// that lists the directories Git ignores.
func TestABuildOutputDirectoryDoesNotMoveALintKey(t *testing.T) {
	root := treeFactsRepo(t)
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\n")
	ws := treeFactsWorkspace(root)
	ext := &extensionmodel.ExtensionDescription{Name: "@test/ext", Tasks: map[string]extensionmodel.TaskDefinition{"check": {}}}
	def := extensionmodel.JobDefinition{
		Name: "lint~check", ExtensionName: ext.Name, Cache: true,
		TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
			Files: []string{"**/*.ts", "**/*.js", "**/*.json"}}},
	}
	job := &jobmodel.ScheduledJob{Project: ws.ProjectByID("/app"), Extension: ext,
		Step: &extensionmodel.PipelineStep{ID: "check", Task: "check"}, JobDef: &def}
	before := keyOf(t, ws, job, newRunCache(t))
	writeFileAt(t, filepath.Join(root, "app", "dist", "index.js"), "export {};\n")
	writeFileAt(t, filepath.Join(root, "app", "dist", "index.test.js"), "test.only('a', () => {});\n")
	if after := keyOf(t, ws, job, newRunCache(t)); after != before {
		t.Fatalf("building into dist moved the lint key (%s != %s)", before, after)
	}
}

// A run that has read the candidate cut answers the tracked paths from it,
// with the index stamp taken before that read, and reads the index no second
// time: the cut lists every path of the index. Without a cut, the index is
// read.
func TestTheTrackedPathsComeFromTheCutTheRunRead(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-candidate-cut-is-keyed-and-carried")
	root := treeFactsRepo(t)
	treeKeyedGit(t, root, "rm", "-q", "--cached", "other/other.go")
	writeFileAt(t, filepath.Join(root, "lib", "new.go"), "package lib\n")
	want, err := putnamigit.TrackedPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	read := func(dir string) ([]string, error) { reads.Add(1); return putnamigit.TrackedPaths(dir) }

	facts := NewTreeFacts(root)
	facts.currentCut()
	paths, stamp, stamped, err := facts.TrackedRead(read)
	if err != nil || !slices.Equal(paths, want) || reads.Load() != 0 {
		t.Fatalf("tracked from the cut = %v (%v), %d index reads; want %v and none", paths, err, reads.Load(), want)
	}
	if current, ok := putnamigit.ReadIndexStamp(root); !stamped || !ok || current != stamp {
		t.Fatalf("the stamp of the cut's read %v (%v) is not the index's %v", stamp, stamped, current)
	}

	fresh := NewTreeFacts(root)
	if paths, _, _, err := fresh.TrackedRead(read); err != nil || !slices.Equal(paths, want) || reads.Load() != 1 {
		t.Fatalf("tracked without a cut = %v (%v), %d index reads; want %v and one", paths, err, reads.Load(), want)
	}
}
