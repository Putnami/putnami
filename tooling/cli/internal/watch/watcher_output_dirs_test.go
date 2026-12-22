package watch

import (
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/gittest"
)

// outputDirsRepo is a repository that ignores dist/ and tracks a Go source
// package under internal/build, beside a web/dist/app.js build output.
func outputDirsRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		if out, err := gittest.Command(dir, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	writeRepoFile(t, dir, ".gitignore", "dist/\n")
	writeRepoFile(t, dir, "internal/build/build.go", "package build")
	writeRepoFile(t, dir, "web/dist/app.js", "bundle")
	runGit("add", ".gitignore", "internal/build/build.go")
	return dir
}

// A Go package under internal/build is a source the serve loop must see: an
// edit there restarts a ready server, which no other watcher restarts once it
// announced readiness. A dist directory Git ignores stays unwalked.
func TestWatcher_WatchesASourcePackageNamedBuild(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "a-source-directory-named-build-is-watched", "a-tracked-build-directory-is-watched-and-an-ignored-dist-is-not")
	dir := outputDirsRepo(t)
	w := NewWatcher(watcherConfig{Roots: []string{dir}, Ignored: gitIgnored(dir), OutputDirIgnored: gitIgnoredDir(dir)})
	if err := w.TakeSnapshot(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	writeRepoFile(t, dir, "internal/build/build.go", "package build\n// edited")
	writeRepoFile(t, dir, "web/dist/app.js", "rebundled")

	changed := w.dropIgnored(w.detectChanges())
	for i := range changed {
		changed[i] = filepath.ToSlash(changed[i])
	}
	if want := []string{"internal/build/build.go"}; !slices.Equal(changed, want) {
		t.Errorf("changes = %v, want %v", changed, want)
	}
	if !w.skippedOutputDirs[filepath.Join(dir, "web", "dist")] {
		t.Error("the ignored web/dist directory was walked")
	}
}

// Where Git cannot answer, an output directory is skipped, as before.
func TestWatcher_SkipsOutputDirsGitCannotTellAbout(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "a-source-directory-named-build-is-watched", "an-output-directory-git-cannot-tell-about-is-skipped")
	dir := t.TempDir()
	writeRepoFile(t, dir, "internal/build/build.go", "package build")
	for name, cfg := range map[string]watcherConfig{
		"no git question": {Roots: []string{dir}},
		"no git answer":   {Roots: []string{dir}, OutputDirIgnored: gitIgnoredDir(dir)},
	} {
		w := NewWatcher(cfg)
		if err := w.TakeSnapshot(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		writeRepoFile(t, dir, "internal/build/build.go", "package build\n// edited "+name)
		if changed := w.detectChanges(); len(changed) != 0 {
			t.Errorf("%s: changes = %v, want none", name, changed)
		}
	}
}

// A Playwright run writes test-results and playwright-report into the project
// its config sits in, and Git need not ignore them: the watcher skips them, so
// an end-to-end run does not restart the server it tests. A coverage directory
// that holds a tracked Go package is a source, and an edit there counts.
func TestWatcher_SkipsTestOutputDirsGitDoesNotTrack(t *testing.T) {
	spectest.Proves(t, "cli/supervised-serve-run", "a-source-directory-named-build-is-watched", "a-test-output-directory-is-watched-only-when-tracked")
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	if out, err := gittest.Command(dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	writeRepoFile(t, dir, "sdk/coverage/coverage.go", "package coverage")
	writeRepoFile(t, dir, "app/test-results/.last-run.json", "{}")
	writeRepoFile(t, dir, "app/playwright-report/index.html", "report")
	writeRepoFile(t, dir, "app/coverage/lcov.info", "TN:")
	writeRepoFile(t, dir, "app/src/main.ts", "export {}")
	if out, err := gittest.Command(dir, "add", "sdk/coverage/coverage.go").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	w := NewWatcher(watcherConfig{Roots: []string{dir}, Ignored: gitIgnored(dir), DirTracked: gitTrackedDir(dir)})
	if err := w.TakeSnapshot(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	writeRepoFile(t, dir, "app/test-results/run-1/trace.zip", "trace")
	writeRepoFile(t, dir, "app/playwright-report/index.html", "report 2")
	writeRepoFile(t, dir, "app/coverage/lcov.info", "TN:2")
	writeRepoFile(t, dir, "sdk/coverage/coverage.go", "package coverage\n// edited")

	changed := w.dropIgnored(w.detectChanges())
	for i := range changed {
		changed[i] = filepath.ToSlash(changed[i])
	}
	if want := []string{"sdk/coverage/coverage.go"}; !slices.Equal(changed, want) {
		t.Errorf("changes = %v, want %v", changed, want)
	}

	// Where Git cannot answer, a test output directory is skipped.
	plain := t.TempDir()
	writeRepoFile(t, plain, "app/test-results/.last-run.json", "{}")
	w = NewWatcher(watcherConfig{Roots: []string{plain}, DirTracked: gitTrackedDir(plain)})
	if err := w.TakeSnapshot(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	writeRepoFile(t, plain, "app/test-results/.last-run.json", "{\"status\":\"passed\"}")
	if changed := w.detectChanges(); len(changed) != 0 {
		t.Errorf("without Git: changes = %v, want none", changed)
	}
}
