package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// TestASnapshotReadsItsRecordedInputsAndTheFilesItsGlobsMatch pins
// Snapshot.ReadsPath: a workspace, project or provider input file, a file a
// provider's glob matches, created or not, and a provider's install input
// are read; any other path is not.
func TestASnapshotReadsItsRecordedInputsAndTheFilesItsGlobsMatch(t *testing.T) {
	s := &Snapshot{
		Inputs:   []SnapshotInput{{Path: "putnami.workspace.json"}},
		Projects: []SnapshotProject{{Inputs: []SnapshotInput{{Path: "apps/a/putnami.json"}}}},
		Providers: []SnapshotProvider{{
			Inputs:        []SnapshotInput{{Path: "apps/a/go.mod"}, {Path: "apps/**/*.csproj", Kind: inputKindGlob}},
			InstallInputs: []string{"bun.lock"},
		}},
	}
	for rel, want := range map[string]bool{
		"putnami.workspace.json": true, "apps/a/putnami.json": true, "apps/a/go.mod": true,
		"apps/b/c/new.csproj": true, "bun.lock": true, "./apps/a/go.mod": true,
		"apps/a/main.go": false, "apps/a/go.sum": false, "apps/b/c/new.cs": false,
	} {
		if got := s.ReadsPath(rel); got != want {
			t.Errorf("ReadsPath(%s) = %v, want %v", rel, got, want)
		}
	}
	if (*Snapshot)(nil).ReadsPath("putnami.workspace.json") {
		t.Error("a nil snapshot reads a path")
	}
}

// TestAnActivationAnswerIsReachedByWhatItReadAndAMovedListing pins
// ActivationReads.Reached: a file an answer read is reached by its change; an
// entry created in a directory an answer listed is, once the directory's stat
// moved; a file written in place in that directory, which moves no listing,
// is not, nor is any other path.
func TestAnActivationAnswerIsReachedByWhatItReadAndAMovedListing(t *testing.T) {
	root := t.TempDir()
	listed := filepath.Join(root, "listed")
	if err := os.MkdirAll(listed, 0o755); err != nil {
		t.Fatal(err)
	}
	read := filepath.Join(root, "read.txt")
	inPlace := filepath.Join(listed, "kept.txt")
	for _, path := range []string{read, inPlace} {
		if err := os.WriteFile(path, []byte("a"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dirStat, ok := fileindex.LstatAny(listed)
	if !ok {
		t.Skip("the file index takes no stat on this platform")
	}
	fileStat, _ := fileindex.LstatAny(read)
	r := &ActivationReads{paths: map[string]fileindex.Stat{listed: dirStat, read: fileStat}}

	other := filepath.Join(root, "other.txt")
	if err := os.WriteFile(inPlace, []byte("written in place"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r.Reached([]string{other, inPlace}); got != "" {
		t.Errorf("a file written in place in a listed directory, and another path: reached %q, want none", got)
	}
	if got := r.Reached([]string{read}); got != read {
		t.Errorf("a file an answer read: reached %q, want %s", got, read)
	}
	created := filepath.Join(listed, "new.txt")
	if err := os.WriteFile(created, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if now, _ := fileindex.LstatAny(listed); now == dirStat {
		t.Skip("the directory's stat did not move within the clock's resolution")
	}
	if got := r.Reached([]string{created}); got != created {
		t.Errorf("an entry created in a listed directory: reached %q, want %s", got, created)
	}
	if !(*ActivationReads)(nil).Unwitnessed() || (*ActivationReads)(nil).Reached(nil) == "" {
		t.Error("a missing collection is weighed as witnessed")
	}
}

// TestAnActivationAnswerThatReadNothingIsWitnessed pins that a gate answered
// without reading the tree, such as one a project's type answers, leaves the
// collection witnessed, and one a probe could not vouch for does not.
func TestAnActivationAnswerThatReadNothingIsWitnessed(t *testing.T) {
	root := t.TempDir()
	stop := CollectActivationReads()
	RecordActivation(root, "type-gate", true, NewActivationProbe(root))
	if reads := stop(); reads.Unwitnessed() {
		t.Error("an answer that read nothing left the collection unwitnessed")
	}
	stop = CollectActivationReads()
	probe := NewActivationProbe(root)
	probe.Untrusted()
	RecordActivation(root, "untrusted-gate", true, probe)
	if reads := stop(); !reads.Unwitnessed() {
		t.Error("an answer its probe could not vouch for left the collection witnessed")
	}
}
