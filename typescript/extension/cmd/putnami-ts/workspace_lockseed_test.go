package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/bunlock"
)

// lockSeedWorkspaceLock is the bun.lock of a workspace whose member api
// resolves is-number 7.0.0, before web joins it.
const lockSeedWorkspaceLock = `{
  "lockfileVersion": 1,
  "configVersion": 1,
  "workspaces": {
    "": {
      "name": "acme",
    },
    "api": {
      "name": "api",
      "dependencies": {
        "is-number": "^7.0.0",
      },
    },
  },
  "packages": {
    "api": ["api@workspace:api"],

    "is-number": ["is-number@7.0.0", "", {}, "sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng=="],
  }
}
`

// lockSeedTree is a Bun workspace whose member api is installed, and whose
// member web just moved in with the lockfile of format (npm, pnpm or yarn)
// from testdata/lockseed. withLock writes the workspace's bun.lock.
func lockSeedTree(t *testing.T, format string, withLock bool) (*pctx.Context, string) {
	t.Helper()
	ctx, dir := makeTestCtx(t)
	writeProbeFile(t, filepath.Join(dir, "package.json"),
		"{\n  \"name\": \"acme\",\n  \"private\": true,\n  \"workspaces\": [\"api\", \"web\"]\n}\n")
	writeProbeFile(t, filepath.Join(dir, "api", "package.json"), `{"name":"api","dependencies":{"is-number":"^7.0.0"}}`)
	if withLock {
		writeProbeFile(t, filepath.Join(dir, bunlock.File), lockSeedWorkspaceLock)
	}
	fixture := filepath.Join("testdata", "lockseed", format)
	entries, err := os.ReadDir(fixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "migrated.lock" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(fixture, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		writeProbeFile(t, filepath.Join(dir, "web", entry.Name()), string(data))
	}
	if memberForeignLockfile(dir, "web") == "" {
		t.Fatalf("testdata/lockseed/%s holds no lockfile; a root .gitignore may leave it uncommitted", format)
	}
	ctx.WorkspaceProjects = []pctx.ProjectRef{
		{ID: "/", Name: "acme", Path: "."},
		{ID: "/api", Name: "api", SourceName: "api", Path: "api"},
		{ID: "/web", Name: "web", SourceName: "web", Path: "web"},
	}
	return ctx, dir
}

// fakeMigrate replaces `bun pm migrate` with the copy of the lock Bun wrote
// for format, after edit, and counts its runs.
func fakeMigrate(t *testing.T, format string, edit func(string) string) *int {
	t.Helper()
	runs := 0
	orig := bunMigrateFunc
	t.Cleanup(func() { bunMigrateFunc = orig })
	bunMigrateFunc = func(_, dir string) error {
		runs++
		for _, name := range []string{"package.json", map[string]string{"npm": "package-lock.json", "pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock"}[format]} {
			if !isRegularFile(filepath.Join(dir, name)) {
				t.Errorf("the migration directory holds no %s", name)
			}
		}
		data, err := os.ReadFile(filepath.Join("testdata", "lockseed", format, "migrated.lock"))
		if err != nil {
			return err
		}
		text := string(data)
		if edit != nil {
			text = edit(text)
		}
		return os.WriteFile(filepath.Join(dir, bunlock.File), []byte(text), 0o644)
	}
	return &runs
}

// seedLogs runs the seed and returns what it logged.
func seedLogs(t *testing.T, ctx *pctx.Context) []string {
	t.Helper()
	var logs []string
	emit := jsonl.New()
	emit.Observe(func(message string) { logs = append(logs, message) })
	if err := seedBunLockFromMembers(ctx, emit, "/mock/bun"); err != nil {
		t.Fatalf("seedBunLockFromMembers: %v", err)
	}
	return logs
}

// readSeededLock parses the workspace bun.lock.
func readSeededLock(t *testing.T, dir string) *bunlock.Lock {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, bunlock.File))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := bunlock.Parse(data)
	if err != nil {
		t.Fatalf("parse the seeded bun.lock: %v\n%s", err, data)
	}
	return lock
}

// A member that moves into a Bun workspace with its pnpm, npm or Yarn
// lockfile keeps the versions it resolved: is-odd stays at 3.0.0 and its
// is-number at 6.0.0, under web since api resolves is-number 7.0.0, and the
// workspace's own resolution is unchanged.
func TestAMemberForeignLockfileSeedsTheWorkspaceBunLock(t *testing.T) {
	for _, format := range []string{"pnpm", "npm", "yarn"} {
		t.Run(format, func(t *testing.T) {
			spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
				"a-member-"+format+"-lockfile-seeds-the-workspace-bun-lock")
			ctx, dir := lockSeedTree(t, format, true)
			fakeMigrate(t, format, nil)

			logs := seedLogs(t, ctx)
			lock := readSeededLock(t, dir)
			want := map[string]string{
				"api":           "api@workspace:api",
				"web":           "web@workspace:web",
				"is-number":     "is-number@7.0.0",
				"is-odd":        "",
				"web/is-odd":    "is-odd@3.0.0",
				"web/is-number": "is-number@6.0.0",
			}
			for key, resolution := range want {
				if got := bunlock.Resolution(lock.Packages[key]); got != resolution {
					t.Errorf("packages[%q] = %q, want %q", key, got, resolution)
				}
			}
			if _, ok := lock.Workspaces["web"]; !ok {
				t.Errorf("workspaces = %v, want web listed", lock.WorkspaceOrder)
			}
			if !slices.ContainsFunc(logs, func(m string) bool {
				return strings.HasPrefix(m, "web/") && strings.Contains(m, "bun.lock takes the 2 packages")
			}) {
				t.Errorf("logs = %q, want the seed reported", logs)
			}
		})
	}
}

// Without a bun.lock, the member's packages stay at the top level, and the
// workspace's lock opens with the header Bun's migration wrote.
func TestAMemberSeedsAWorkspaceWithoutABunLock(t *testing.T) {
	ctx, dir := lockSeedTree(t, "pnpm", false)
	writeProbeFile(t, filepath.Join(dir, "package.json"),
		`{"name":"acme","private":true,"workspaces":["api","web"],"devDependencies":{"typescript":"^5.9.0"}}`)
	fakeMigrate(t, "pnpm", nil)

	seedLogs(t, ctx)
	lock := readSeededLock(t, dir)
	for key, resolution := range map[string]string{"is-odd": "is-odd@3.0.0", "is-number": "is-number@6.0.0", "web": "web@workspace:web"} {
		if got := bunlock.Resolution(lock.Packages[key]); got != resolution {
			t.Errorf("packages[%q] = %q, want %q", key, got, resolution)
		}
	}
	// The root's dependencies stay out of a new lock, so bun install resolves
	// them instead of refusing a lock that lists them without their packages.
	if got := strings.Join(strings.Fields(string(lock.Workspaces[""])), ""); got != `{"name":"acme"}` {
		t.Errorf("root workspace entry = %s, want the name alone", got)
	}
	if len(lock.Fields) == 0 || lock.Fields[0].Key != "lockfileVersion" {
		t.Errorf("fields = %v, want the migrated lockfileVersion first", lock.Fields)
	}
}

// A package of the member's lockfile that the workspace resolves to another
// version moves under the member, with every package that depends on it.
func TestAMemberPackageThatConflictsWithTheRootNestsUnderTheMember(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-member-package-that-conflicts-with-the-root-nests-under-the-member")
	ctx, dir := lockSeedTree(t, "npm", true)
	fakeMigrate(t, "npm", nil)

	seedLogs(t, ctx)
	lock := readSeededLock(t, dir)
	if got := bunlock.Resolution(lock.Packages["is-number"]); got != "is-number@7.0.0" {
		t.Fatalf("the workspace's is-number = %q, want 7.0.0 kept", got)
	}
	if got := bunlock.Resolution(lock.Packages["web/is-number"]); got != "is-number@6.0.0" {
		t.Fatalf("web/is-number = %q, want 6.0.0", got)
	}
	// is-odd depends on is-number ^6, so it moves with it.
	if _, top := lock.Packages["is-odd"]; top {
		t.Fatal("is-odd stayed at the top level, where it would resolve is-number 7.0.0")
	}
}

// A package of the foreign lockfile that Bun's migration did not carry is
// named, with its version, in a warning.
func TestAForeignPackageTheSeedCannotMapIsListed(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-foreign-package-the-seed-cannot-map-is-listed")
	ctx, _ := lockSeedTree(t, "yarn", true)
	fakeMigrate(t, "yarn", func(text string) string {
		var kept []string
		for _, line := range strings.Split(text, "\n") {
			if !strings.Contains(line, `"is-number": ["is-number@6.0.0"`) {
				kept = append(kept, line)
			}
		}
		return strings.Join(kept, "\n")
	})

	logs := seedLogs(t, ctx)
	if !slices.ContainsFunc(logs, func(m string) bool {
		return strings.Contains(m, "1 packages are not carried") && strings.Contains(m, "is-number@6.0.0")
	}) {
		t.Fatalf("logs = %q, want is-number@6.0.0 listed as not carried", logs)
	}
}

// Once the bun.lock lists the member, its lockfile is not read again: a
// second install neither migrates nor rewrites the lock.
func TestAMemberTheBunLockListsIsNotSeededAgain(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-member-the-bun-lock-lists-is-not-seeded-again")
	ctx, dir := lockSeedTree(t, "pnpm", true)
	runs := fakeMigrate(t, "pnpm", nil)

	seedLogs(t, ctx)
	first, err := os.ReadFile(filepath.Join(dir, bunlock.File))
	if err != nil {
		t.Fatal(err)
	}
	seedLogs(t, ctx)
	second, err := os.ReadFile(filepath.Join(dir, bunlock.File))
	if err != nil {
		t.Fatal(err)
	}
	if *runs != 1 {
		t.Fatalf("bun pm migrate ran %d times, want once", *runs)
	}
	if string(first) != string(second) {
		t.Fatal("the second install rewrote bun.lock")
	}
}

// A member whose lockfile Bun cannot migrate is reported and left to bun
// install; the workspace's bun.lock is untouched.
func TestAMemberBunCannotMigrateIsReported(t *testing.T) {
	ctx, dir := lockSeedTree(t, "pnpm", true)
	orig := bunMigrateFunc
	t.Cleanup(func() { bunMigrateFunc = orig })
	bunMigrateFunc = func(_, _ string) error { return os.ErrInvalid }

	logs := seedLogs(t, ctx)
	data, err := os.ReadFile(filepath.Join(dir, bunlock.File))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != lockSeedWorkspaceLock {
		t.Fatal("a failed migration rewrote bun.lock")
	}
	if !slices.ContainsFunc(logs, func(m string) bool {
		return strings.HasPrefix(m, "web/pnpm-lock.yaml: ") && strings.Contains(m, "bun install resolves web")
	}) {
		t.Fatalf("logs = %q, want the failure reported", logs)
	}
}
