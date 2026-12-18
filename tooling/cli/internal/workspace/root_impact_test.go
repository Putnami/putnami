package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// fakeRootImpact answers every file of a request with the same projects, or
// with reason, or fails with err, and records the requests it got.
type fakeRootImpact struct {
	reached  []string
	reason   string
	err      error
	requests []wsproto.RootImpactRequest
}

func (f *fakeRootImpact) CompareRootFiles(request wsproto.RootImpactRequest) (wsproto.RootImpactResult, error) {
	f.requests = append(f.requests, request)
	if f.err != nil {
		return wsproto.RootImpactResult{}, f.err
	}
	result := wsproto.RootImpactResult{Version: 1, Extension: request.Extension}
	for _, file := range request.Files {
		answer := wsproto.RootImpactAnswer{Path: file.Path, Unattributed: f.reason}
		if f.reason == "" {
			for _, project := range file.Projects {
				for _, reached := range f.reached {
					if project == reached {
						answer.Projects = append(answer.Projects, project)
					}
				}
			}
		}
		result.Files = append(result.Files, answer)
	}
	return result, nil
}

// rootImpactWorkspace is web, admin and ui, web depending on ui, in a Git
// repository whose base commit holds a bun.lock and package.json; the tree
// changes both. @fixture/ts watches bun.lock and package.json for all three,
// @fixture/other watches package.json for admin.
func rootImpactWorkspace(t *testing.T) (*workspacemodel.Workspace, []wsproto.ProbeResult) {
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

func selectWithComparer(t *testing.T, ws *workspacemodel.Workspace, recorded []wsproto.ProbeResult, comparers ...RootImpactComparer) ImpactedSelection {
	t.Helper()
	selection, err := ImpactedSelectionWithOptions(ws, "main", ImpactedSelectionOptions{
		CompareRootFiles: func(diffBase string, files []string) RootFileImpact {
			return CompareRootFiles(ws, recorded, comparers, files, func(path string) ([]byte, bool, error) {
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

// A provider that attributes the change to ui selects ui and its dependent
// web; admin, which only the provider watches bun.lock for, leaves the
// selection for bun.lock. package.json, which another provider also watches
// for admin without comparing it, keeps admin.
func TestRootFileChange_SelectsOnlyTheProjectsItsProvidersAttribute(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-root-file-change-selects-only-the-projects-its-providers-attribute")
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-provider-that-does-not-compare-a-root-file-keeps-every-project")
	ws, recorded := rootImpactWorkspace(t)
	provider := &fakeRootImpact{reached: []string{"packages/ui"}}
	selection := selectWithComparer(t, ws, recorded, RootImpactComparer{
		Extension: "@fixture/ts", Files: []string{"bun.lock", "package.json"}, Provider: provider,
	})

	if got, want := rootSelectedIDs(selection), []string{"/apps/admin", "/apps/web", "/packages/ui"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("selected %v, want %v", got, want)
	}
	for _, seed := range selection.TraceRecord().Seeds {
		if seed.Project == "/apps/admin" && seed.File == "bun.lock" {
			t.Errorf("admin kept its bun.lock claim, which the provider proved unreached: %+v", seed)
		}
		if seed.Project == "/apps/web" && seed.Kind == string(workspacemodel.ImpactSeedRootWatchedFile) {
			t.Errorf("web kept a root-watched claim: %+v; it is reached from ui only", seed)
		}
	}
	if len(provider.requests) != 1 {
		t.Fatalf("the provider was asked %d times, want once for both files", len(provider.requests))
	}
	request := provider.requests[0]
	if len(request.Files) != 2 || request.Files[0].Path != "bun.lock" || string(request.Files[0].Base) != "base of bun.lock" ||
		!reflect.DeepEqual(request.Files[0].Projects, []string{"apps/admin", "apps/web", "packages/ui"}) {
		t.Fatalf("request = %+v", request)
	}
	got := strings.Join(selection.RootFileComparisonsExplanation(), "\n")
	for _, want := range []string{
		"  --impacted: bun.lock changed: @fixture/ts attributes the change to 1 of the 3 project(s) it watches it for.",
		"  --impacted: package.json changed: @fixture/other keeps the 1 project(s) it watches it for (it does not compare this file); " +
			"@fixture/ts attributes the change to 1 of the 3 project(s) it watches it for.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("explanation lacks %q:\n%s", want, got)
		}
	}
	if record := selection.TraceRecord(); len(record.RootFileComparisons) != 3 {
		t.Errorf("trace record holds %d root-file comparisons, want 3: %+v", len(record.RootFileComparisons), record.RootFileComparisons)
	}
}

// An unattributed answer, or a provider that fails, keeps every project it
// watches the file for, and the selection says why.
func TestRootFileChange_UnattributedKeepsEveryProjectAndSaysSo(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"an-unattributed-root-file-change-keeps-every-project-and-says-so")
	for name, tc := range map[string]struct {
		provider *fakeRootImpact
		reason   string
	}{
		"unattributed": {&fakeRootImpact{reason: `package.json: member "pnpm" changed`}, `package.json: member "pnpm" changed`},
		"failed":       {&fakeRootImpact{err: errors.New("exit status 2")}, "it did not answer: exit status 2"},
		"unreadable":   {&fakeRootImpact{}, "its version at the diff base cannot be read: bad object"},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "unreadable" {
				unreadableBase = "bun.lock"
				t.Cleanup(func() { unreadableBase = "" })
			}
			ws, recorded := rootImpactWorkspace(t)
			selection := selectWithComparer(t, ws, recorded, RootImpactComparer{
				Extension: "@fixture/ts", Files: []string{"bun.lock", "package.json"}, Provider: tc.provider,
			})
			if got := rootSelectedIDs(selection); len(got) != 3 {
				t.Fatalf("selected %v, want every project", got)
			}
			kept := false
			for _, seed := range selection.TraceRecord().Seeds {
				kept = kept || (seed.Project == "/apps/web" && seed.File == "bun.lock")
			}
			if !kept {
				t.Fatal("web lost its bun.lock claim to an answer that attributed nothing")
			}
			want := "  --impacted: bun.lock changed: @fixture/ts keeps the 3 project(s) it watches it for (" + tc.reason + ")."
			if got := strings.Join(selection.RootFileComparisonsExplanation(), "\n"); !strings.Contains(got, want) {
				t.Errorf("explanation lacks %q:\n%s", want, got)
			}
		})
	}
}

// Without a comparer, or without a recorded probe answer, every watcher
// stays and nothing is said.
func TestRootFileChange_NoComparerKeepsEveryProject(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-provider-that-does-not-compare-a-root-file-keeps-every-project")
	ws, recorded := rootImpactWorkspace(t)
	for name, selection := range map[string]ImpactedSelection{
		"no comparer":     selectWithComparer(t, ws, recorded),
		"no probe answer": selectWithComparer(t, ws, nil, RootImpactComparer{Extension: "@fixture/ts", Files: []string{"bun.lock"}, Provider: &fakeRootImpact{}}),
		"file not listed": selectWithComparer(t, ws, recorded, RootImpactComparer{Extension: "@fixture/ts", Files: []string{"yarn.lock"}, Provider: &fakeRootImpact{}}),
	} {
		if got := rootSelectedIDs(selection); len(got) != 3 {
			t.Errorf("%s: selected %v, want every project", name, got)
		}
		if lines := selection.RootFileComparisonsExplanation(); len(lines) != 0 {
			t.Errorf("%s: explained %q, want nothing", name, lines)
		}
	}
}
