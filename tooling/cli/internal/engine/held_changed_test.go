package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	internalworkspace "go.putnami.dev/tooling/cli/internal/workspace"
)

// TestAChangedTreeReachesTheHeldPhasesOnlyThroughWhatTheyRead pins the rule
// a held run's phases 1 to 3 are weighed with on a changed tree: a changed
// leaf file reaches none of them; a probe input makes the probe answer
// again; a configuration file, a contract document, an extension's source,
// one reached through a directory link included, a directory, a removed path, a
// path an activation answer read, another commit and a selection that reads
// the change each make the run load and plan again.
func TestAChangedTreeReachesTheHeldPhasesOnlyThroughWhatTheyRead(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) string {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	leaf := write("apps/a/src/main.go", "package main\n")
	paths := map[string]string{
		"a configuration file changed":     write("apps/a/putnami.json", "{}"),
		"Git's ignore file":                write("apps/a/.gitignore", "dist\n"),
		"a contract document changed":      write("apps/a/schema/openapi.json", "{}"),
		"a source of an extension changed": write("tools/ext/main.go", "package main\n"),
		"a linked extension's source":      write("tools/linked-src/main.go", "package main\n"),
	}
	probed := map[string]string{
		"a metadata input of the probe":        write("apps/a/package.json", "{}"),
		"a metadata input of the probe (glob)": write("apps/a/conf/app.yaml", "a: 1\n"),
	}
	// An extension reached through a directory link is read where it leads.
	linked := filepath.Join(root, "tools", "linked")
	if err := os.Symlink(filepath.Join(root, "tools", "linked-src"), linked); err != nil {
		t.Fatal(err)
	}
	reads, reason := collectPlanningReads(&plannedRun{discovered: &extension.DiscoveryResult{Extensions: []*extensionmodel.ExtensionDescription{
		{Name: "ext", Path: filepath.Join(root, "tools", "ext")}, {Name: "linked", Path: linked},
	}}}, &internalworkspace.Snapshot{Providers: []internalworkspace.SnapshotProvider{{
		Inputs: []internalworkspace.SnapshotInput{{Path: "apps/a/package.json"}, {Path: "apps/a/conf/*.yaml", Kind: "glob"}},
	}}}, internalworkspace.CollectActivationReads()())
	if reads == nil {
		t.Fatalf("collectPlanningReads: %s", reason)
	}

	held := &heldRun{root: root, complete: true, snapshot: &git.VersionInfo{SHA: "abc", Branch: "main"}, reads: reads}
	asked := &heldRun{root: root, snapshot: &git.VersionInfo{SHA: "abc", Branch: "main", IsDirty: true, Suffix: "x-abc-1234567"}}

	if reason, probe, _ := held.answersChanged(asked, []string{leaf}); reason != "" || probe != "" {
		t.Errorf("a changed leaf file: %q, %q, want the held phases taken", reason, probe)
	}
	// A removed path may have been a link to a directory a project's
	// includes name.
	if reason, _, _ := held.answersChanged(asked, []string{filepath.Join(root, "apps", "a", "gone.go")}); !strings.Contains(reason, "no regular file") {
		t.Errorf("a removed path: %q, want the run to plan again", reason)
	}
	for want, path := range paths {
		reason, _, _ := held.answersChanged(asked, []string{leaf, path})
		if !strings.Contains(reason, path) {
			t.Errorf("%s: %q, want the run to plan again for %s", want, reason, path)
		}
	}
	// With the units of its plan held, a changed project configuration is
	// read again, and planned from them, on its own.
	withUnits := *held
	withUnits.units = &planner.Units{}
	config := paths["a configuration file changed"]
	if reason, _, configs := withUnits.answersChanged(asked, []string{leaf, config}); reason != "" || !slices.Equal(configs, []string{config}) {
		t.Errorf("a changed project configuration with units held: %q, %v, want it read again", reason, configs)
	}
	if reason, _, _ := withUnits.answersChanged(asked, []string{config, paths["Git's ignore file"]}); !strings.Contains(reason, ".gitignore") {
		t.Errorf("a changed project configuration beside Git's ignore file: %q, want the run to plan again", reason)
	}
	for want, path := range probed {
		if reason, probe, _ := held.answersChanged(asked, []string{leaf, path}); reason != "" || probe != path {
			t.Errorf("%s: %q, %q, want the probe to answer again for %s", want, reason, probe, path)
		}
	}
	if reason, _, _ := held.answersChanged(asked, []string{filepath.Join(root, "apps", "a")}); !strings.Contains(reason, "no regular file") {
		t.Errorf("a changed directory: %q, want the run to plan again", reason)
	}
	if reason, _, _ := held.answersChanged(asked, []string{filepath.Join(filepath.Dir(root), "elsewhere.txt")}); !strings.Contains(reason, "outside") {
		t.Errorf("a path outside the workspace: %q, want the run to plan again", reason)
	}

	// An activation answer read without a witness leaves nothing to weigh a
	// changed tree with: the hold says why.
	stop := internalworkspace.CollectActivationReads()
	internalworkspace.NoteUnwitnessedActivation()
	if reads, reason := collectPlanningReads(&plannedRun{}, &internalworkspace.Snapshot{}, stop()); reads != nil || reason == "" {
		t.Errorf("an unwitnessed activation answer: %v, %q, want no reads and a reason", reads, reason)
	}
	if reads, reason := collectPlanningReads(&plannedRun{}, nil, internalworkspace.CollectActivationReads()()); reads != nil || reason == "" {
		t.Errorf("no probe snapshot: %v, %q, want no reads and a reason", reads, reason)
	}
	moved := *asked
	moved.snapshot = &git.VersionInfo{SHA: "def", Branch: "main"}
	if reason, _, _ := held.answersChanged(&moved, []string{leaf}); !strings.Contains(reason, "another commit") {
		t.Errorf("another commit: %q, want the run to plan again", reason)
	}
	impacted := *held
	impacted.resolved.Impacted = true
	if reason, _, _ := impacted.answersChanged(asked, []string{leaf}); !strings.Contains(reason, "selection") {
		t.Errorf("an impacted selection: %q, want the run to plan again", reason)
	}
	unread := *held
	unread.reads, unread.unreadable = nil, "a step activation answer read the tree without a witness"
	if reason, _, _ := unread.answersChanged(asked, []string{leaf}); reason != unread.unreadable {
		t.Errorf("a hold whose reads are unknown: %q, want %q", reason, unread.unreadable)
	}
}

// TestTheProbeAnsweredAgainTakesTheHeldPhasesOnlyWhenItAnswersTheSame pins
// reprobed: the probe of the held workspace, answered again, takes the held
// phases when the workspace identity, its projects with their metadata
// digests and each provider's answer are the held ones, and makes the run
// load and plan otherwise.
func TestTheProbeAnsweredAgainTakesTheHeldPhasesOnlyWhenItAnswersTheSame(t *testing.T) {
	ws := probeTestWorkspace(t)
	outcome, err := internalworkspace.Synchronize(internalworkspace.SyncRequest{Workspace: ws})
	if err != nil || outcome == nil || outcome.Snapshot == nil {
		t.Fatalf("synchronize: %v, %+v", err, outcome)
	}
	before := *outcome.Snapshot
	held := &heldRun{run: &plannedRun{ws: ws, discovered: &extension.DiscoveryResult{}}, reads: &planningReads{metadata: &before}}
	req := &Request{}
	if reason := New().reprobed(context.Background(), req, held, "apps/web/package.json"); reason != "" {
		t.Errorf("the probe answered the same: %q, want the held phases taken", reason)
	}
	moved := before
	moved.Projects = append([]internalworkspace.SnapshotProject(nil), before.Projects...)
	if len(moved.Projects) == 0 {
		t.Fatal("the probe resolved no project")
	}
	moved.Projects[0].MetadataDigest = "sha256:another"
	held.reads.metadata = &moved
	if reason := New().reprobed(context.Background(), req, held, "apps/web/package.json"); !strings.Contains(reason, "answered differently") {
		t.Errorf("a project's metadata moved: %q, want the run to plan again", reason)
	}
	other := before
	other.Providers = []internalworkspace.SnapshotProvider{{Extension: "@test/provider", Digest: "sha256:held"}}
	held.reads.metadata = &other
	if reason := New().reprobed(context.Background(), req, held, "apps/web/package.json"); !strings.Contains(reason, "answered differently") {
		t.Errorf("a provider's answer moved: %q, want the run to plan again", reason)
	}
}

// TestThePlanFingerprintFollowsWhatAKeyOrAnExecutionReads pins
// planFingerprint: the same plan gives the same fingerprint, and another
// dependency, another runtime digest or another project gives another.
func TestThePlanFingerprintFollowsWhatAKeyOrAnExecutionReads(t *testing.T) {
	ws := probeTestWorkspace(t)
	if len(ws.Projects) == 0 {
		t.Fatal("the workspace has no project")
	}
	ext := &extensionmodel.ExtensionDescription{Name: "@test/ext", Version: "1.0.0", RuntimeDigest: "sha256:a"}
	plan := func() []*jobmodel.ScheduledJob {
		return []*jobmodel.ScheduledJob{
			{Project: ws.Projects[0], Extension: ext, JobDef: &extensionmodel.JobDefinition{Name: "build"}},
			{Project: ws.Projects[0], Extension: ext, JobDef: &extensionmodel.JobDefinition{Name: "test"}, DependsOn: []string{"x"}},
		}
	}
	base := planFingerprint(&plannedRun{ws: ws, planned: plan()})
	if again := planFingerprint(&plannedRun{ws: ws, planned: plan()}); again != base {
		t.Error("the same plan gave another fingerprint")
	}
	deps := plan()
	deps[1].DependsOn = []string{"y"}
	if planFingerprint(&plannedRun{ws: ws, planned: deps}) == base {
		t.Error("another dependency gave the same fingerprint")
	}
	ext.RuntimeDigest = "sha256:b"
	if planFingerprint(&plannedRun{ws: ws, planned: plan()}) == base {
		t.Error("another runtime digest gave the same fingerprint")
	}
}

// An extension reached through a directory link, in a worktree whose path
// runs through another link, as /var does on macOS, is read where the link
// leads, under both spellings of that place: the resolved one and the one the
// worktree's path gives it, which the worker names when it changes.
func TestALinkedExtensionIsReadWhereItLeadsAsTheWorktreeSpellsIt(t *testing.T) {
	physical := filepath.Join(t.TempDir(), "physical")
	if err := os.MkdirAll(filepath.Join(physical, "tools", "linked-src"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(physical, root); err != nil {
		t.Skipf("symbolic link: %v", err)
	}
	link := filepath.Join(root, "tools", "linked")
	if err := os.Symlink("linked-src", link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(physical, "tools", "linked-src"))
	if err != nil {
		t.Fatal(err)
	}
	got := linkTargets(link)
	want := []string{resolved, filepath.Join(root, "tools", "linked-src")}
	if !slices.Equal(got, want) {
		t.Errorf("linkTargets(%s) = %q, want %q", link, got, want)
	}
	if got := linkTargets(filepath.Join(root, "tools", "gone")); got != nil {
		t.Errorf("linkTargets of a missing path = %q, want none", got)
	}
}
