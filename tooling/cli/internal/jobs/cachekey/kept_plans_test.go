package cachekey

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// Each plan is kept in a file of its own, which a run of the plan replaces;
// the directory keeps the plans written last, and a plan another executable
// wrote is not read.
func TestTheKeptPlansAreTheLatestOnes(t *testing.T) {
	root := t.TempDir()
	tree := fileindex.Tree{Clock: 1, Files: map[string]fileindex.Stat{"a": {Size: 1}}}
	kept := func(key string) keptPlan {
		return keptPlan{Identity: "id", Tree: tree, Keys: map[string]KeptKey{"job": {Context: "c", Key: key}}}
	}
	for _, key := range []string{"k1", "k2"} {
		if err := writeKeptPlan(root, "p1", kept(key)); err != nil {
			t.Fatal(err)
		}
	}
	if plan, ok := readKeptPlan(root, "p1", "id"); !ok || plan.Keys["job"].Key != "k2" || plan.Tree.Files["a"].Size != 1 {
		t.Errorf("the kept plan is %+v, %v: want the one written last, with its snapshot", plan, ok)
	}
	if _, ok := readKeptPlan(root, "p1", "another"); ok {
		t.Error("a kept plan was read under another executable's identity")
	}
	if _, ok := readKeptPlan(root, "p2", "id"); ok {
		t.Error("a plan no run kept was read")
	}
	dir := filepath.Join(root, ".putnami", KeptKeysDir)
	if err := os.WriteFile(filepath.Join(dir, "damaged"), []byte("not gob"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := readKeptPlan(root, "damaged", "id"); ok {
		t.Error("a damaged kept plan was read")
	}
	if err := os.Remove(filepath.Join(dir, "damaged")); err != nil {
		t.Fatal(err)
	}
	for i := range keptPlans + 2 {
		plan := string(rune('a' + i))
		if err := writeKeptPlan(root, plan, kept("k")); err != nil {
			t.Fatal(err)
		}
		// Each plan is dated a tick after the one before it, and before p1.
		at := time.Unix(1_000_000+int64(i), 0)
		if err := os.Chtimes(filepath.Join(dir, plan), at, at); err != nil {
			t.Fatal(err)
		}
	}
	leftover := filepath.Join(dir, ".tmp-stopped")
	if err := os.WriteFile(leftover, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(leftover, old, old); err != nil {
		t.Fatal(err)
	}
	pruneKeptPlans(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"d", "e", "f", "g", "h", "i", "j", "p1"}; !slices.Equal(names, want) {
		t.Errorf("the kept plans are %v, want the %d written last, %v", names, keptPlans, want)
	}
}

// A run opens what the run before kept for the same plan, with the paths
// that moved since that run took its snapshot, and keeps what it computed
// for the next one; another plan opens nothing.
func TestAKeptRunOpensWhatTheRunBeforeKept(t *testing.T) {
	if fileindex.ExecutableIdentity() == "" {
		t.Skip("this test binary has no identity to keep plans under")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := func(name string, deps ...string) *jobmodel.ScheduledJob {
		return &jobmodel.ScheduledJob{
			Project:   &workspacemodel.Project{ID: "/app", Name: "app", Path: "app"},
			JobDef:    &extensionmodel.JobDefinition{Name: name},
			DependsOn: deps,
		}
	}
	planned := []*jobmodel.ScheduledJob{job("build~build")}
	first := OpenKeptRun(root, planned)
	if first == nil || first.Held != nil {
		t.Fatalf("the first run opened %+v, want a snapshot and nothing kept", first)
	}
	if err := first.Keep(map[string]KeptKey{"job": {Context: "c", Key: "k"}}, nil); err != nil {
		t.Fatal(err)
	}
	second := OpenKeptRun(root, planned)
	if second == nil || second.Held["job"].Key != "k" || !slices.Contains(second.Changed, filepath.Join(root, "a.txt")) {
		t.Errorf("the second run opened %+v, want the kept key and a.txt, taken within the margin, as changed", second)
	}
	other := OpenKeptRun(root, append(planned, job("test~test", "/app:build~build")))
	if other == nil || other.Held != nil {
		t.Errorf("another plan opened %+v, want nothing kept", other)
	}
	if OpenKeptRun("", planned) != nil {
		t.Error("a run with no worktree opened a kept run")
	}
}
