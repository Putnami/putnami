package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// fakeShares answers each project's share of a file: the digest moved names
// differ between the base bytes ("base of <file>") and the tree's, every
// other share is the same on both sides, and whole names the projects it
// cannot digest in the tree, with reason. err fails every call. It records
// the calls it got.
type fakeShares struct {
	moved  []string
	whole  []string
	reason string
	err    error
	calls  []string
}

func (f *fakeShares) RootFileShares(extension, path string, content []byte, projects []string) (map[string]RootShare, error) {
	tree := !strings.HasPrefix(string(content), "base of ")
	f.calls = append(f.calls, fmt.Sprintf("%s %s tree=%t %s", extension, path, tree, strings.Join(projects, ",")))
	if f.err != nil {
		return nil, f.err
	}
	shares := make(map[string]RootShare, len(projects))
	for _, project := range projects {
		digest := strings.Repeat("a", 64)
		switch {
		case tree && slices.Contains(f.whole, project):
			shares[project] = RootShare{Reason: f.reason}
			continue
		case tree && slices.Contains(f.moved, project):
			digest = strings.Repeat("b", 64)
		}
		shares[project] = RootShare{Digest: digest}
	}
	return shares, nil
}

// rootShareWorkspace is web, admin and ui, web depending on ui, in a Git
// repository whose base commit holds a bun.lock and package.json; the tree
// changes both. @fixture/ts watches bun.lock and package.json for all three,
// @fixture/other watches package.json for admin.
func rootShareWorkspace(t *testing.T) (*workspacemodel.Workspace, []wsproto.ProbeResult) {
	t.Helper()
	root := t.TempDir()
	gitInitWithBaseline(t, root)
	write := func(rel, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("bun.lock", "base lock\n")
	write("package.json", "{}\n")
	runGitForImpact(t, root, "add", "-A")
	runGitForImpact(t, root, "commit", "-m", "lock")
	write("bun.lock", "tree lock\n")
	write("package.json", "{\"private\":true}\n")

	projects := []*workspacemodel.Project{
		{ID: "/apps/admin", Name: "admin", Path: "apps/admin"},
		{ID: "/apps/web", Name: "web", Path: "apps/web", Dependencies: []string{"ui"}},
		{ID: "/packages/ui", Name: "ui", Path: "packages/ui"},
	}
	ws := workspacemodel.NewWorkspace(root, nil, projects)
	ws.AdoptProbeView(map[string]wsproto.MergedProject{
		"apps/admin":  {Path: "apps/admin", WatchedFiles: []string{"bun.lock", "package.json"}},
		"apps/web":    {Path: "apps/web", Dependencies: []string{"packages/ui"}, WatchedFiles: []string{"bun.lock", "package.json"}},
		"packages/ui": {Path: "packages/ui", WatchedFiles: []string{"bun.lock", "package.json"}},
	})
	recorded := []wsproto.ProbeResult{
		{Version: 1, Extension: "@fixture/other", Projects: []wsproto.ProbeProject{
			{Path: "apps/admin", WatchedFiles: []string{"package.json"}},
		}},
		{Version: 1, Extension: "@fixture/ts", Projects: []wsproto.ProbeProject{
			{Path: "apps/admin", WatchedFiles: []string{"bun.lock", "package.json"}},
			{Path: "apps/web", WatchedFiles: []string{"bun.lock", "package.json"}},
			{Path: "packages/ui", WatchedFiles: []string{"bun.lock", "package.json"}},
		}},
	}
	return ws, recorded
}

// unreadableBase names the root file whose version at the diff base the
// tests' reader cannot read; empty reads every file.
var unreadableBase string

func selectWithSharers(t *testing.T, ws *workspacemodel.Workspace, recorded []wsproto.ProbeResult, source RootShareSource, sharers ...RootFileSharer) ImpactedSelection {
	t.Helper()
	selection, err := ImpactedSelectionWithOptions(ws, "main", ImpactedSelectionOptions{
		CompareRootFiles: func(diffBase string, files []string) RootFileImpact {
			return CompareRootFiles(ws, recorded, sharers, source, files, func(path string) ([]byte, bool, error) {
				if path == unreadableBase {
					return nil, false, errors.New("bad object")
				}
				return []byte("base of " + path), true, nil
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return selection
}

func rootSelectedIDs(selection ImpactedSelection) []string {
	ids := make([]string, 0, len(selection.Projects))
	for _, p := range selection.Projects {
		ids = append(ids, p.ID)
	}
	return ids
}

// ui's share of bun.lock moved: ui and its dependent web are selected;
// admin, which only the provider watches bun.lock for, leaves the selection
// for bun.lock. package.json, which another provider also watches for admin
// without sharing it, keeps admin.
func TestRootFileChange_SelectsOnlyTheProjectsWhoseShareMoved(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-root-file-change-selects-only-the-projects-whose-share-moved")
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-provider-that-does-not-share-a-root-file-keeps-every-project")
	ws, recorded := rootShareWorkspace(t)
	source := &fakeShares{moved: []string{"packages/ui"}}
	selection := selectWithSharers(t, ws, recorded, source, RootFileSharer{
		Extension: "@fixture/ts", Files: []string{"bun.lock", "package.json"},
	})

	if got, want := rootSelectedIDs(selection), []string{"/apps/admin", "/apps/web", "/packages/ui"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("selected %v, want %v", got, want)
	}
	for _, seed := range selection.TraceRecord().Seeds {
		if seed.Project == "/apps/admin" && seed.File == "bun.lock" {
			t.Errorf("admin kept its bun.lock claim, whose share did not move: %+v", seed)
		}
		if seed.Project == "/apps/web" && seed.Kind == string(workspacemodel.ImpactSeedRootWatchedFile) {
			t.Errorf("web kept a root-watched claim: %+v; it is reached from ui only", seed)
		}
	}
	if want := []string{
		"@fixture/ts bun.lock tree=false apps/admin,apps/web,packages/ui",
		"@fixture/ts bun.lock tree=true apps/admin,apps/web,packages/ui",
		"@fixture/ts package.json tree=false apps/admin,apps/web,packages/ui",
		"@fixture/ts package.json tree=true apps/admin,apps/web,packages/ui",
	}; !reflect.DeepEqual(source.calls, want) {
		t.Fatalf("calls = %q, want %q", source.calls, want)
	}
	got := strings.Join(selection.RootFileComparisonsExplanation(), "\n")
	for _, want := range []string{
		"  --impacted: bun.lock changed: @fixture/ts finds the share of 1 of the 3 project(s) it watches it for moved.",
		"  --impacted: package.json changed: @fixture/other keeps the 1 project(s) it watches it for (it does not share this file); " +
			"@fixture/ts finds the share of 1 of the 3 project(s) it watches it for moved.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("explanation lacks %q:\n%s", want, got)
		}
	}
	if record := selection.TraceRecord(); len(record.RootFileComparisons) != 3 {
		t.Errorf("trace record holds %d root-file comparisons, want 3: %+v", len(record.RootFileComparisons), record.RootFileComparisons)
	}
}

// A share the extension cannot digest selects its project; one it digests
// for no project, a provider that fails, and a base it cannot read keep every
// project it watches the file for; the selection says why.
func TestRootFileChange_AnUnknownShareSelectsItsProjectAndSaysWhy(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-project-without-a-share-on-either-side-is-selected-and-the-run-says-why")
	all := []string{"apps/admin", "apps/web", "packages/ui"}
	for name, tc := range map[string]struct {
		source *fakeShares
		says   string
		count  int
	}{
		"one unknown": {&fakeShares{whole: []string{"apps/admin"}, reason: "no workspace at apps/admin"},
			"@fixture/ts finds the share of 1 of the 3 project(s) it watches it for moved, 1 of them read the whole file (no workspace at apps/admin)", 1},
		"all unknown": {&fakeShares{whole: all, reason: "bun.lock does not parse"},
			"@fixture/ts keeps the 3 project(s) it watches it for (bun.lock does not parse)", 3},
		"failed":     {&fakeShares{err: errors.New("exit status 2")}, "@fixture/ts keeps the 3 project(s) it watches it for (it did not answer: exit status 2)", 3},
		"unreadable": {&fakeShares{}, "@fixture/ts keeps the 3 project(s) it watches it for (its version at the diff base cannot be read: bad object)", 3},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "unreadable" {
				unreadableBase = "bun.lock"
				t.Cleanup(func() { unreadableBase = "" })
			}
			ws, recorded := rootShareWorkspace(t)
			selection := selectWithSharers(t, ws, recorded, tc.source, RootFileSharer{
				Extension: "@fixture/ts", Files: []string{"bun.lock"},
			})
			claims := 0
			for _, seed := range selection.TraceRecord().Seeds {
				if seed.File == "bun.lock" {
					claims++
				}
			}
			if claims != tc.count {
				t.Fatalf("%d projects kept their bun.lock claim, want %d", claims, tc.count)
			}
			want := "  --impacted: bun.lock changed: " + tc.says + "."
			if got := strings.Join(selection.RootFileComparisonsExplanation(), "\n"); !strings.Contains(got, want) {
				t.Errorf("explanation lacks %q:\n%s", want, got)
			}
		})
	}
}

// Without a sharer, a source or a recorded probe answer, every watcher stays
// and nothing is said.
func TestRootFileChange_NoSharerKeepsEveryProject(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-provider-that-does-not-share-a-root-file-keeps-every-project")
	ws, recorded := rootShareWorkspace(t)
	lock := RootFileSharer{Extension: "@fixture/ts", Files: []string{"bun.lock"}}
	for name, selection := range map[string]ImpactedSelection{
		"no sharer":       selectWithSharers(t, ws, recorded, &fakeShares{}),
		"no source":       selectWithSharers(t, ws, recorded, nil, lock),
		"no probe answer": selectWithSharers(t, ws, nil, &fakeShares{}, lock),
		"file not listed": selectWithSharers(t, ws, recorded, &fakeShares{}, RootFileSharer{Extension: "@fixture/ts", Files: []string{"yarn.lock"}}),
	} {
		if got := rootSelectedIDs(selection); len(got) != 3 {
			t.Errorf("%s: selected %v, want every project", name, got)
		}
		if lines := selection.RootFileComparisonsExplanation(); len(lines) != 0 {
			t.Errorf("%s: explained %q, want nothing", name, lines)
		}
	}
}

// rootRefusingShares is fakeShares that refuses the workspace root project,
// as the share resolver does.
type rootRefusingShares struct{ fakeShares }

func (f *rootRefusingShares) RootFileShares(extension, path string, content []byte, projects []string) (map[string]RootShare, error) {
	if slices.Contains(projects, wsproto.ProbeRootPath) {
		return nil, errors.New(`project "." cannot be asked`)
	}
	return f.fakeShares.RootFileShares(extension, path, content, projects)
}

// The workspace root project reads the whole file: it is reached without
// being asked, and the other projects are compared by their shares.
func TestRootFileChange_TheRootProjectReadsTheWholeFile(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-project-without-a-share-on-either-side-is-selected-and-the-run-says-why")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "bun.lock"), []byte("tree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := func(string) ([]byte, bool, error) { return []byte("base of bun.lock"), true, nil }
	source := &rootRefusingShares{fakeShares{moved: []string{"libs/ui"}}}
	got := compareShares(root, "@fixture/ts", "bun.lock", []string{".", "apps/web", "libs/ui"}, source, base)
	if got.Reason != "" || !reflect.DeepEqual(got.Reached, []string{".", "libs/ui"}) || got.Whole != 1 ||
		got.WholeReason != "the workspace root project reads the whole file" {
		t.Fatalf("comparison = %+v, want the root project and ui reached", got)
	}
	unknown := &rootRefusingShares{fakeShares{whole: []string{"libs/ui"}, reason: "an unknown member"}}
	got = compareShares(root, "@fixture/ts", "bun.lock", []string{".", "apps/web", "libs/ui"}, unknown, base)
	if !reflect.DeepEqual(got.Reached, []string{".", "libs/ui"}) || got.Whole != 2 || got.WholeReason != "an unknown member" {
		t.Fatalf("comparison = %+v, want the extension's reason first", got)
	}
	unknown.whole = []string{"apps/web", "libs/ui"}
	if got := compareShares(root, "@fixture/ts", "bun.lock", []string{".", "apps/web", "libs/ui"}, unknown, base); got.Reason != "an unknown member" {
		t.Fatalf("comparison = %+v, want every project kept for the extension's reason", got)
	}
	alone := compareShares(root, "@fixture/ts", "bun.lock", []string{"."}, source, base)
	if alone.Reason != "the workspace root project reads the whole file" {
		t.Fatalf("root project alone = %+v, want it kept for that reason", alone)
	}
}

// Core owns putnami.workspace.json: an include removed keeps every project
// that watches it, since a project it held leaves the graph its dependents
// read, and an include added is compared by the shares.
func TestRootFileChange_AnIncludeRemovedKeepsEveryWatcher(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-project-without-a-share-on-either-side-is-selected-and-the-run-says-why")
	root := t.TempDir()
	document := filepath.Join(root, wsproto.WorkspaceConfigFilename)
	before := `{"name":"w","includes":["apps/web","libs/ui"]}`
	for name, tc := range map[string]struct {
		tree string
		kept bool
	}{
		"an include removed":     {tree: `{"name":"w","includes":["apps/web"]}`, kept: true},
		"an include added":       {tree: `{"name":"w","includes":["apps/web","libs/ui","apps/api"]}`},
		"includes reordered":     {tree: `{"includes":["libs/ui","apps/web"],"name":"w"}`},
		"includes not a list":    {tree: `{"name":"w","includes":"apps"}`, kept: true},
		"a document that is cut": {tree: `{"name":`, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(document, []byte(tc.tree), 0o644); err != nil {
				t.Fatal(err)
			}
			got := compareShares(root, "@fixture/ts", wsproto.WorkspaceConfigFilename, []string{"apps/web", "libs/ui"},
				&fakeShares{}, func(string) ([]byte, bool, error) { return []byte(before), true, nil })
			if kept := got.Reason != ""; kept != tc.kept {
				t.Fatalf("comparison = %+v, want every project kept %t", got, tc.kept)
			}
		})
	}
}
