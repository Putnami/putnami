package machineproc

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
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
	held := map[string]string{toolchains: "1", artifacts: "1", "git index entries": "x"}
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
