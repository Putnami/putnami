package bunlock

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSegmentsKeepScopedNamesWhole(t *testing.T) {
	for key, want := range map[string][]string{
		"is-odd":             {"is-odd"},
		"@a/b":               {"@a/b"},
		"web/is-odd":         {"web", "is-odd"},
		"@x/web/@a/b/is-odd": {"@x/web", "@a/b", "is-odd"},
		"is-odd/@a/b/@c/d":   {"is-odd", "@a/b", "@c/d"},
	} {
		if got := Segments(key); !slices.Equal(got, want) {
			t.Errorf("Segments(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestSplitSpec(t *testing.T) {
	for spec, want := range map[string][2]string{
		"is-odd@3.0.0":           {"is-odd", "3.0.0"},
		"@a/b@1.0.0":             {"@a/b", "1.0.0"},
		"web@workspace:apps/web": {"web", "workspace:apps/web"},
		"x@github:a/b#c":         {"x", "github:a/b#c"},
		"plain":                  {"plain", ""},
	} {
		name, version := SplitSpec(spec)
		if name != want[0] || version != want[1] {
			t.Errorf("SplitSpec(%q) = %q, %q, want %q, %q", spec, name, version, want[0], want[1])
		}
	}
}

// A bun.lock Bun wrote, with a catalog, overrides, trusted dependencies, a
// bin, an optional dependency and a nested package, formats back to the same
// bytes, so a seed rewrites no line it does not add.
func TestFormatKeepsEveryByteOfABunWrittenLock(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", File))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	out, err := lock.Format()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(out)
	if err != nil {
		t.Fatalf("parse the formatted lock: %v", err)
	}
	if len(again.Packages) != len(lock.Packages) || len(again.Workspaces) != len(lock.Workspaces) {
		t.Fatalf("formatted lock holds %d packages and %d workspaces, want %d and %d",
			len(again.Packages), len(again.Workspaces), len(lock.Packages), len(lock.Workspaces))
	}
	if string(out) != string(data) {
		t.Errorf("formatting a Bun-written bun.lock changed it; first difference at byte %d", firstDifference(out, data))
	}
	if !slices.Equal(again.WorkspaceOrder, lock.WorkspaceOrder) {
		t.Fatal("the workspace order changed")
	}
	for key, entry := range lock.Packages {
		if Resolution(again.Packages[key]) != Resolution(entry) {
			t.Fatalf("package %q changed", key)
		}
	}
	formattedAgain, err := again.Format()
	if err != nil {
		t.Fatal(err)
	}
	if string(formattedAgain) != string(out) {
		t.Fatal("formatting is not stable")
	}
}

func mustParse(t *testing.T, text string) *Lock {
	t.Helper()
	lock, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

// A conflict moves its dependents along a chain: c conflicts, b depends on c,
// a depends on b, so all three move under the member; d, which depends on
// nothing that moved, stays at the top level.
func TestMergeMovesEveryDependentOfAConflict(t *testing.T) {
	workspace := mustParse(t, `{
  "lockfileVersion": 1,
  "workspaces": { "": { "name": "root" } },
  "packages": {
    "c": ["c@2.0.0", "", {}, "sha"],
  },
}`)
	project := mustParse(t, `{
  "lockfileVersion": 1,
  "workspaces": { "": { "name": "web", "dependencies": { "a": "^1.0.0", "d": "^1.0.0" } } },
  "packages": {
    "a": ["a@1.0.0", "", { "dependencies": { "b": "^1.0.0" } }, "sha"],
    "b": ["b@1.0.0", "", { "dependencies": { "c": "^1.0.0" } }, "sha"],
    "c": ["c@1.0.0", "", {}, "sha"],
    "d": ["d@1.0.0", "", {}, "sha"],
  },
}`)
	unplaced, err := Merge(workspace, project, "apps/web")
	if err != nil {
		t.Fatal(err)
	}
	if len(unplaced) != 0 {
		t.Fatalf("unplaced = %v, want none", unplaced)
	}
	want := map[string]string{
		"c":     "c@2.0.0",
		"web/a": "a@1.0.0",
		"web/b": "b@1.0.0",
		"web/c": "c@1.0.0",
		"d":     "d@1.0.0",
		"web":   "web@workspace:apps/web",
	}
	for key, resolution := range want {
		if got := Resolution(workspace.Packages[key]); got != resolution {
			t.Errorf("packages[%q] = %q, want %q", key, got, resolution)
		}
	}
	for _, key := range []string{"a", "b", "web/d"} {
		if _, ok := workspace.Packages[key]; ok {
			t.Errorf("packages[%q] is set, want it absent", key)
		}
	}
}

// A shared package whose nested dependency the workspace resolves elsewhere
// moves under the member with its subtree, and a package that the workspace
// resolves the same way is not duplicated.
func TestMergeMovesASharedPackageWhoseSubtreeDiffers(t *testing.T) {
	workspace := mustParse(t, `{
  "workspaces": { "": { "name": "root" } },
  "packages": {
    "a": ["a@1.0.0", "", { "dependencies": { "b": "^1.0.0" } }, "sha"],
    "a/b": ["b@1.1.0", "", {}, "sha"],
    "b": ["b@2.0.0", "", {}, "sha"],
    "s": ["s@1.0.0", "", {}, "sha"],
  },
}`)
	project := mustParse(t, `{
  "workspaces": { "": { "name": "web", "dependencies": { "a": "^1.0.0", "s": "^1.0.0" } } },
  "packages": {
    "a": ["a@1.0.0", "", { "dependencies": { "b": "^1.0.0" } }, "sha"],
    "b": ["b@1.0.0", "", {}, "sha"],
    "s": ["s@1.0.0", "", {}, "sha"],
  },
}`)
	if _, err := Merge(workspace, project, "web"); err != nil {
		t.Fatal(err)
	}
	for key, resolution := range map[string]string{
		"a": "a@1.0.0", "a/b": "b@1.1.0", "b": "b@2.0.0", "s": "s@1.0.0",
		"web/a": "a@1.0.0", "web/b": "b@1.0.0",
	} {
		if got := Resolution(workspace.Packages[key]); got != resolution {
			t.Errorf("packages[%q] = %q, want %q", key, got, resolution)
		}
	}
	if _, ok := workspace.Packages["web/s"]; ok {
		t.Error("s, which the workspace resolves the same way, was duplicated under web")
	}
}

func TestMergeRefusesALockOfSeveralMembers(t *testing.T) {
	project := mustParse(t, `{"workspaces": {"": {"name": "web"}, "pkg": {"name": "pkg"}}, "packages": {}}`)
	if _, err := Merge(New(), project, "web"); !errors.Is(err, ErrNotStandalone) {
		t.Fatalf("Merge = %v, want ErrNotStandalone", err)
	}
}

func TestStripTrailingCommasKeepsCommasInStrings(t *testing.T) {
	got := string(stripTrailingCommas([]byte(`{"a": ["x,]", "y\",}",], "b": {"c": 1,},}`)))
	want := `{"a": ["x,]", "y\",}"], "b": {"c": 1}}`
	if got != want {
		t.Fatalf("stripTrailingCommas = %s, want %s", got, want)
	}
}

func firstDifference(a, b []byte) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}
