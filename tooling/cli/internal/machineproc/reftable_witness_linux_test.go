//go:build linux

package machineproc

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAReftableUpdateMovesTheOutsideWitness: a reftable repository records a
// commit by rewriting reftable/tables.list, while HEAD and refs/ stay as they
// are. The witness of what the worktree's journal does not see moves with the
// list, so a held run that read the change history is not answered after a
// commit. The layout is a fake one: a Git that writes reftable is not needed
// to rewrite the list as it does, by renaming a new file into place.
func TestAReftableUpdateMovesTheOutsideWitness(t *testing.T) {
	ws := t.TempDir()
	linkGit(t, ws, "init", "-q")
	write(t, filepath.Join(ws, "f.txt"), "one\n")
	linkGit(t, ws, "add", "-A")
	linkGit(t, ws, "commit", "-q", "-m", "f")
	tables := filepath.Join(ws, ".git", "reftable")
	mkdirAll(t, tables)
	write(t, filepath.Join(tables, "tables.list"), "0x000000000001-0x000000000001-aaaaaaaa.ref\n")
	forgetLayout(t, ws)
	held := outsideWitness(ws)
	if moved := movedWitness(held, outsideWitness(ws)); moved != "" {
		t.Fatalf("nothing changed, and %q moved", moved)
	}
	next := filepath.Join(tables, "tables.list.lock")
	write(t, next, "0x000000000001-0x000000000002-bbbbbbbb.ref\n")
	if err := os.Rename(next, filepath.Join(tables, "tables.list")); err != nil {
		t.Fatal(err)
	}
	if moved := movedWitness(held, outsideWitness(ws)); moved == "" {
		t.Error("a rewritten reftable list moved no witness")
	}
}
