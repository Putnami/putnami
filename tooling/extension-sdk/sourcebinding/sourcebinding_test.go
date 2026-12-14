package sourcebinding

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	protocaps "go.putnami.dev/protocol/capabilities"
)

func TestHostStatsExecBit(t *testing.T) {
	if HostStatsExecBit != (runtime.GOOS != "windows") {
		t.Fatalf("HostStatsExecBit = %v on %s", HostStatsExecBit, runtime.GOOS)
	}
}

// A host that stats the executable bit reads it from the permission bits, an
// unstaged chmod included. On a host that does not, a tracked file takes it
// from the index and an untracked file is regular.
func TestFileMode(t *testing.T) {
	executable, regular := protocaps.SourceModeExecutable, protocaps.SourceModeRegular
	for _, tc := range []struct {
		perm         os.FileMode
		indexMode    string
		statsExecBit bool
		want         protocaps.SourceFileMode
	}{
		{0o755, "100644", true, executable},
		{0o644, "100755", true, regular},
		{0o744, "", true, executable},
		{0o666, "100755", false, executable},
		{0o755, "100644", false, regular},
		{0o666, "", false, regular},
	} {
		if got := FileMode(tc.perm, tc.indexMode, tc.statsExecBit); got != tc.want {
			t.Errorf("FileMode(%o, %q, %v) = %s, want %s", tc.perm, tc.indexMode, tc.statsExecBit, got, tc.want)
		}
	}
}

func noGit(string, ...string) (string, error) {
	return "", errors.New("git is not called for this path")
}

func writeFile(t *testing.T, path, body string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
}

// A regular file records its project-relative slash path and the digest of its
// working bytes. A Windows checkout, which has no executable bit, records the
// mode the index gives a tracked file, so it matches the record a Linux or
// macOS checkout of the same commit makes from its disk.
func TestRecordOfARegularFileMatchesAcrossHosts(t *testing.T) {
	repo := t.TempDir()
	project := filepath.Join(repo, "project")
	writeFile(t, filepath.Join(project, "bin", "tool.sh"), "#!/bin/sh\n", 0o755)
	want := protocaps.SourceBindingFile{Path: "bin/tool.sh", Mode: protocaps.SourceModeExecutable, Digest: protocaps.SourceDigest([]byte("#!/bin/sh\n"))}
	// A Windows disk cannot hold the executable bit, so the record a host
	// that stats one makes is taken as known there.
	posix := want
	if HostStatsExecBit {
		var exists bool
		var err error
		posix, exists, err = Record(noGit, repo, project, "project/bin/tool.sh", "100755", "", true)
		if err != nil || !exists {
			t.Fatalf("Record on a host with an executable bit: exists %v, %v", exists, err)
		}
		if posix != want {
			t.Fatalf("Record = %+v, want %+v", posix, want)
		}
	}

	// The Windows checkout of the same commit: no executable bit on disk.
	if err := os.Chmod(filepath.Join(project, "bin", "tool.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	windows, exists, err := Record(noGit, repo, project, "project/bin/tool.sh", "100755", "", false)
	if err != nil || !exists || windows != posix {
		t.Fatalf("Record without a host executable bit = %+v (exists %v, %v), want %+v", windows, exists, err, posix)
	}
	untracked, _, err := Record(noGit, repo, project, "project/bin/tool.sh", "", "", false)
	if err != nil || untracked.Mode != protocaps.SourceModeRegular {
		t.Fatalf("an untracked file without a host executable bit = %+v, %v; want regular", untracked, err)
	}
}

func TestRecordSkipsWhatContributesNothingAndRefusesAnEscape(t *testing.T) {
	repo := t.TempDir()
	project := filepath.Join(repo, "project")
	if err := os.MkdirAll(filepath.Join(project, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, repoPath := range []string{"project/deleted.txt", "project/dir"} {
		if _, exists, err := Record(noGit, repo, project, repoPath, "100644", "", true); err != nil || exists {
			t.Errorf("Record(%s) = exists %v, %v; want nothing", repoPath, exists, err)
		}
	}
	if _, _, err := Record(noGit, repo, project, "other/file.txt", "100644", "", true); err == nil {
		t.Error("Record accepted a path outside the project root")
	}
}

func TestRecordOfASymbolicLinkHashesItsTarget(t *testing.T) {
	repo := t.TempDir()
	if err := os.Symlink("target.txt", filepath.Join(repo, "link")); err != nil {
		t.Skipf("this host cannot create a symbolic link: %v", err)
	}
	record, exists, err := Record(noGit, repo, repo, "link", "120000", "", false)
	want := protocaps.SourceBindingFile{Path: "link", Mode: protocaps.SourceModeSymlink, Digest: protocaps.SourceDigest([]byte("target.txt"))}
	if err != nil || !exists || record != want {
		t.Fatalf("Record(link) = %+v (exists %v, %v), want %+v", record, exists, err, want)
	}
}

// A gitlink records the commit its own worktree has checked out, and the
// index's commit when it is not checked out at all.
func TestRecordOfAGitlink(t *testing.T) {
	repo := t.TempDir()
	module := filepath.Join(repo, "module")
	if err := os.Mkdir(module, 0o755); err != nil {
		t.Fatal(err)
	}
	const indexCommit = "ABCDEF0123456"
	gitlink := func(runGit RunGit) (protocaps.SourceBindingFile, error) {
		record, _, err := Record(runGit, repo, repo, "module", string(protocaps.SourceModeGitlink), indexCommit, true)
		return record, err
	}

	record, err := gitlink(noGit)
	if err != nil || record.Digest != "git:abcdef0123456" || record.Mode != protocaps.SourceModeGitlink {
		t.Fatalf("an empty gitlink = %+v, %v; want the index commit", record, err)
	}

	checkedOut := func(_ string, args ...string) (string, error) {
		if args[len(args)-1] == "--show-toplevel" {
			return module + "\n", nil
		}
		return "FEDCBA9876543\n", nil
	}
	if record, err := gitlink(checkedOut); err != nil || record.Digest != "git:fedcba9876543" {
		t.Fatalf("a checked-out gitlink = %+v, %v; want its HEAD", record, err)
	}
	badHead := func(_ string, args ...string) (string, error) {
		if args[len(args)-1] == "--show-toplevel" {
			return module, nil
		}
		return "not-a-commit", nil
	}
	if _, err := gitlink(badHead); err == nil {
		t.Error("a gitlink whose HEAD is not an object name was accepted")
	}
	outer := func(string, ...string) (string, error) { return repo, nil }
	if record, err := gitlink(outer); err != nil || record.Digest != "git:abcdef0123456" {
		t.Fatalf("an empty gitlink inside the outer worktree = %+v, %v; want the index commit", record, err)
	}

	writeFile(t, filepath.Join(module, "stray.txt"), "stray\n", 0o644)
	if _, err := gitlink(noGit); err == nil {
		t.Error("a gitlink with files but no worktree was accepted")
	}
	if _, err := gitlink(outer); err == nil {
		t.Error("a gitlink with files inside the outer worktree was accepted")
	}
	writeFile(t, filepath.Join(repo, "file"), "file\n", 0o644)
	if _, _, err := Record(noGit, repo, repo, "file", string(protocaps.SourceModeGitlink), indexCommit, true); err == nil {
		t.Error("a gitlink that is a file was accepted")
	}
}

// removeBeforeRead makes *read remove its path before it reads it, as a test
// that deletes its scratch files does between Record's stat and its read. It
// swaps a package variable, so a test that calls it must not run in parallel.
func removeBeforeRead[T any](t *testing.T, read *func(string) (T, error)) {
	t.Helper()
	original := *read
	*read = func(path string) (T, error) {
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove %s before the read: %v", path, err)
		}
		return original(path)
	}
	t.Cleanup(func() { *read = original })
}

// A regular file removed after Record stats it and before Record reads it
// contributes nothing, like a file that is already gone at the stat.
func TestRecordOfARegularFileRemovedBeforeTheReadIsAbsent(t *testing.T) {
	repo := t.TempDir()
	project := filepath.Join(repo, "project")
	writeFile(t, filepath.Join(project, ".scratch", "probe.ts"), "export {};\n", 0o644)
	removeBeforeRead(t, &readFile)

	record, exists, err := Record(noGit, repo, project, "project/.scratch/probe.ts", "", "", HostStatsExecBit)
	if err != nil || exists {
		t.Fatalf("Record = %+v, exists %v, %v; want an absent path and no error", record, exists, err)
	}
}

// A symbolic link removed after Record stats it and before Record reads its
// target contributes nothing either.
func TestRecordOfASymlinkRemovedBeforeTheReadIsAbsent(t *testing.T) {
	repo := t.TempDir()
	project := filepath.Join(repo, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(project, "link")); err != nil {
		t.Skipf("this host cannot create a symbolic link: %v", err)
	}
	removeBeforeRead(t, &readlink)

	record, exists, err := Record(noGit, repo, project, "project/link", "", "", HostStatsExecBit)
	if err != nil || exists {
		t.Fatalf("Record = %+v, exists %v, %v; want an absent path and no error", record, exists, err)
	}
}

// A DigestFile that answers a regular file's digest gives the record a read
// gives, and an error it returns is the read's.
func TestRecordThroughADigestFileIsTheRecordOfARead(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read, ok, err := Record(nil, root, root, "main.go", "100644", "", HostStatsExecBit)
	if err != nil || !ok {
		t.Fatalf("Record: %v, %v", ok, err)
	}
	var asked []string
	answered, ok, err := RecordThrough(func(absPath string, readFile func() ([]byte, error)) ([]byte, error) {
		asked = append(asked, absPath)
		return readFile()
	}, nil, root, root, "main.go", "100644", "", HostStatsExecBit)
	if err != nil || !ok {
		t.Fatalf("RecordThrough: %v, %v", ok, err)
	}
	if answered != read {
		t.Fatalf("RecordThrough = %+v, want %+v", answered, read)
	}
	if len(asked) != 1 || asked[0] != filepath.Join(root, "main.go") {
		t.Fatalf("the digest was asked for %v", asked)
	}

	_, ok, err = RecordThrough(func(string, func() ([]byte, error)) ([]byte, error) {
		return nil, os.ErrNotExist
	}, nil, root, root, "main.go", "100644", "", HostStatsExecBit)
	if err != nil || ok {
		t.Fatalf("a file removed before its digest: ok %v, err %v; want absent", ok, err)
	}
	_, _, err = RecordThrough(func(string, func() ([]byte, error)) ([]byte, error) {
		return []byte("short"), nil
	}, nil, root, root, "main.go", "100644", "", HostStatsExecBit)
	if err == nil {
		t.Fatal("a digest that is not a SHA-256 was accepted")
	}
}

// Project hashes the records of the paths under the project, counts a path
// both tracked and untracked once, leaves out a deleted file and every path
// outside the project, and is the binding the protocol computes over them.
func TestProjectBindsThePathsUnderTheProjectOnce(t *testing.T) {
	repo := t.TempDir()
	project := filepath.Join(repo, "project")
	writeFile(t, filepath.Join(project, "a.txt"), "a\n", 0o644)
	writeFile(t, filepath.Join(project, "new.txt"), "new\n", 0o644)
	writeFile(t, filepath.Join(repo, "project-other", "b.txt"), "b\n", 0o644)
	writeFile(t, filepath.Join(repo, "outside.txt"), "outside\n", 0o644)
	tracked := []IndexEntry{
		{Mode: "100644", Stage: "0", Path: "project/a.txt"},
		{Mode: "100644", Stage: "0", Path: "project/deleted.txt"},
		{Mode: "100644", Stage: "0", Path: "project-other/b.txt"},
		{Mode: "100644", Stage: "2", Path: "outside.txt"},
	}
	untracked := []string{"project/new.txt", "project/a.txt", "outside.txt"}
	got, err := Project(nil, noGit, repo, project, tracked, untracked, true)
	if err != nil {
		t.Fatal(err)
	}
	want, err := protocaps.ComputeSourceBinding([]protocaps.SourceBindingFile{
		{Path: "a.txt", Mode: protocaps.SourceModeRegular, Digest: protocaps.SourceDigest([]byte("a\n"))},
		{Path: "new.txt", Mode: protocaps.SourceModeRegular, Digest: protocaps.SourceDigest([]byte("new\n"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("Project = %s, want %s", got, want)
	}
	whole, err := Project(nil, noGit, repo, repo, tracked[:3], nil, true)
	if err != nil || whole == got {
		t.Fatalf("Project of the repository root = %s, %v; want the binding of every tracked path", whole, err)
	}
}

// Project refuses an unmerged entry under the project and a project root
// outside the repository or missing from it.
func TestProjectRefusesAnUnmergedEntryAndAnUnusableRoot(t *testing.T) {
	repo := t.TempDir()
	project := filepath.Join(repo, "project")
	writeFile(t, filepath.Join(project, "a.txt"), "a\n", 0o644)
	if _, err := Project(nil, noGit, repo, project, []IndexEntry{{Mode: "100644", Stage: "1", Path: "project/a.txt"}}, nil, true); err == nil {
		t.Fatal("Project accepted an unmerged index entry")
	}
	if _, err := Project(nil, noGit, project, repo, nil, nil, true); err == nil {
		t.Fatal("Project accepted a project root outside the repository")
	}
	if _, err := Project(nil, noGit, repo, filepath.Join(repo, "missing"), nil, nil, true); err == nil {
		t.Fatal("Project accepted a missing project root")
	}
	root, rel, err := Roots(repo, project)
	if err != nil || root != project || rel != "project" {
		t.Fatalf("Roots = %q, %q, %v; want %q, project", root, rel, err, project)
	}
}
