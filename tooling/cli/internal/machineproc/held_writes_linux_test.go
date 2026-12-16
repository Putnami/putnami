package machineproc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

// TestOnlyTheStampsARunSeededAreItsOwnWrites pins what keep weighs apart: a
// stamp that still holds the bytes the run wrote, its temporary file once
// gone, and the directory that holds it. A stamp rewritten since, a
// temporary file that stands, and any other path stay changes.
func TestOnlyTheStampsARunSeededAreItsOwnWrites(t *testing.T) {
	root := t.TempDir()
	gen := filepath.Join(root, "apps", "a", ".gen")
	if err := os.MkdirAll(gen, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := filepath.Join(gen, "version.json")
	if err := os.WriteFile(stamp, []byte(`{"name":"a"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(gen, ".version.json-123.tmp")
	standing := filepath.Join(gen, ".version.json-456.tmp")
	if err := os.WriteFile(standing, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "apps", "a", "src.txt")
	journal := Journal{Changed: []string{gen, gone, standing, stamp, source}}

	seeded := map[string]string{stamp: fileDigest(stamp)}
	if got := withoutSeeded(journal, seeded).Changed; !slices.Equal(got, []string{standing, source}) {
		t.Errorf("the run's own writes: %v left, want the standing temporary file and the source", got)
	}
	if got := withoutSeeded(journal, nil).Changed; !slices.Equal(got, journal.Changed) {
		t.Errorf("no seeded stamp: %v left, want every change", got)
	}
	if err := os.WriteFile(stamp, []byte(`{"name":"b"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := withoutSeeded(journal, seeded).Changed; !slices.Equal(got, journal.Changed) {
		t.Errorf("a stamp rewritten since: %v left, want every change", got)
	}
}

// TestOnlyTheToolchainStoreMovingIsTolerated pins onlyStoreMoved: every moved
// witness is a directory that holds toolchains, and one moved.
func TestOnlyTheToolchainStoreMovingIsTolerated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	toolchains := filepath.Join(home, ".putnami", "toolchains")
	artifacts := filepath.Join(home, ".putnami", "artifacts", "sha256")
	held := map[string]string{toolchains: "1", filepath.Join(toolchains, "go"): "1", artifacts: "1", "git index entries": "x"}
	moved := func(edit func(map[string]string)) map[string]string {
		now := map[string]string{}
		for k, v := range held {
			now[k] = v
		}
		edit(now)
		return now
	}
	for _, tc := range []struct {
		name string
		now  map[string]string
		want bool
	}{
		{"nothing moved", moved(func(map[string]string) {}), false},
		{"the toolchains moved", moved(func(m map[string]string) { m[toolchains] = "2" }), true},
		{"the artifact store moved", moved(func(m map[string]string) { m[artifacts] = "2" }), false},
		{"Git moved with the toolchains", moved(func(m map[string]string) { m[toolchains], m["git index entries"] = "2", "y" }), false},
		{"a witness appeared", moved(func(m map[string]string) { m[toolchains], m["other"] = "2", "1" }), false},
		{"a toolchain's identity directory appeared", moved(func(m map[string]string) { m[filepath.Join(toolchains, "bun")] = "1" }), true},
		{"a release of a toolchain moved its identity's directory", moved(func(m map[string]string) { m[filepath.Join(toolchains, "go")] = "2" }), true},
		{"a directory in the artifact store appeared", moved(func(m map[string]string) { m[filepath.Join(artifacts, "x")] = "1" }), false},
	} {
		if got := onlyStoreMoved(held, tc.now); got != tc.want {
			t.Errorf("%s: onlyStoreMoved = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestAsideKeepsTheRunsMemory pins Aside: what runs aside takes no position
// among the held run's, and the run's memory is the same once it returned. A
// stamp a later plan seeded marks the run's seeded stamps late.
func TestAsideKeepsTheRunsMemory(t *testing.T) {
	root := t.TempDir()
	memory.Lock()
	saved := memory.run
	memory.run = runMemory{armed: true, root: root, taken: 1}
	memory.Unlock()
	t.Cleanup(func() {
		memory.Lock()
		memory.run = saved
		memory.Unlock()
	})

	Aside(func() {
		RunMemory{}.Keep(root, "record", false)
		RunMemory{}.SeededStamps(root, map[string]string{"a": "1"})
	})
	memory.Lock()
	r := memory.run
	memory.Unlock()
	if !r.armed || r.taken != 1 || r.computed != 0 || len(r.plans) != 0 || r.seeded != nil {
		t.Fatalf("after Aside: %+v, want the run's memory as it was", r)
	}

	RunMemory{}.SeededStamps(root, map[string]string{"a": "1"})
	memory.Lock()
	memory.run.taken = 2
	memory.Unlock()
	RunMemory{}.SeededStamps(root, map[string]string{"b": "1"})
	memory.Lock()
	r = memory.run
	memory.Unlock()
	if r.seeded["a"] != "1" || r.seeded["b"] != "" || !r.seededLate {
		t.Errorf("seeded %v, late %v: want the first plan's stamp and a later plan's marked late", r.seeded, r.seededLate)
	}
}

// TestEveryRunButASettlingRunDropsTheHeldRun pins the first of the two rules
// the engine relies on when it resolves moved toolchains again on the held
// run's extensions (engine.resolveMovedToolchains): every run that is not a
// settling run replaces or drops the held run, kept or not, while a settling
// run leaves it in place. The second, that a settling run is never offered a
// changed tree, is beforeRun's.
func TestEveryRunButASettlingRunDropsTheHeldRun(t *testing.T) {
	root := t.TempDir()
	memory.Lock()
	savedHeld := memory.held
	memory.held = map[string]*heldRun{root: {request: "r"}}
	memory.Unlock()
	t.Cleanup(func() {
		memory.Lock()
		memory.held = savedHeld
		memory.Unlock()
	})
	held := func() bool {
		memory.Lock()
		defer memory.Unlock()
		return memory.held[root] != nil
	}

	if kept, _ := keep(&memoryCheck{root: root}, 1, nil, nil, nil, true, nil); kept == "kept" || !held() {
		t.Fatalf("a settling run that failed: %q, held %v, want the held run left in place", kept, held())
	}
	if kept, _ := keep(&memoryCheck{root: root}, 1, nil, nil, nil, false, nil); kept == "kept" || held() {
		t.Fatalf("a run that failed: %q, held %v, want the held run dropped", kept, held())
	}
}

// TestASettlingRunThatHoldsItsEngineRunsWholeIsNotSettledAgain pins when a
// settling run kept with its engine runs computed is settled once more: only
// when it does not hold its plans and engine runs whole. One that holds them
// leaves the next run of the user's nothing to compute. A run of the user's
// held past the stamps it rewrote without them whole is settled.
func TestASettlingRunThatHoldsItsEngineRunsWholeIsNotSettledAgain(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "single-engine",
		"a-settling-run-that-holds-its-plans-and-engine-runs-whole-is-not-settled-again")
	check := &memoryCheck{}
	kept := MemoryDecision{Kept: "kept"}
	for _, tc := range []struct {
		name string
		run  runMemory
		want bool
	}{
		{"a settling run that does not hold its engine runs whole", runMemory{settling: true}, true},
		{"a settling run that holds its plans and engine runs whole", runMemory{settling: true, heldWhole: true}, false},
		{"a run held whole", runMemory{heldWhole: true}, false},
		{"a run held past its stamps without its engine runs", runMemory{settleHeld: true}, true},
	} {
		run := tc.run
		run.jobCommand, run.shaped = true, 1
		if got := settles(check, kept, 0, run); got != tc.want {
			t.Errorf("%s: settles = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestALinkedToolchainDirectoryIsWitnessedThroughItsLink pins storeWitness
// and storeDirectories for an identity's directory that is a symbolic link:
// an install into the link's target moves the witness, which the link's own
// stat does not, and a link that leads nowhere is witnessed without failing.
func TestALinkedToolchainDirectoryIsWitnessedThroughItsLink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PUTNAMI_HOME", "")
	toolchains := filepath.Join(home, ".putnami", "toolchains")
	target := filepath.Join(t.TempDir(), "go")
	for _, dir := range []string{toolchains, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(toolchains, "go")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(storeDirectories(), link) {
		t.Fatalf("storeDirectories = %v, want the linked identity directory %s", storeDirectories(), link)
	}
	root := t.TempDir()
	before, outside := storeWitness(link), outsideWitness(root)[link]
	time.Sleep(10 * time.Millisecond)
	if err := os.Mkdir(filepath.Join(target, "go-1.26.9"), 0o755); err != nil {
		t.Fatal(err)
	}
	if after := storeWitness(link); after == before {
		t.Errorf("an install into the link's target left the witness %q as it was", after)
	}
	if after := outsideWitness(root)[link]; outside == "" || after == outside {
		t.Errorf("the decision's witness of the linked directory: %q before, %q after, want it taken and moved", outside, after)
	}

	// An install that restores the target's modification time, as an archive
	// extraction or a copy that keeps times does, still moves it.
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	before = storeWitness(link)
	time.Sleep(10 * time.Millisecond)
	if err := os.Mkdir(filepath.Join(target, "go-1.27.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(target, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if after := storeWitness(link); after == before {
		t.Errorf("an install into the link's target that restored its time left the witness %q as it was", after)
	}

	dangling := filepath.Join(toolchains, "gone")
	if err := os.Symlink(filepath.Join(t.TempDir(), "absent"), dangling); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(storeDirectories(), dangling) || !strings.HasSuffix(storeWitness(dangling), "-> dangling") {
		t.Errorf("a dangling link: directories %v, witness %q, want it listed and witnessed as dangling", storeDirectories(), storeWitness(dangling))
	}
}
