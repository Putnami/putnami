package orchestration

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/hometest"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
)

// keptWitnessCase is a workspace of two projects a run without the machine
// process keeps keys for, and a change its tree snapshot alone cannot see.
type keptWitnessCase struct {
	t    *testing.T
	root string
}

func newKeptWitnessCase(t *testing.T) *keptWitnessCase {
	t.Helper()
	clitest.RequireShell(t)
	clitest.UnsetHostRunEnvironment(t)
	hometest.Temp(t)
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	return &keptWitnessCase{t: t, root: clitest.CountsFixture(t, 2, false)}
}

func (c *keptWitnessCase) settle() { time.Sleep(fileindex.Margin + 100*time.Millisecond) }

// run runs args and returns the tasks it executed.
func (c *keptWitnessCase) run(args ...string) []string {
	c.t.Helper()
	executed, _ := clitest.ExecutedTasks(c.t, c.root, args...)
	return executed
}

// holds runs the command once to fill the cache and once to keep its keys,
// applies change, and holds that the run after it starts every task at the
// key a full precompute derives, executes want of them, and leaves nothing a
// run keyed in full executes.
func (c *keptWitnessCase) holds(change func(), want int) {
	c.t.Helper()
	command := []string{"lint,test,build", "--all"}
	c.settle()
	c.run(command...)
	c.settle()
	c.run(command...)
	c.settle()
	change()
	c.settle()
	trace, stop := scheduler.TraceKeys()
	executed := c.run(command...)
	stop()
	holdPrecomputedKeys(c.t, trace)
	if len(executed) != want {
		c.t.Errorf("after the change, the run executed %v, want %d tasks", executed, want)
	}
	c.settle()
	if err := os.RemoveAll(filepath.Join(c.root, ".putnami", cachekey.KeptKeysDir)); err != nil {
		c.t.Fatal(err)
	}
	if full := c.run(command...); len(full) != 0 {
		c.t.Errorf("a run keyed in full after it executed %v: the run with kept keys served a stale entry", full)
	}
}

func (c *keptWitnessCase) write(path, content string) {
	c.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// A key that reads a file through a symbolic link is keyed when the link's
// target changes, inside the workspace or outside it: the link's stat stays.
func TestAKeptKeyIsNotTakenThroughALink(t *testing.T) {
	for _, outside := range []bool{false, true} {
		name := map[bool]string{false: "inside", true: "outside"}[outside]
		t.Run(name, func(t *testing.T) {
			c := newKeptWitnessCase(t)
			target := filepath.Join(c.root, "shared", "data.txt")
			if outside {
				target = filepath.Join(t.TempDir(), "data.txt")
			}
			c.write(target, "one\n")
			if err := os.Symlink(target, filepath.Join(c.root, "apps", "p000", "link.txt")); err != nil {
				t.Fatal(err)
			}
			c.holds(func() { c.write(target, "two, longer\n") }, 3)
		})
	}
}

// A key that reads a generate asset outside the workspace root is keyed when
// the asset changes: no snapshot of the worktree sees it.
func TestAKeptKeyIsNotTakenOverAnAssetOutsideTheWorktree(t *testing.T) {
	c := newKeptWitnessCase(t)
	outside := filepath.Join(filepath.Dir(c.root), "outside-asset.txt")
	c.write(outside, "one\n")
	rel, err := filepath.Rel(filepath.Join(c.root, "apps", "p001"), outside)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(c.root, "apps", "p001", "putnami.json"),
		`{"name":"p001","extensions":["@fixture/counts"],"options":{"generate":{"assets":[{"from":"`+filepath.ToSlash(rel)+`","to":"a.txt"}]}}}`)
	c.holds(func() { c.write(outside, "two, longer\n") }, 3)
}

// A key that reads a build stamp is keyed when the stamp's fields moved,
// though a run of another plan rewrote it first: after a commit, that run's
// rewrite moved it, and the kept plan's run rewrites nothing.
func TestAKeptKeyIsNotTakenOverAStampAnotherPlanRewrote(t *testing.T) {
	c := newKeptWitnessCase(t)
	clitest.WriteFile(t, filepath.Join(c.root, "apps", "p001", "putnami.json"),
		`{"name":"p001","extensions":["@fixture/counts"],"options":{"generate":{"assets":[{"from":"/apps/p000/.gen/version.json","to":"stamp.json"}]}}}`)
	clitest.RunGit(t, c.root, "add", "-A")
	clitest.RunGit(t, c.root, "commit", "-m", "assets")
	c.holds(func() {
		clitest.RunGit(t, c.root, "commit", "--allow-empty", "-m", "another commit")
		c.run("lint", "--all")
	}, 2)
}

// A file link a project's own pattern selects, its target outside the
// workspace or read by another project's key, is keyed when the target
// changes: each link is weighed as changed at its own path, whatever pattern
// selects it.
func TestAKeptKeyIsNotTakenThroughALinkAPatternSelects(t *testing.T) {
	for _, tc := range []struct{ name, pattern, link, where string }{
		{"flat-outside", "*.txt", "link.txt", "outside"},
		{"recursive-root-outside", "**/*.txt", "link.txt", "outside"},
		{"recursive-src-outside", "src/**/*.txt", "src/link.txt", "outside"},
		{"flat-claimed", "*.txt", "link.txt", "claimed"},
		{"default-claimed", "", "link.txt", "claimed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newKeptWitnessCase(t)
			if tc.pattern != "" {
				clitest.WriteFile(t, filepath.Join(c.root, "apps", "p000", "putnami.json"),
					`{"name":"p000","extensions":["@fixture/counts"],"options":{"@fixture/counts":{"filePatterns":["`+tc.pattern+`"]}}}`)
			}
			target := filepath.Join(t.TempDir(), "data.txt")
			want := 3
			if tc.where == "claimed" {
				target = filepath.Join(c.root, "apps", "p001", "data.txt")
				want = 6
			}
			c.write(target, "one\n")
			link := filepath.Join(c.root, "apps", "p000", filepath.FromSlash(tc.link))
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			clitest.RunGit(t, c.root, "add", "-A")
			clitest.RunGit(t, c.root, "commit", "-m", "link")
			c.holds(func() { c.write(target, "two, longer\n") }, want)
		})
	}
}

// A link to a directory replaced by a regular file of the same name, which
// another project's pattern reads as a file, is keyed: a path that was a link
// is weighed as a tree, whatever stands at it now.
func TestAKeptKeyIsNotTakenWhereALinkWasReplaced(t *testing.T) {
	for _, tc := range []struct {
		name, other string
		want        int
	}{
		{"read-by-another-project", `,"options":{"@fixture/counts":{"filePatterns":["../p000/*"]}}`, 6},
		{"read-by-its-project-only", "", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newKeptWitnessCase(t)
			clitest.WriteFile(t, filepath.Join(c.root, "apps", "p000", "putnami.json"),
				`{"name":"p000","extensions":["@fixture/counts"],"options":{"@fixture/counts":{"filePatterns":["ext/*.txt"]}}}`)
			clitest.WriteFile(t, filepath.Join(c.root, "apps", "p001", "putnami.json"),
				`{"name":"p001","extensions":["@fixture/counts"]`+tc.other+`}`)
			dir := filepath.Join(c.root, "shared", "ext")
			c.write(filepath.Join(dir, "data.txt"), "one\n")
			link := filepath.Join(c.root, "apps", "p000", "ext")
			if err := os.Symlink(dir, link); err != nil {
				t.Fatal(err)
			}
			clitest.RunGit(t, c.root, "add", "-A")
			clitest.RunGit(t, c.root, "commit", "-m", "link")
			c.holds(func() {
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				c.write(link, "now a file\n")
			}, tc.want)
		})
	}
}
