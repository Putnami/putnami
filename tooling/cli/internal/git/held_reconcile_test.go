package git

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// TestNamesARunAddsThatGitIgnoresKeepTheWorkTreeAnswers holds that the run
// after a run that wrote its outputs in ignored entries of directories that
// hold tracked paths, as a cold run's tasks write lib/.gen, starts no git
// process and answers as Git does: the work tree's answers stand, and the
// ignored listing gains one line per new entry. Every other change to such a
// directory gets Git's answer.
func TestNamesARunAddsThatGitIgnoresKeepTheWorkTreeAnswers(t *testing.T) {
	dir := initGitRepo(t)
	write(t, filepath.Join(dir, ".gitignore"), ".gen\n.putnami\n*.log\nbuild/\n")
	write(t, filepath.Join(dir, "lib", "lib.go"), "package lib\n")
	write(t, filepath.Join(dir, "lib", "sub", "sub.go"), "package sub\n")
	runGit(t, dir, "add", ".gitignore", "lib")
	runGit(t, dir, "commit", "-m", "chore: lib")
	write(t, filepath.Join(dir, "untracked", "u.txt"), "u\n")
	write(t, filepath.Join(dir, "lib", ".gen", "old.json"), "{}\n")
	path := filepath.Join(t.TempDir(), "input-record")
	antedateTree(t, dir)
	if _, started := heldRun(t, dir, path); started == 0 {
		t.Fatal("the first run started no git process: it had no record to answer from")
	}
	if _, started := heldRun(t, dir, path); started != 0 {
		t.Fatalf("an unchanged repository started %d git process(es), want none", started)
	}

	for _, step := range []struct {
		name   string
		change func()
		// git says whether the change needs Git: a name the rules do not
		// exclude, a rule, or a directory that holds no tracked path.
		git bool
	}{
		{"an ignored directory with files, an empty one and an ignored file in lib", func() {
			write(t, filepath.Join(dir, "lib", "sub", ".gen", "result.json"), "{}\n")
			mkdir(t, filepath.Join(dir, "lib", "build"))
			write(t, filepath.Join(dir, "lib", "run.log"), "l\n")
		}, false},
		{"an ignored directory at the root", func() { write(t, filepath.Join(dir, ".putnami", "out", "x"), "x\n") }, false},
		{"an ignored link", func() { link(t, "lib.go", filepath.Join(dir, "lib", "link.log")) }, false},
		{"an ignored directory removed", func() { remove(t, filepath.Join(dir, "lib", "build")) }, true},
		{"an untracked file", func() { write(t, filepath.Join(dir, "lib", "new.go"), "package lib\n") }, true},
		{"a rule file", func() { write(t, filepath.Join(dir, "lib", "sub", ".gitignore"), "*.go\n") }, true},
		{"an ignored directory in a directory that holds no tracked path", func() {
			write(t, filepath.Join(dir, "untracked", ".gen", "x"), "x\n")
		}, true},
		{"an ignored directory in a directory that holds only ignored entries", func() {
			write(t, filepath.Join(dir, "lib", "only", ".gen", "x"), "x\n")
		}, true},
		{"an entry inside an ignored directory", func() { write(t, filepath.Join(dir, "lib", ".gen", "new.json"), "{}\n") }, false},
	} {
		step.change()
		if step.git {
			antedateTree(t, dir)
		}
		// A step that needs no Git moves only the directories it writes in,
		// as a run's tasks do: the record's clock is an hour ahead, so their
		// young stats are recordable.
		want := gitAnswers(t, dir)
		got, started := heldRun(t, dir, path)
		assertSameAnswers(t, step.name, got, want)
		if !step.git && started != 0 {
			t.Errorf("after %s, the run started %d git process(es), want none", step.name, started)
		}
		again, started := heldRun(t, dir, path)
		if started != 0 {
			t.Errorf("after %s, the next unchanged run started %d git process(es), want none", step.name, started)
		}
		assertSameAnswers(t, step.name+", then unchanged", again, want)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// TestAnIndexGitRefreshesKeepsTheWorkTreeAnswers holds that the work tree's
// answers read while Git refreshed the index, as the first status after a
// checkout does, are kept though the index is too young to record by its
// stat: the next run answers them with no git process, by the index's
// entries. A change of the entries, a staged file or a flag, gets Git's
// answer.
func TestAnIndexGitRefreshesKeepsTheWorkTreeAnswers(t *testing.T) {
	dir := initGitRepo(t)
	write(t, filepath.Join(dir, ".gitignore"), ".gen\n")
	write(t, filepath.Join(dir, "lib", "lib.go"), "package lib\n")
	write(t, filepath.Join(dir, "lib", "other.go"), "package lib\n")
	runGit(t, dir, "add", ".gitignore", "lib")
	runGit(t, dir, "commit", "-m", "chore: lib")
	path := filepath.Join(t.TempDir(), "input-record")
	stale := func() {
		t.Helper()
		// Each file older than the record's margin, the index too, but the
		// stats the index caches no longer the files' own: Git's next status
		// writes the index again.
		antedateTree(t, dir)
		halfAnHour := time.Now().Add(-30 * time.Minute)
		for _, name := range []string{"lib.go", "other.go"} {
			if err := os.Chtimes(filepath.Join(dir, "lib", name), halfAnHour, halfAnHour); err != nil {
				t.Fatal(err)
			}
		}
		anHour := time.Now().Add(-time.Hour)
		for _, name := range []string{filepath.Join(".git", "index"), ".git"} {
			if err := os.Chtimes(filepath.Join(dir, name), anHour, anHour); err != nil {
				t.Fatal(err)
			}
		}
		// A change time cannot be moved back: the runs record what is older
		// than their clock by the margin, and the index Git writes during
		// the first is younger.
		time.Sleep(fileindex.Margin + 100*time.Millisecond)
	}
	stale()
	if _, started := heldRunAt(t, dir, path, time.Now()); started == 0 {
		t.Fatal("the first run started no git process: it had no record to answer from")
	}
	for _, run := range []string{"the run after the refresh", "the run after it"} {
		got, started := heldRunAt(t, dir, path, time.Now())
		if started != 0 {
			t.Errorf("%s started %d git process(es), want none", run, started)
		}
		assertSameAnswers(t, run, got, gitAnswers(t, dir))
	}
	for _, change := range []struct {
		name   string
		change func()
	}{
		{"a staged change", func() {
			write(t, filepath.Join(dir, "lib", "other.go"), "package lib // two\n")
			runGit(t, dir, "add", "lib/other.go")
		}},
		{"a file assumed unchanged", func() { runGit(t, dir, "update-index", "--assume-unchanged", "lib/lib.go") }},
	} {
		change.change()
		stale()
		got, _ := heldRunAt(t, dir, path, time.Now())
		assertSameAnswers(t, change.name, got, gitAnswers(t, dir))
		again, started := heldRunAt(t, dir, path, time.Now())
		if started != 0 {
			t.Errorf("after %s, the next unchanged run started %d git process(es), want none", change.name, started)
		}
		assertSameAnswers(t, change.name+", then unchanged", again, gitAnswers(t, dir))
	}
}

// TestAReconcileAcceptsNoChangeGitSees holds, change by change, that a run
// after a change Git sees answers as Git does, though the change looks like
// one a reconcile accepts: an attributes file a rule ignores, a listing asked
// below the work tree's root, a rule file the index holds for a sparse
// checkout, and an index whose entries changed while it was too young to
// record.
func TestAReconcileAcceptsNoChangeGitSees(t *testing.T) {
	t.Run("an attributes file a rule ignores", func(t *testing.T) {
		dir := initGitRepo(t)
		write(t, filepath.Join(dir, ".gitignore"), ".*\n!.gitignore\n")
		write(t, filepath.Join(dir, "lib", "a.go"), "package lib\n")
		runGit(t, dir, "add", ".gitignore", "lib")
		runGit(t, dir, "commit", "-m", "chore: lib")
		write(t, filepath.Join(dir, "lib", "a.go"), "package lib // changed\n")
		path := filepath.Join(t.TempDir(), "input-record")
		antedateTree(t, dir)
		for range 3 {
			heldRun(t, dir, path)
		}
		// Git reads it though a rule ignores it: the diff is binary now.
		write(t, filepath.Join(dir, "lib", ".gitattributes"), "*.go -diff\n")
		got, _ := heldRun(t, dir, path)
		assertSameAnswers(t, "a new ignored .gitattributes", got, gitAnswers(t, dir))
	})
	t.Run("a listing asked below the root", func(t *testing.T) {
		dir := initGitRepo(t)
		write(t, filepath.Join(dir, ".gitignore"), ".gen\n")
		write(t, filepath.Join(dir, "ws", "lib", "lib.go"), "package lib\n")
		write(t, filepath.Join(dir, "other", "o.go"), "package other\n")
		write(t, filepath.Join(dir, "ws", "lib", ".gen", "old"), "x\n")
		runGit(t, dir, "add", ".gitignore", "ws", "other")
		runGit(t, dir, "commit", "-m", "chore: ws")
		ws := filepath.Join(dir, "ws")
		path := filepath.Join(t.TempDir(), "input-record")
		antedateTree(t, dir)
		heldRun(t, ws, path)
		for _, change := range []string{filepath.Join("ws", ".gen", "x"), filepath.Join("other", ".gen", "x")} {
			write(t, filepath.Join(dir, change), "x\n")
			got, _ := heldRun(t, ws, path)
			assertSameAnswers(t, "a new ignored "+change, got, gitAnswers(t, ws))
		}
	})
	t.Run("a sparse rule file", func(t *testing.T) {
		dir := initGitRepo(t)
		write(t, filepath.Join(dir, "lib", ".gitignore"), "build\n")
		write(t, filepath.Join(dir, "lib", "lib.go"), "package lib\n")
		runGit(t, dir, "add", "lib")
		runGit(t, dir, "commit", "-m", "chore: lib")
		runGit(t, dir, "update-index", "--skip-worktree", "lib/.gitignore")
		remove(t, filepath.Join(dir, "lib", ".gitignore"))
		mkdir(t, filepath.Join(dir, "lib", "build"))
		lib := filepath.Join(dir, "lib")
		antedateTree(t, dir)
		time.Sleep(fileindex.Margin + 100*time.Millisecond)
		// Git writes the index again: it is too young to record.
		runGit(t, dir, "update-index", "--skip-worktree", "lib/.gitignore")
		path := filepath.Join(t.TempDir(), "input-record")
		heldRunAt(t, lib, path, time.Now())
		// Git no longer reads the rule file from the index.
		runGit(t, dir, "update-index", "--no-skip-worktree", "lib/.gitignore")
		got, _ := heldRunAt(t, lib, path, time.Now())
		assertSameAnswers(t, "the rule file no longer sparse", got, gitAnswers(t, lib))
	})
	t.Run("a young index whose entries changed", func(t *testing.T) {
		dir := initGitRepo(t)
		write(t, filepath.Join(dir, "lib", "a.go"), "package lib\n")
		runGit(t, dir, "add", "lib")
		runGit(t, dir, "commit", "-m", "chore: lib")
		write(t, filepath.Join(dir, "lib", "a.go"), "package lib // two\n")
		runGit(t, dir, "add", "lib/a.go")
		antedateTree(t, dir)
		time.Sleep(fileindex.Margin + 100*time.Millisecond)
		runGit(t, dir, "update-index", "--really-refresh")
		if err := os.Chtimes(filepath.Join(dir, ".git", "index"), time.Now(), time.Now()); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "input-record")
		heldRunAt(t, dir, path, time.Now())
		// The index changes, its part, a kind, does not.
		runGit(t, dir, "reset", "-q", "--", "lib/a.go")
		want := gitAnswers(t, dir)
		for _, run := range []string{"the run after the reset", "the run after it"} {
			got, _ := heldRunAt(t, dir, path, time.Now())
			assertSameAnswers(t, run, got, want)
		}
	})
	t.Run("the listing without -z", func(t *testing.T) {
		listing := []string{"ls-files", "--others", "--ignored", "--exclude-standard", "--directory"}
		dir := initGitRepo(t)
		write(t, filepath.Join(dir, ".gitignore"), ".gen\n")
		write(t, filepath.Join(dir, "lib", "lib.go"), "package lib\n")
		runGit(t, dir, "add", ".gitignore", "lib")
		runGit(t, dir, "commit", "-m", "chore: lib")
		path := filepath.Join(t.TempDir(), "input-record")
		antedateTree(t, dir)
		run := func() string {
			t.Helper()
			forgetProcessReads()
			record := fileindex.OpenRecordAt(path, testRecordIdentity, time.Now().Add(time.Hour).UnixNano())
			restoreRecord := fileindex.UseRecord(record)
			restore := UseHeldReads(record)
			stdout, stderr, err := gitread.RunCapture(dir, listing...)
			restore()
			restoreRecord()
			if err != nil {
				t.Fatalf("git %v: %v: %s", listing, err, stderr)
			}
			if err := record.Save(); err != nil {
				t.Fatal(err)
			}
			return stdout
		}
		run()
		run()
		write(t, filepath.Join(dir, "lib", ".gen", "x"), "x\n")
		want, _, err := gitread.RunCapture(dir, listing...)
		if err != nil {
			t.Fatal(err)
		}
		if got := run(); got != want {
			t.Errorf("the listing answered %q, Git answers %q", got, want)
		}
	})
}
