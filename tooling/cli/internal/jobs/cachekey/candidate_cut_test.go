package cachekey

import (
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
	protocoljob "go.putnami.dev/protocol/job"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
)

// cutJob is a job of project whose task keys key and declares the runtime
// inputs of key.Runtime.
func cutJob(project *workspacemodel.Project, key extensionmodel.TaskCacheKey) *jobmodel.ScheduledJob {
	ext := &extensionmodel.ExtensionDescription{Name: "@test/ext", Tasks: map[string]extensionmodel.TaskDefinition{"check": {}}}
	def := extensionmodel.JobDefinition{Name: "lint~check", ExtensionName: ext.Name, Cache: true,
		TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &key}}
	return &jobmodel.ScheduledJob{Project: project, Extension: ext,
		Step: &extensionmodel.PipelineStep{ID: "check", Task: "check"}, JobDef: &def}
}

// candidateIdentity is the candidateFiles pair of the job's key, and the
// pair the digest of what the job's context carries would make.
func candidateIdentity(t *testing.T, ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, facts *TreeFacts) (keyed, carried string) {
	t.Helper()
	identity, err := treeFactIdentity(ws, job, nil, facts)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range identity {
		if strings.HasPrefix(pair, extproto.RuntimeInputCandidateFiles+"=") {
			keyed = pair
		}
	}
	directories := CandidateDirectories(ws, job)
	files, found, err := facts.CandidatesUnder(job.Key(), directories)
	if err != nil || !found {
		t.Fatalf("context cut: %v, found %v", err, found)
	}
	return keyed, extproto.RuntimeInputCandidateFiles + "=" + candidatesDigest(directories, files, facts.contextCut(job.Key()).diskFacts(facts.root))
}

// The key holds exactly the cut the context carries: a change of the index
// mode alone, or a candidate added in a closure member alone, moves the key,
// and after each the key is the digest of what the context carries.
func TestTheKeyHoldsTheCutTheContextCarries(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-candidate-cut-is-keyed-and-carried")
	root := treeFactsRepo(t)
	lib := &workspacemodel.Project{ID: "/lib", Name: "lib", Path: "lib"}
	app := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app", Dependencies: []string{"lib"}}
	ws := testWorkspace(root, lib, app, &workspacemodel.Project{ID: "/other", Name: "other", Path: "other"})
	ws.Graph = workspacemodel.BuildGraph(ws.Projects)
	job := cutJob(app, extensionmodel.TaskCacheKey{Files: []string{"main.go"}, ClosureFiles: []string{"git:**/*"},
		Runtime: []string{extproto.RuntimeInputCandidateFiles}})

	fresh := func() *TreeFacts { return NewTreeFacts(root) }
	keyed, carried := candidateIdentity(t, ws, job, fresh())
	if keyed == "" || keyed != carried {
		t.Fatalf("key %q, context %q: want the digest of the context", keyed, carried)
	}
	for _, step := range []struct {
		name string
		edit func()
	}{
		{"the index mode alone", func() { treeKeyedGit(t, root, "update-index", "--chmod=+x", "app/main.go") }},
		{"an untracked candidate of a closure member", func() { writeFileAt(t, filepath.Join(root, "lib", "new.go"), "package lib\n") }},
		{"staging it", func() { treeKeyedGit(t, root, "add", "lib/new.go") }},
		{"a directory link", func() { linkAt(t, "../lib", filepath.Join(root, "app", "assets")) }},
		// The same path and mode, another target: a task that follows the
		// link reads another tree.
		{"retargeting the untracked link", func() { linkAt(t, "../other", filepath.Join(root, "app", "assets")) }},
		{"staging the link", func() { treeKeyedGit(t, root, "add", "app/assets") }},
		{"retargeting the tracked link", func() { linkAt(t, "../lib", filepath.Join(root, "app", "assets")) }},
		// The index still lists a regular file the work tree replaced by a
		// link, or no longer holds: a task that reads the disk sees either.
		{"replacing a tracked file by a link", func() { linkAt(t, "new.go", filepath.Join(root, "lib", "lib.go")) }},
		{"deleting a tracked file without staging", func() {
			if err := os.Remove(filepath.Join(root, "lib", "lib.go")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		step.edit()
		after, carriedAfter := candidateIdentity(t, ws, job, fresh())
		if after == keyed {
			t.Errorf("%s kept the key", step.name)
		}
		if after != carriedAfter {
			t.Errorf("%s: key %q, context %q: want the digest of the context", step.name, after, carriedAfter)
		}
		// The workspace's `git:**` digest, listed from the same read, is the
		// one Git lists.
		if viaGit, viaCut, gitErr, cutErr := cutDigests(t, root); gitErr != nil || cutErr != nil || viaGit != viaCut {
			t.Errorf("%s: the workspace digest from the cut %q (%v) is not the Git one %q (%v)", step.name, viaCut, cutErr, viaGit, gitErr)
		}
		keyed = after
	}
}

// A run reads the cut once, and again only after a write of the run that can
// change it: a key and the context of its job carry the read the key took,
// and the next key reads the cut again. A write under an ignored .putnami,
// where command outputs live, reads nothing again; under one Git does not
// ignore, it does.
func TestAWriteOfTheRunReadsTheCutAgain(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-write-of-the-run-reads-the-cut-again")
	root := treeFactsRepo(t)
	// The store and the command outputs live under .putnami, which the
	// workspace ignores.
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\n.putnami\n")
	writeFileAt(t, filepath.Join(root, ".putnami", "cache.json"), "{}\n")
	ws := treeFactsWorkspace(root)
	var reads atomic.Int32
	saved := candidateFiles
	candidateFiles = func(dir string) ([]protocoljob.CandidateFile, []string, error) { reads.Add(1); return saved(dir) }
	t.Cleanup(func() { candidateFiles = saved })
	job := cutJob(ws.ProjectByID("/app"), extensionmodel.TaskCacheKey{Files: []string{"main.go"},
		Runtime: []string{extproto.RuntimeInputCandidateFiles}})
	facts := NewTreeFacts(root)
	facts.Prime([]*jobmodel.ScheduledJob{job})
	keyed, _ := candidateIdentity(t, ws, job, facts)

	generated := filepath.Join(root, "app", "gen", "doc.md")
	writeFileAt(t, generated, "# generated\n")
	facts.InvalidateCut([]string{filepath.Join(root, ".putnami", "out", "app")})
	if keyedAgain, _ := candidateIdentity(t, ws, job, facts); keyedAgain != keyed || reads.Load() != 1 {
		t.Fatalf("a write under .putnami read the cut again (%d reads)", reads.Load())
	}
	facts.InvalidateCut([]string{filepath.Join(root, "app", "gen")})
	// The context still carries the read the key took.
	if files, _, _ := facts.CandidatesUnder(job.Key(), []string{"app"}); slices.ContainsFunc(files, func(f protocoljob.CandidateFile) bool {
		return f.Path == "app/gen/doc.md"
	}) {
		t.Fatal("the context of a keyed job left the read its key took")
	}
	after, carried := candidateIdentity(t, ws, job, facts)
	if after == keyed || after != carried || reads.Load() != 2 {
		t.Fatalf("after the write: key %q (before %q), context %q, %d reads; want a new read the context carries", after, keyed, carried, reads.Load())
	}
	// A job whose key took no read, such as an uncached one, carries the
	// current read.
	uncached := cutJob(ws.ProjectByID("/app"), extensionmodel.TaskCacheKey{Runtime: []string{extproto.RuntimeInputCandidateFiles}})
	uncached.JobDef.Cache = false
	uncached.JobDef.Name = "package~stage"
	files, _, err := facts.CandidatesUnder(uncached.Key(), []string{"app"})
	if err != nil || !slices.ContainsFunc(files, func(f protocoljob.CandidateFile) bool { return f.Path == "app/gen/doc.md" }) {
		t.Fatalf("an uncached job does not see the file a task of the run wrote: %v %v", files, err)
	}
}

// A .putnami directory Git does not ignore holds candidates, so a write under
// it reads the cut again.
func TestAWriteUnderAPutnamiDirectoryGitListsReadsTheCutAgain(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-write-of-the-run-reads-the-cut-again")
	root := treeFactsRepo(t)
	writeFileAt(t, filepath.Join(root, ".putnami", "cache.json"), "{}\n")
	var reads atomic.Int32
	saved := candidateFiles
	candidateFiles = func(dir string) ([]protocoljob.CandidateFile, []string, error) { reads.Add(1); return saved(dir) }
	t.Cleanup(func() { candidateFiles = saved })
	facts := NewTreeFacts(root)
	facts.currentCut()
	facts.InvalidateCut([]string{filepath.Join(root, ".putnami", "out")})
	facts.currentCut()
	if reads.Load() != 2 {
		t.Fatalf("a write under a .putnami Git lists read the cut %d times, want twice", reads.Load())
	}
}

// A write of the run reads the cut again only for a key whose directories it
// reaches, at, below or above them: a key of another project keeps the
// current read, whose listing there the write did not change. A write under
// .git, where Git keeps its own exclude rules, reaches every key. A write
// under .putnami asks Git whether .putnami is excluded only once a key it
// reaches asks for the cut, here the workspace's.
func TestAWriteReadsTheCutAgainOnlyForTheKeysItReaches(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-write-of-the-run-reads-the-cut-again")
	root := treeFactsRepo(t)
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\n.putnami\n")
	ws := treeFactsWorkspace(root)
	var reads, asks atomic.Int32
	savedFiles, savedIgnores := candidateFiles, ignoresDirectories
	candidateFiles = func(dir string) ([]protocoljob.CandidateFile, []string, error) { reads.Add(1); return savedFiles(dir) }
	ignoresDirectories = func(root string, rels []string) (map[string]bool, error) {
		asks.Add(1)
		return savedIgnores(root, rels)
	}
	t.Cleanup(func() { candidateFiles, ignoresDirectories = savedFiles, savedIgnores })
	key := extensionmodel.TaskCacheKey{Files: []string{"main.go"}, Runtime: []string{extproto.RuntimeInputCandidateFiles}}
	app, lib := cutJob(ws.ProjectByID("/app"), key), cutJob(ws.ProjectByID("/lib"), key)
	facts := NewTreeFacts(root)
	facts.Prime([]*jobmodel.ScheduledJob{app, lib})
	appKeyed, _ := candidateIdentity(t, ws, app, facts)
	libKeyed, _ := candidateIdentity(t, ws, lib, facts)

	writeFileAt(t, filepath.Join(root, "app", "gen", "doc.md"), "# generated\n")
	facts.InvalidateCut([]string{filepath.Join(root, "app", "gen"), filepath.Join(root, ".putnami", "out", "app")})
	if again, carried := candidateIdentity(t, ws, lib, facts); again != libKeyed || again != carried || reads.Load() != 1 {
		t.Fatalf("a write under app read the cut again for lib's key (%d reads)", reads.Load())
	}
	if asks.Load() != 0 {
		t.Fatal("a write under .putnami asked Git before a key it reaches asked for the cut")
	}
	if again, carried := candidateIdentity(t, ws, app, facts); again == appKeyed || again != carried || reads.Load() != 2 {
		t.Fatalf("a write under app kept app's key (%d reads)", reads.Load())
	}
	// A write above the directory reaches it.
	facts.InvalidateCut([]string{root})
	if candidateIdentity(t, ws, lib, facts); reads.Load() != 3 {
		t.Fatalf("a write of the workspace root kept lib's read (%d reads)", reads.Load())
	}
	// A write under .git reaches every key.
	facts.InvalidateCut([]string{filepath.Join(root, ".git", "info", "exclude")})
	if candidateIdentity(t, ws, lib, facts); reads.Load() != 4 {
		t.Fatalf("a write under .git kept lib's read (%d reads)", reads.Load())
	}
	// The workspace's cut is reached by a write under .putnami, which Git
	// excludes: it asks once and reads nothing again.
	facts.InvalidateCut([]string{filepath.Join(root, ".putnami", "out", "lib")})
	facts.currentCut()
	if reads.Load() != 4 || asks.Load() != 1 {
		t.Fatalf("a write under an excluded .putnami: %d reads, %d asks; want 4 and 1", reads.Load(), asks.Load())
	}
	// The excluded writes are dropped: another one asks nothing more, and a
	// write outside .putnami still reaches the key.
	facts.InvalidateCut([]string{filepath.Join(root, ".putnami", "out", "other"), filepath.Join(root, "lib", "gen")})
	if candidateIdentity(t, ws, lib, facts); reads.Load() != 5 || asks.Load() != 1 {
		t.Fatalf("after the drop: %d reads, %d asks; want 5 and 1", reads.Load(), asks.Load())
	}
}

// A key that keeps the current read after a write holds the cut a fresh read
// gives: a .gitignore written above the key's directory, at the workspace root,
// and a write a symbolic link leads into the key's directory both reach it.
func TestAKeptReadIsTheCutAFreshReadGives(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-write-of-the-run-reads-the-cut-again")
	root := treeFactsRepo(t)
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\n.putnami\n")
	writeFileAt(t, filepath.Join(root, "lib", "extra.txt"), "untracked\n")
	if err := os.MkdirAll(filepath.Join(root, "lib", "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "lib", "out"), filepath.Join(root, "app", "out")); err != nil {
		t.Fatal(err)
	}
	ws := treeFactsWorkspace(root)
	key := extensionmodel.TaskCacheKey{Files: []string{"lib.go"}, Runtime: []string{extproto.RuntimeInputCandidateFiles}}
	lib := cutJob(ws.ProjectByID("/lib"), key)
	facts := NewTreeFacts(root)
	facts.Prime([]*jobmodel.ScheduledJob{lib})
	candidateIdentity(t, ws, lib, facts)
	for _, step := range []struct {
		name  string
		write func() string
	}{
		{"a .gitignore at the workspace root", func() string {
			path := filepath.Join(root, ".gitignore")
			writeFileAt(t, path, "dist/\n.putnami\nextra.txt\n")
			return path
		}},
		{"a repository nested at the directory", func() string {
			treeKeyedGit(t, filepath.Join(root, "lib"), "init", "-q")
			return filepath.Join(root, "lib", ".git")
		}},
		{"a write through a link into the directory", func() string {
			path := filepath.Join(root, "app", "out", "gen.txt")
			writeFileAt(t, path, "generated\n")
			return path
		}},
	} {
		facts.InvalidateCut([]string{step.write()})
		kept, carried := candidateIdentity(t, ws, lib, facts)
		fresh, _ := candidateIdentity(t, ws, lib, NewTreeFacts(root))
		if kept != fresh || carried != fresh {
			t.Errorf("after %s: key %q, context %q, a fresh read %q", step.name, kept, carried, fresh)
		}
	}
}

// reachedPath maps a write to the directory whose cut it can change.
func TestReachedPath(t *testing.T) {
	for rel, want := range map[string]string{
		"lib/out/x.js":               "lib/out/x.js",
		".gitignore":                 ".",
		"packages/.gitignore":        "packages",
		".git/info/exclude":          ".",
		".GIT":                       ".",
		"packages/.git/info/exclude": "packages",
		"packages/.git":              "packages",
		"Lib/Out":                    "lib/out",
	} {
		if got := reachedPath(rel); got != want {
			t.Errorf("reachedPath(%q) = %q, want %q", rel, got, want)
		}
	}
}

// A write under a declared output directory Git excludes as a whole, below
// which the cut lists nothing, leaves the workspace's cut as it is, once the
// question about .putnami was asked: that one question names every output.
// Before it, such a write reads the cut again, as before. A write under an
// output where the cut lists a tracked file, or one Git does not exclude,
// reads the cut again, and so does a write under any output but .putnami once
// a write of the run named a .gitignore. An output in a nested repository,
// which Git refuses to answer for, is not asked about and costs .putnami
// nothing.
func TestAWriteUnderAnIgnoredOutputLeavesTheCutAsItIs(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-write-of-the-run-reads-the-cut-again")
	root := treeFactsRepo(t)
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\n.putnami\ngen\n")
	writeFileAt(t, filepath.Join(root, "lib", "gen", "pinned.txt"), "tracked\n")
	treeKeyedGit(t, root, "add", "-f", filepath.Join("lib", "gen", "pinned.txt"))
	var reads, asks atomic.Int32
	savedFiles, savedIgnores := candidateFiles, ignoresDirectories
	candidateFiles = func(dir string) ([]protocoljob.CandidateFile, []string, error) { reads.Add(1); return savedFiles(dir) }
	ignoresDirectories = func(root string, rels []string) (map[string]bool, error) {
		asks.Add(1)
		return savedIgnores(root, rels)
	}
	t.Cleanup(func() { candidateFiles, ignoresDirectories = savedFiles, savedIgnores })
	facts := NewTreeFacts(root)
	nested := filepath.Join(root, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	treeKeyedGit(t, nested, "init", "-q")
	facts.outputs = []string{filepath.Join(root, ".putnami"), filepath.Join(root, "app", "gen"),
		filepath.Join(root, "lib", "gen"), filepath.Join(root, "other", "build"), filepath.Join(nested, "gen")}
	facts.currentCut()

	step := func(name string, written string, wantReads, wantAsks int32) {
		t.Helper()
		writeFileAt(t, filepath.Join(written, "out.txt"), name+"\n")
		facts.InvalidateCut([]string{written})
		facts.currentCut()
		if reads.Load() != wantReads || asks.Load() != wantAsks {
			t.Fatalf("%s: %d reads and %d asks, want %d and %d", name, reads.Load(), asks.Load(), wantReads, wantAsks)
		}
	}
	step("an ignored output before .putnami was asked about", filepath.Join(root, "app", "gen"), 2, 0)
	step("a write under .putnami", filepath.Join(root, ".putnami", "out", "app"), 2, 1)
	step("an ignored output once Git answered", filepath.Join(root, "app", "gen", "conf"), 2, 1)
	step("an ignored output where the cut lists a tracked file", filepath.Join(root, "lib", "gen"), 3, 1)
	step("an output Git does not exclude", filepath.Join(root, "other", "build"), 4, 1)
	step("a write outside every output", filepath.Join(root, "app", "src"), 5, 1)
	step("an output Git refuses to answer for", filepath.Join(nested, "gen"), 6, 1)
	step("another write under .putnami", filepath.Join(root, ".putnami", "out", "lib"), 6, 1)
	gitignore := filepath.Join(root, ".gitignore")
	writeFileAt(t, gitignore, "dist/\n.putnami\n")
	facts.InvalidateCut([]string{gitignore})
	facts.currentCut()
	step("an output once a .gitignore was written", filepath.Join(root, "app", "gen", "later"), 8, 1)
	step(".putnami once a .gitignore was written", filepath.Join(root, ".putnami", "out", "late"), 8, 1)

	// A write that names a directory above an output may have written the
	// rules that exclude it, here by removing them: a later write under the
	// output reads the cut again, and the read is the cut a fresh read gives.
	writeFileAt(t, gitignore, "dist/\n.putnami\ngen\n")
	again := NewTreeFacts(root)
	again.outputs = facts.outputs
	again.currentCut()
	readsBefore := reads.Load()
	putnamiWrite := filepath.Join(root, ".putnami", "out", "again")
	writeFileAt(t, filepath.Join(putnamiWrite, "out.txt"), "again\n")
	again.InvalidateCut([]string{putnamiWrite})
	again.currentCut()
	if err := os.RemoveAll(filepath.Join(root, "app", "gen")); err != nil {
		t.Fatal(err)
	}
	again.InvalidateCut([]string{filepath.Join(root, "app", "gen")})
	again.currentCut()
	if reads.Load() != readsBefore {
		t.Fatalf("writes under excluded outputs read the cut %d times, want none", reads.Load()-readsBefore)
	}
	writeFileAt(t, filepath.Join(root, "app", ".gitignore"), "!gen\n")
	again.InvalidateCut([]string{filepath.Join(root, "app")})
	again.currentCut()
	writeFileAt(t, filepath.Join(root, "app", "gen", "after.txt"), "after\n")
	again.InvalidateCut([]string{filepath.Join(root, "app", "gen")})
	if kept, fresh := again.currentCut(), NewTreeFacts(root).currentCut(); !slices.Equal(kept.files, fresh.files) {
		t.Fatal("after a write above an output, the kept read lists other candidates than a fresh read")
	}

	// A write that names the workspace root may have rewritten the
	// repository's own exclude rules, which no .gitignore shows.
	if !again.aboveAnOutput(root) {
		t.Fatal("a write of the workspace root did not count as a write of Git's rules")
	}
}

// Outside every repository the cut is read once per run: a write under
// .putnami or a project keeps that answer, and only a write that may start a
// repository at the root, under its .git or of the root as a whole, reads it
// again.
func TestOutsideARepositoryTheCutIsReadOnce(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-write-of-the-run-reads-the-cut-again")
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "app", "main.go"), "package main\n")
	var reads atomic.Int32
	saved := candidateFiles
	candidateFiles = func(dir string) ([]protocoljob.CandidateFile, []string, error) { reads.Add(1); return saved(dir) }
	t.Cleanup(func() { candidateFiles = saved })
	facts := NewTreeFacts(root)
	if read := facts.currentCut(); !putnamigit.OutsideRepository(read.err) {
		t.Fatalf("cut error = %v, want outside every repository", read.err)
	}
	for _, written := range []string{filepath.Join(root, ".putnami", "out"), filepath.Join(root, "app", "gen"), filepath.Join(root, "app", ".git")} {
		facts.InvalidateCut([]string{written})
		if _, found, err := facts.currentCut().under([]string{"app"}); found || err != nil || reads.Load() != 1 {
			t.Fatalf("after a write of %s: found %v, error %v, %d reads, want the one read", written, found, err, reads.Load())
		}
	}
	for i, written := range []string{filepath.Join(root, ".git"), root} {
		facts.InvalidateCut([]string{written})
		if facts.currentCut(); reads.Load() != int32(i)+2 {
			t.Fatalf("a write of %s kept the answer (%d reads)", written, reads.Load())
		}
	}
}

// A write counts as a write of Git's rules about the outputs only where it may
// have changed them: at or above the repository's .git, or above an output
// whose .gitignore between them differs from what Git was asked with. A write
// above an output whose rules are unchanged, beside an output or below one
// does not. Removing the .gitignore that excludes an output moves the rules,
// and the cut read after a write under that output is the one a fresh read
// gives. A plan whose outputs change rebuilds the ancestors it checks.
func TestAWriteMovesTheRulesOnlyWhereTheyMayHaveChanged(t *testing.T) {
	spectest.Proves(t, treeFactsFeature, "tree-keyed-task-cache", "a-write-of-the-run-reads-the-cut-again")
	root := treeFactsRepo(t)
	writeFileAt(t, filepath.Join(root, ".gitignore"), "dist/\n.putnami\n")
	appRules := filepath.Join(root, "app", ".gitignore")
	writeFileAt(t, appRules, "gen\n")
	facts := NewTreeFacts(root)
	facts.outputs = []string{filepath.Join(root, ".putnami"), filepath.Join(root, "app", "gen")}
	if facts.aboveAnOutput(filepath.Join(root, "app")) {
		t.Fatal("a write counted as a write of the rules before Git was asked")
	}
	facts.currentCut()
	if excluded := facts.excludedOutputs(); !excluded["app/gen"] {
		t.Fatalf("excluded outputs = %v, want app/gen", excluded)
	}
	for _, written := range []string{filepath.Join(root, "app"), filepath.Join(root, "lib"), filepath.Join(root, "app", "gen", "deep")} {
		if facts.aboveAnOutput(written) {
			t.Fatalf("a write of %s, which changed no rule about an output, counted as a write of the rules", written)
		}
	}
	if !facts.aboveAnOutput(root) {
		t.Fatal("a write of the workspace root, above the repository's .git, did not count as a write of the rules")
	}

	// The removal of the rules that exclude app/gen, then a file under it.
	if err := os.Remove(appRules); err != nil {
		t.Fatal(err)
	}
	if !facts.aboveAnOutput(filepath.Join(root, "app")) {
		t.Fatal("a write above an output whose .gitignore was removed did not count as a write of the rules")
	}
	// The task names the directory it rewrote, not the .gitignore: the write
	// moves the rules because it lies above app/gen (aboveAnOutput).
	facts.InvalidateCut([]string{filepath.Join(root, "app")})
	facts.currentCut()
	writeFileAt(t, filepath.Join(root, "app", "gen", "new.txt"), "new\n")
	facts.InvalidateCut([]string{filepath.Join(root, "app", "gen")})
	kept, fresh := facts.currentCut(), NewTreeFacts(root).currentCut()
	if !slices.Equal(kept.files, fresh.files) || !slices.ContainsFunc(kept.files, func(file protocoljob.CandidateFile) bool {
		return file.Path == "app/gen/new.txt"
	}) {
		t.Fatalf("after the removal, the kept read lists %v, a fresh read %v", kept.files, fresh.files)
	}

	// Other outputs: the ancestors of the earlier ones no longer count.
	facts.outputs = []string{filepath.Join(root, ".putnami"), filepath.Join(root, "lib", "build")}
	if facts.aboveAnOutput(filepath.Join(root, "app")) {
		t.Fatal("a write above an output the plan no longer declares counted as a write of the rules")
	}
	if !facts.aboveAnOutput(filepath.Join(root, "lib")) {
		t.Fatal("a write above a newly declared output, whose rules Git was not asked with, did not count")
	}
}

// linkAt makes path a symbolic link to target, replacing what is there.
func linkAt(t *testing.T, target, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}
