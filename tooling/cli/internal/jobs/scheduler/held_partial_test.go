package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/store"
)

// partialTestPlan is three tasks of one project: lint keys on src/**, test on
// test/** and folds lint's key, and docs keys on docs/** and declares the
// project's out/ directory.
func partialTestPlan() []*jobmodel.ScheduledJob {
	lint := declaredJob("lint~lint", "lint", &extensionmodel.TaskDeclaration{})
	lint.JobDef.FilePatterns = []string{"src/**"}
	test := declaredJob("test~test", "test", &extensionmodel.TaskDeclaration{})
	test.JobDef.FilePatterns = []string{"test/**"}
	test.DependsOn = []string{lint.Key()}
	docs := declaredJob("build~docs", "docs", &extensionmodel.TaskDeclaration{
		Outputs: map[string]extensionmodel.DeclaredOutput{"out": dirDeclaration(extensionmodel.OutputRootProject, "out", true)},
	})
	docs.JobDef.FilePatterns = []string{"docs/**"}
	return []*jobmodel.ScheduledJob{lint, test, docs}
}

// partialFixture is a scheduler over partialTestPlan whose store holds the
// entry each task was served from, and the record a run that served them all
// left.
type partialFixture struct {
	f       *captureFixture
	planned []*jobmodel.ScheduledJob
	held    *heldPlan
	memory  *fakeChangedTree
}

func newPartialFixture(t *testing.T, planned ...*jobmodel.ScheduledJob) *partialFixture {
	t.Helper()
	if len(planned) == 0 {
		planned = partialTestPlan()
	}
	f := newCaptureFixture(t, planned...)
	root := filepath.Join(f.ws.Root, ".putnami", "store")
	for _, job := range planned {
		publishHeldTestEntry(t, root, job.Key())
	}
	for _, job := range planned {
		awaitWitnessed(t, root, heldTestKey(job.Key()))
	}
	result := servedResult(t, root, planned)
	result.artifacts = map[string]map[string]string{planned[0].Key(): {"report": "sha256:held"}}
	record := holdRecord(RunRequest{Workspace: f.ws, Plan: planned, Cache: f.cache}, result)
	held, ok := record.(*heldPlan)
	if !ok {
		t.Fatalf("the served run left no record: %v", record)
	}
	return &partialFixture{f: f, planned: planned, held: held, memory: &fakeChangedTree{}}
}

// offer is what a worker offers a run on the tree changed at rels, relative
// to the project.
func (p *partialFixture) offer(rels ...string) *changedTreeOffer {
	changed := make([]string, len(rels))
	for i, rel := range rels {
		changed[i] = filepath.Join(p.f.ws.Root, captureTestProject, rel)
	}
	return &changedTreeOffer{held: p.held, changed: changed, memory: p.memory}
}

// answeredKeys are the job keys answers holds, sorted.
func answeredKeys(answers map[string]partialAnswer) []string {
	keys := make([]string, 0, len(answers))
	for key := range answers {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// fakeChangedTree records what the scheduler tells a worker of a run on a
// changed tree.
type fakeChangedTree struct {
	fakeHeldRuns
	record             any
	changed            []string
	answered, keyed    int
	reason             string
	takeChangedCalls   int
	partialReportCalls int
}

func (f *fakeChangedTree) TakeChanged(string) (any, []string, []string) {
	f.takeChangedCalls++
	return f.record, f.changed, nil
}

func (f *fakeChangedTree) Partial(_ string, answered, keyed int, reason string) {
	f.partialReportCalls++
	f.answered, f.keyed, f.reason = answered, keyed, reason
}

// A change reaches the tasks whose key reads a changed path, and each task
// whose key folds a reached task's key: the run keys those, and answers the
// others from the held record, with the entry each was served from.
func TestAChangedTreeAnswersTheTasksItsChangeDoesNotReach(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine", "a-changed-tree-run-gives-the-same-keys-and-results")
	p := newPartialFixture(t)
	lint, docs := p.planned[0], p.planned[2]

	answers, reason := p.f.sched.unreached(p.offer("src/main.go"))
	if got, want := answeredKeys(answers), []string{docs.Key()}; reason != "" || !slices.Equal(got, want) {
		t.Fatalf("a source change answered %v (%q), want %v: lint reads it and test folds lint's key", got, reason, want)
	}
	if answers[docs.Key()].result.CacheKey != heldTestKey(docs.Key()) || !answers[docs.Key()].witness.Sound() {
		t.Errorf("the answer of %s is %+v, want its held key and the witness of its entry", docs.Key(), answers[docs.Key()])
	}

	answers, reason = p.f.sched.unreached(p.offer("test/main_test.go"))
	if got, want := answeredKeys(answers), []string{docs.Key(), lint.Key()}; reason != "" || !slices.Equal(got, want) {
		t.Fatalf("a test change answered %v (%q), want %v", got, reason, want)
	}
	if answers[lint.Key()].artifacts["report"] != "sha256:held" {
		t.Errorf("the answer of %s holds the artifact digests %v, want the held ones", lint.Key(), answers[lint.Key()].artifacts)
	}

	// A change of an output a task declares reaches it, though its key reads
	// no output; a change no key reads answers nothing.
	if answers, reason := p.f.sched.unreached(p.offer("src/main.go", "out/index.html")); len(answers) != 0 || !strings.Contains(reason, "no key reads") {
		t.Fatalf("an output change no key reads answered %v (%q), want the tree computed whole", answeredKeys(answers), reason)
	}
	if answers, reason := p.f.sched.unreached(p.offer("src/main.go", "docs/a.md", "test/a_test.go")); len(answers) != 0 || reason != "the change reaches every task" {
		t.Fatalf("a change of every task's inputs answered %v (%q)", answeredKeys(answers), reason)
	}
}

// The run answers nothing from the held record, and keys every task, when
// the change may move what it loaded and planned, or what the decision could
// weigh: a Putnami configuration or Git ignore file, a change wider than the
// run weighs, another plan, another workspace identity.
func TestAChangedTreeIsComputedWholeWhenTheChangeMayMoveThePlan(t *testing.T) {
	p := newPartialFixture(t)
	for _, rel := range []string{"putnami.json", ".gitignore", ".gitattributes"} {
		if answers, reason := p.f.sched.unreached(p.offer("src/main.go", rel)); answers != nil || !strings.Contains(reason, "configuration file") {
			t.Errorf("a change of %s answered %v (%q), want the tree computed whole", rel, answeredKeys(answers), reason)
		}
	}
	wide := make([]string, maxChangedPaths+1)
	for i := range wide {
		wide[i] = fmt.Sprintf("src/f%d.go", i)
	}
	if answers, reason := p.f.sched.unreached(p.offer(wide...)); answers != nil || !strings.Contains(reason, "wider") {
		t.Errorf("a change of %d paths answered %v (%q)", len(wide), answeredKeys(answers), reason)
	}

	other := *p.held
	other.keys = slices.Clone(p.held.keys)
	other.keys[0] = "/other:lint~lint"
	offer := p.offer("src/main.go")
	offer.held = &other
	if answers, reason := p.f.sched.unreached(offer); answers != nil || !strings.Contains(reason, "plan differs") {
		t.Errorf("another plan answered %v (%q)", answeredKeys(answers), reason)
	}

	moved := *p.held
	moved.identity = "another workspace"
	offer.held = &moved
	if answers, reason := p.f.sched.unreached(offer); answers != nil || !strings.Contains(reason, "identity") {
		t.Errorf("another workspace identity answered %v (%q)", answeredKeys(answers), reason)
	}

	moved = *p.held
	moved.toolchains = slices.Clone(p.held.toolchains)
	moved.meta = slices.Clone(p.held.meta)
	moved.toolchains[2], moved.meta[0] = "go 0.0", "another project version"
	offer.held = &moved
	if answers, reason := p.f.sched.unreached(p.offer("test/a_test.go")); len(answers) != 2 || reason != "" {
		t.Fatalf("the unmoved record answered %v (%q)", answeredKeys(answers), reason)
	}
	if answers, reason := p.f.sched.unreached(offer); answers != nil || reason != "the change reaches every task" {
		t.Errorf("a moved toolchain and project identity answered %v (%q)", answeredKeys(answers), reason)
	}

	p.f.sched.cfg.NoCache = true
	if answers, reason := p.f.sched.unreached(p.offer("src/main.go")); answers != nil || !strings.Contains(reason, "may not be answered") {
		t.Errorf("a run that refuses the cache answered %v (%q)", answeredKeys(answers), reason)
	}
}

// A build stamp the run rewrote before it keys reaches the task whose key
// reads it: through a file pattern when a field it reads moved, through a
// generate asset whenever the stamp moved but for its build time.
func TestARewrittenBuildStampReachesTheTasksThatReadIt(t *testing.T) {
	p := newPartialFixture(t)
	lint, docs := p.planned[0], p.planned[2]
	stamp := filepath.Join(p.f.ws.Root, captureTestProject, "src", "version.json")
	p.f.sched.movedStamps = []string{stamp}
	answers, _ := p.f.sched.unreached(p.offer("docs/a.md"))
	if len(answers) != 0 {
		t.Errorf("with lint's stamp moved and docs changed, the run answered %v, want none", answeredKeys(answers))
	}
	p.f.sched.movedStamps = nil

	asset := filepath.Join(p.f.ws.Root, captureTestProject, ".gen", "version.json")
	project := *docs.Project
	project.Config = &wsproto.ProjectConfig{}
	if err := json.Unmarshal([]byte(`{"options":{"generate":{"assets":[{"from":".gen/version.json"}]}}}`), project.Config); err != nil {
		t.Fatal(err)
	}
	docs.Project = &project
	if got := cachekey.GenerateAssetFiles(p.f.ws, docs); !slices.Contains(got, asset) {
		t.Fatalf("the generate asset resolves to %v, not %s", got, asset)
	}
	p.f.sched.writtenStamps = []string{asset}
	answers, _ = p.f.sched.unreached(p.offer("test/a_test.go"))
	if got, want := answeredKeys(answers), []string{lint.Key()}; !slices.Equal(got, want) {
		t.Errorf("with docs' asset rewritten, the run answered %v, want %v", got, want)
	}
}

// A task that consumes an invocation, runs once for the workspace, or is
// source-bound in a changed project is computed; one the cache bypass refuses
// is too.
func TestATaskWhoseShapeTheHeldRecordCannotAnswerIsComputed(t *testing.T) {
	p := newPartialFixture(t)
	docs := p.planned[2]
	s := p.f.sched
	changed := []string{filepath.Join(s.ws.Root, captureTestProject, "test", "a_test.go")}
	if !s.answerable(docs, changed) {
		t.Fatal("docs is not answerable, so this test proves nothing")
	}
	once := *docs
	once.SelectedProjects = []*workspacemodel.Project{docs.Project}
	if s.answerable(&once, changed) {
		t.Error("a task that runs once for the workspace is answerable")
	}
	consumer := *docs
	consumer.InvocationProducer = p.planned[0]
	if s.answerable(&consumer, changed) {
		t.Error("a consumer of an invocation is answerable")
	}
	bound := *docs
	jobDef := *docs.JobDef
	jobDef.TaskCachePolicy = &extensionmodel.TaskCachePolicy{SourceBound: true}
	bound.JobDef = &jobDef
	if !cachekey.TaskIsSourceBound(&bound) || s.answerable(&bound, changed) {
		t.Error("a source-bound task of the changed project is answerable")
	}
	if !s.answerable(&bound, []string{filepath.Join(s.ws.Root, "other", "a.go")}) {
		t.Error("a source-bound task of an unchanged project is not answerable")
	}
	bypassed := *docs
	bypassedDef := *docs.JobDef
	bypassedDef.Cache = false
	bypassed.JobDef = &bypassedDef
	if cachekey.IsCacheEnabled(&bypassed, s.bypass) || s.answerable(&bypassed, changed) {
		t.Error("a task that does not use the cache is answerable")
	}
	if !planningFile("/w/p/putnami.extension.json") || planningFile("/w/p/src/main.go") {
		t.Error("planningFile does not tell a Putnami manifest from a source file")
	}
}

// The run completes an answered task in line, as a hit completes: it
// publishes the held key and artifact digests for its dependents, replays the
// held result's events, records the entry's witness and counts a local hit.
func TestAnAnsweredTaskIsCompletedAsALocalHit(t *testing.T) {
	p := newPartialFixture(t)
	lint := p.planned[0]
	s := p.f.sched
	s.servedEntries = map[string]store.EntryWitness{}
	s.servedArtifacts = map[string]map[string]string{}
	s.cacheStats = &cachekey.CacheStats{}
	s.changedTree = p.offer("docs/a.md")
	s.answerUnreached()
	if p.memory.partialReportCalls != 1 || p.memory.answered != 2 || p.memory.keyed != 1 || p.memory.reason != "" {
		t.Fatalf("the worker was told %+v, want 2 tasks answered and 1 keyed", p.memory)
	}

	pending, released := s.splitAnswered([]*jobmodel.ScheduledJob{lint, p.planned[2]}, nil)
	if len(pending) != 1 || pending[0] != p.planned[2] || len(released) != 1 || released[0] != lint {
		t.Fatalf("split %v and %v, want docs pending and lint released", pending, released)
	}

	var mu sync.Mutex
	hashes, results, completed := map[string]string{}, map[string]*jobmodel.JobResult{}, 0
	s.partialHashes = hashes
	if !s.completeAnswered(lint, results, &mu, &completed) || completed != 1 {
		t.Fatalf("lint was not completed in line (%d completed)", completed)
	}
	if hashes[lint.Key()] != heldTestKey(lint.Key()) || hashes[cachekey.ArtifactDigestKey(lint.Key(), "report")] != "sha256:held" {
		t.Errorf("lint published %v, want its held key and artifact digest", hashes)
	}
	if results[lint.Key()] == nil || results[lint.Key()].Reuse != jobmodel.ReuseLocalCache || !s.servedEntries[lint.Key()].Sound() ||
		s.servedArtifacts[lint.Key()]["report"] != "sha256:held" {
		t.Errorf("lint completed as %+v with witness %+v, want a local hit served from its entry", results[lint.Key()], s.servedEntries[lint.Key()])
	}
	if s.completeAnswered(p.planned[2], results, &mu, &completed) || completed != 1 {
		t.Error("docs, which the change reaches, was completed in line")
	}

	// A run whose answers' entries moved answers none.
	other := newPartialFixture(t)
	if err := os.RemoveAll(heldTestEntryDir(filepath.Join(other.f.ws.Root, ".putnami", "store"), other.planned[0].Key())); err != nil {
		t.Fatal(err)
	}
	other.f.sched.changedTree = other.offer("docs/a.md")
	other.f.sched.answerUnreached()
	if len(other.f.sched.partial) != 0 || !strings.Contains(other.memory.reason, "cache entry moved") {
		t.Errorf("with an entry evicted the run answered %v and told %q", answeredKeys(other.f.sched.partial), other.memory.reason)
	}
}

// A worker that answers a changed tree hands the plan the record and the
// changed paths; one that offers no record or no path hands nothing.
func TestTakeChangedTreeHandsTheRecordAndThePaths(t *testing.T) {
	held := &heldPlan{}
	memory := &fakeChangedTree{record: held, changed: []string{"/w/a"}}
	if offer := takeChangedTree(memory, "/w"); offer == nil || offer.held != held || !slices.Equal(offer.changed, []string{"/w/a"}) {
		t.Fatalf("the offer is %+v", offer)
	}
	memory.changed = nil
	if offer := takeChangedTree(memory, "/w"); offer != nil {
		t.Errorf("with no changed path the offer is %+v", offer)
	}
	if offer := takeChangedTree(&fakeHeldRuns{}, "/w"); offer != nil {
		t.Errorf("a worker that answers no changed tree offered %+v", offer)
	}
	var calls int
	runOrAnswer(context.Background(), RunRequest{Workspace: testWorkspace(t.TempDir())}, &fakeChangedTree{record: held, changed: []string{"/w/a"}},
		func(offer *changedTreeOffer) *SchedulerResult {
			calls++
			if offer == nil || offer.held != held {
				t.Errorf("the plan was offered %+v", offer)
			}
			return &SchedulerResult{}
		})
	if calls != 1 {
		t.Errorf("the plan ran %d times", calls)
	}
}

// writeVersionFiles tells which stamps it rewrote moved what a file pattern
// reads, and which moved what a generate asset reads: a commit moves only the
// latter, a project's name both.
func TestARewrittenStampMovesWhatEachReaderReads(t *testing.T) {
	p := newPartialFixture(t)
	stamp := filepath.Join(p.f.ws.Root, captureTestProject, ".gen", "version.json")
	write := func(versions cachekey.RunVersions) (tree, asset bool) {
		t.Helper()
		wrote := false
		writeVersionFiles(p.f.ws, p.planned[:1], versions, "2026-01-01T00:00:00Z", true, nil, func(path string, treeMoved, assetMoved bool) {
			if path == stamp {
				wrote, tree, asset = true, treeMoved, assetMoved
			}
		})
		if !wrote {
			t.Fatalf("no stamp was written at %s", stamp)
		}
		return tree, asset
	}
	if tree, asset := write(nil); !tree || !asset {
		t.Errorf("a first stamp moved %v for a file pattern and %v for a generate asset, want both", tree, asset)
	}
	clean := cachekey.RunVersions{"": {Full: "1.0.0-a", SHA: "a", Suffix: "a"}}
	write(clean)
	if tree, asset := write(cachekey.RunVersions{"": {Full: "1.0.0-b", SHA: "b", Suffix: "b"}}); tree || !asset {
		t.Errorf("a new commit moved %v for a file pattern and %v for a generate asset, want only the latter", tree, asset)
	}
}

// fakeRemote is a remote cache the run negotiates its plan with.
type fakeRemote struct{ cachekey.RemoteCache }

// The review's cases: a key input a changed path does not name still reaches
// the task that folds it.
func TestAChangedTreeComputesTheTasksAKeyInputItDoesNotNameReaches(t *testing.T) {
	t.Run("the extension's identity", func(t *testing.T) {
		p := newPartialFixture(t)
		docs := p.planned[2]
		extension := *docs.Extension
		extension.Version = "2.0.0"
		docs.Extension = &extension
		answers, _ := p.f.sched.unreached(p.offer("test/a_test.go"))
		if got, want := answeredKeys(answers), []string{p.planned[0].Key()}; !slices.Equal(got, want) {
			t.Errorf("with docs' extension moved, the run answered %v, want %v", got, want)
		}
	})

	t.Run("a computed writer ordered before the reader", func(t *testing.T) {
		planned := partialTestPlan()
		lint, docs := planned[0], planned[2]
		lint.Extension.Tasks["lint"] = extensionmodel.TaskDefinition{Declares: &extensionmodel.TaskDeclaration{
			Outputs: map[string]extensionmodel.DeclaredOutput{"gen": dirDeclaration(extensionmodel.OutputRootProject, "gen", true)},
		}}
		docs.JobDef.FilePatterns = []string{"docs/**", "gen/**"}
		p := newPartialFixture(t, planned...)
		if answers, _ := p.f.sched.unreached(p.offer("src/main.go")); !slices.Contains(answeredKeys(answers), docs.Key()) {
			t.Fatalf("unordered, docs was not answered (%v): a writer that may run after it keys moves nothing in any run", answeredKeys(answers))
		}
		docs.SerializeAfter = []string{lint.Key()}
		if answers, _ := p.f.sched.unreached(p.offer("src/main.go")); slices.Contains(answeredKeys(answers), docs.Key()) {
			t.Errorf("docs, which keys after lint writes gen/, was answered: %v", answeredKeys(answers))
		}
	})

	t.Run("a source-bound task of a project a computed task writes in", func(t *testing.T) {
		planned := partialTestPlan()
		lint, docs := planned[0], planned[2]
		// docs is source-bound, in a project of its own the change does not
		// touch; lint, which the change reaches, writes there.
		lint.Extension.Tasks["lint"] = extensionmodel.TaskDefinition{Declares: &extensionmodel.TaskDeclaration{
			Outputs: map[string]extensionmodel.DeclaredOutput{"gen": dirDeclaration(extensionmodel.OutputRootWorkspace, "other/gen", true)},
		}}
		other := *docs.Project
		other.ID, other.Name, other.Path = "/other", "other", "other"
		docs.Project = &other
		bound := *docs.JobDef
		bound.TaskCachePolicy = &extensionmodel.TaskCachePolicy{SourceBound: true}
		docs.JobDef = &bound
		p := newPartialFixture(t, planned...)
		if answers, _ := p.f.sched.unreached(p.offer("src/main.go")); slices.Contains(answeredKeys(answers), docs.Key()) {
			t.Errorf("a source-bound task of a project lint writes in was answered: %v", answeredKeys(answers))
		}
		// A source rewriter writes where it reads, before a lookup it is
		// ordered before; unordered, it may run after the lookup.
		lint.Extension.Tasks["lint"] = extensionmodel.TaskDefinition{Declares: &extensionmodel.TaskDeclaration{}}
		rewriter := *lint.JobDef
		rewriter.Writes = []extensionmodel.ResourceRef{{ID: extensionmodel.ResourceIDSources}}
		lint.JobDef = &rewriter
		if !cachekey.RewritesSourceTree(lint) {
			t.Fatal("lint does not rewrite its sources, so this proves nothing")
		}
		if answers, reason := p.f.sched.unreached(p.offer("src/main.go")); !slices.Contains(answeredKeys(answers), docs.Key()) {
			t.Errorf("a source-bound task an unordered rewriter may write after was not answered: %v (%q)", answeredKeys(answers), reason)
		}
		// The same change, the only difference the serialization edge.
		docs.SerializeAfter = []string{lint.Key()}
		if answers, reason := p.f.sched.unreached(p.offer("src/main.go")); len(answers) != 0 || reason != "the change reaches every task" {
			t.Errorf("a source-bound task a rewriter ordered before it may write was answered: %v (%q)", answeredKeys(answers), reason)
		}
	})

	t.Run("a fact of the tree", func(t *testing.T) {
		p := newPartialFixture(t)
		docs := p.planned[2]
		s := p.f.sched
		project := filepath.Join(s.ws.Root, captureTestProject)
		outside := filepath.Join(s.ws.Root, "elsewhere", "a.txt")
		for _, c := range []struct {
			fact          string
			inside, other bool
		}{
			{"candidateFiles", true, false},
			{"trackedFiles", true, false},
			{"ignoredDirectories", true, false},
			{"repository", false, false},
			{"workspaceCandidateFiles", true, true},
		} {
			def := *docs.JobDef
			def.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{Runtime: []string{c.fact}}}
			job := *docs
			job.JobDef = &def
			if got := s.treeFactReached(&job, []string{filepath.Join(project, "new.txt")}); got != c.inside {
				t.Errorf("%s: a change in the project reached it: %v, want %v", c.fact, got, c.inside)
			}
			if got := s.treeFactReached(&job, []string{outside}); got != c.other {
				t.Errorf("%s: a change outside the project reached it: %v, want %v", c.fact, got, c.other)
			}
		}
		if s.treeFactReached(docs, []string{filepath.Join(project, "new.txt")}) {
			t.Error("a task that folds no fact of the tree was reached")
		}
	})

	t.Run("a directory the watcher does not enter", func(t *testing.T) {
		planned := partialTestPlan()
		planned[2].JobDef.FilePatterns = []string{"docs/**", "vendor/**"}
		p := newPartialFixture(t, planned...)
		lint := p.planned[0]
		project := filepath.Join(p.f.ws.Root, captureTestProject)
		// The store's walk of src/** does not enter src/vendor; docs names
		// vendor/ in a pattern.
		offer := p.offer("test/a_test.go")
		offer.skipped = []string{filepath.Join(project, "src", "vendor"), filepath.Join(project, "vendor")}
		answers, _ := p.f.sched.unreached(offer)
		if got, want := answeredKeys(answers), []string{lint.Key()}; !slices.Equal(got, want) {
			t.Errorf("with src/vendor and vendor unentered, the run answered %v, want %v: docs reads vendor/**", got, want)
		}
	})

	t.Run("a remote cache", func(t *testing.T) {
		p := newPartialFixture(t)
		p.f.sched.remote = fakeRemote{}
		if answers, reason := p.f.sched.unreached(p.offer("test/a_test.go")); answers != nil || !strings.Contains(reason, "remote cache") {
			t.Errorf("a run that negotiates a remote cache answered %v (%q)", answeredKeys(answers), reason)
		}
	})
}

// A source-bound task's binding lists no file under a directory Git ignores
// whole: such a directory the watcher does not enter is not weighed for it.
func TestADirectoryGitIgnoresDoesNotMoveASourceBinding(t *testing.T) {
	planned := partialTestPlan()
	docs := planned[2]
	other := *docs.Project
	other.ID, other.Name, other.Path = "/other", "other", "other"
	docs.Project = &other
	bound := *docs.JobDef
	bound.TaskCachePolicy = &extensionmodel.TaskCachePolicy{SourceBound: true}
	docs.JobDef = &bound
	p := newPartialFixture(t, planned...)
	s := p.f.sched
	ignored := filepath.Join(s.ws.Root, "other", "node_modules")
	kept := filepath.Join(s.ws.Root, "other", "vendor")
	for _, dir := range []string{ignored, filepath.Join(kept, "x")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("f"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.ws.Root, ".gitignore"), []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git := exec.Command("git", "init", "-q", s.ws.Root)
	if out, err := git.CombinedOutput(); err != nil {
		t.Skipf("git init: %v: %s", err, out)
	}
	s.tree = cachekey.RunTreeFacts(s.cache, s.ws.Root)
	// A held run that read nothing of what Git ignores keeps every directory.
	if got := s.unignored([]string{ignored, kept}, p.held); !slices.Equal(got, []string{ignored, kept}) {
		t.Fatalf("unignored with nothing held = %v, want both", got)
	}
	// A directory Git did not ignore when the held run read the tree is kept,
	// though it ignores it now: its binding listed files there.
	p.held.ignored, p.held.ignoredRead = []string{}, true
	if got := s.unignored([]string{ignored, kept}, p.held); !slices.Equal(got, []string{ignored, kept}) {
		t.Fatalf("unignored with none ignored at the held run = %v, want both", got)
	}
	p.held.ignored = []string{"other/node_modules"}
	if got := s.unignored([]string{ignored, kept}, p.held); !slices.Equal(got, []string{kept}) {
		t.Fatalf("unignored = %v, want only %s", got, kept)
	}
	offer := p.offer("test/a_test.go")
	offer.skipped = []string{ignored}
	if answers, _ := s.unreached(offer); !slices.Contains(answeredKeys(answers), docs.Key()) {
		t.Errorf("an ignored directory moved the source-bound docs: answered %v", answeredKeys(answers))
	}
	offer.skipped = []string{kept}
	if answers, _ := s.unreached(offer); slices.Contains(answeredKeys(answers), docs.Key()) {
		t.Errorf("a directory Git lists did not move the source-bound docs: answered %v", answeredKeys(answers))
	}
}

// A plan the engine planned from the held units after a project's
// configuration changed is matched to the held record by key: the tasks of
// the projects whose units it computed again, and any task whose definition
// moved, are keyed; the others are answered, whatever their order and the
// workspace's identity.
func TestAReloadedPlanIsMatchedToTheHeldRecordByKey(t *testing.T) {
	p := newPartialFixture(t)
	lint, test, docs := p.planned[0], p.planned[1], p.planned[2]
	config := filepath.Join(p.f.ws.Root, captureTestProject, wsproto.ConfigFilename)
	writeFileAt(t, config, `{"name":"`+captureTestProject+`"}`)
	reloaded := func(projects ...string) *changedTreeOffer {
		offer := p.offer(wsproto.ConfigFilename)
		offer.reloaded = &ReloadedPlan{Configurations: []string{config}, Projects: projects}
		return offer
	}

	// Without the reloaded plan, the configuration plans the whole run.
	if answers, reason := p.f.sched.unreached(p.offer(wsproto.ConfigFilename)); answers != nil || !strings.Contains(reason, "configuration file") {
		t.Fatalf("a configuration change answered %v (%q), want the tree computed whole", answeredKeys(answers), reason)
	}
	// With it, a configuration no key reads, of a project whose units held,
	// reaches nothing, in any order and whatever the workspace's identity.
	moved := *p.held
	moved.identity = "another workspace"
	offer := reloaded()
	offer.held = &moved
	p.f.sched.planned = []*jobmodel.ScheduledJob{docs, lint, test}
	if answers, reason := p.f.sched.unreached(offer); len(answers) != 3 || reason != "" {
		t.Fatalf("a reordered plan answered %v (%q), want every task", answeredKeys(answers), reason)
	}
	// A project whose units were computed again is reached.
	if answers, reason := p.f.sched.unreached(reloaded(lint.Project.ID)); answers != nil || reason != "the change reaches every task" {
		t.Fatalf("a project planned again answered %v (%q), want none", answeredKeys(answers), reason)
	}
	// A task whose definition moved is keyed, and so is each task whose key
	// folds its key.
	changedLint := *lint
	changedDef := *lint.JobDef
	changedDef.FilePatterns = []string{"src/**", "lib/**"}
	changedLint.JobDef = &changedDef
	p.f.sched.planned = []*jobmodel.ScheduledJob{&changedLint, test, docs}
	if answers, reason := p.f.sched.unreached(reloaded()); !slices.Equal(answeredKeys(answers), []string{docs.Key()}) || reason != "" {
		t.Fatalf("a moved definition answered %v (%q), want %s alone", answeredKeys(answers), reason, docs.Key())
	}
	// A task the record does not hold is keyed.
	extra := declaredJob("build~extra", "extra", &extensionmodel.TaskDeclaration{})
	p.f.sched.planned = []*jobmodel.ScheduledJob{lint, test, docs, extra}
	answers, _ := p.f.sched.unreached(reloaded())
	if _, answered := answers[extra.Key()]; answered || len(answers) != 3 {
		t.Fatalf("a new task answered %v, want the three held ones", answeredKeys(answers))
	}
}
