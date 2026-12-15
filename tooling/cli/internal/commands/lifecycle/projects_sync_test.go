package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

func writeProjectFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestPartitionByScope(t *testing.T) {
	scopes := []string{"a", "a/b"} // longest match must win
	paths := []string{"a/b/proj1", "a/proj2", "root/proj3"}

	scopeMap, root := partitionByScope(scopes, paths)

	if got := scopeMap["a/b"]; len(got) != 1 || got[0] != "proj1" {
		t.Errorf("scope a/b = %v, want [proj1]", got)
	}
	if got := scopeMap["a"]; len(got) != 1 || got[0] != "proj2" {
		t.Errorf("scope a = %v, want [proj2]", got)
	}
	if len(root) != 1 || root[0] != "root/proj3" {
		t.Errorf("root = %v, want [root/proj3]", root)
	}
}

func TestUpdateScopeProjects_AddRemove(t *testing.T) {
	ws := t.TempDir()
	scopeCfg := filepath.Join(ws, "scope1", "putnami.json")
	writeProjectFile(t, scopeCfg, `{"includes":["a","b"]}`)

	if err := updateScopeProjects(ws, "scope1", []string{"c"}, []string{"a"}); err != nil {
		t.Fatalf("updateScopeProjects: %v", err)
	}

	got := readText(t, scopeCfg)
	if !strings.Contains(got, `"b"`) || !strings.Contains(got, `"c"`) {
		t.Errorf("expected includes to contain b and c:\n%s", got)
	}
	if strings.Contains(got, `"a"`) {
		t.Errorf("expected 'a' to be removed:\n%s", got)
	}
}

func TestProjectsSync_AddsDiscoveredProjects(t *testing.T) {
	ws := t.TempDir()
	wsCfg := filepath.Join(ws, "putnami.workspace.json")
	writeProjectFile(t, wsCfg, `{"includes":[]}`)
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a"}`)
	writeProjectFile(t, filepath.Join(ws, "svc-b", "putnami.json"), `{"name":"svc-b"}`)

	cfg := wsproto.Load(ws)
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}

	got := readText(t, wsCfg)
	if !strings.Contains(got, "svc-a") || !strings.Contains(got, "svc-b") {
		t.Errorf("workspace config not updated with discovered projects:\n%s", got)
	}
}

func TestProjectsSync_DryRunWritesNothing(t *testing.T) {
	ws := t.TempDir()
	wsCfg := filepath.Join(ws, "putnami.workspace.json")
	writeProjectFile(t, wsCfg, `{"includes":[]}`)
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a"}`)

	before := readText(t, wsCfg)
	cfg := wsproto.Load(ws)
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, true, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync dry-run: %v", err)
	}

	if after := readText(t, wsCfg); after != before {
		t.Errorf("dry-run must not modify the workspace config:\nbefore=%q\nafter=%q", before, after)
	}
}

func TestProjectsSync_AddsNewProjectToScopeConfig(t *testing.T) {
	ws := t.TempDir()
	// Root workspace includes an autonomous scope.
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":["myscope"]}`)
	// Scope config already declares one project.
	scopeCfg := filepath.Join(ws, "myscope", "putnami.json")
	writeProjectFile(t, scopeCfg, `{"includes":["existing"]}`)
	writeProjectFile(t, filepath.Join(ws, "myscope", "existing", "putnami.json"), `{"name":"existing"}`)
	// A new project on disk under the scope, not yet declared.
	writeProjectFile(t, filepath.Join(ws, "myscope", "newproj", "putnami.json"), `{"name":"newproj"}`)

	cfg := wsproto.Load(ws)
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}

	got := readText(t, scopeCfg)
	if !strings.Contains(got, "newproj") {
		t.Errorf("new project should be added to the scope config:\n%s", got)
	}
	if !strings.Contains(got, "existing") {
		t.Errorf("existing scope entry should be preserved:\n%s", got)
	}
}

func TestProjectsSync_PreservesTransparentGroupFolderPaths(t *testing.T) {
	ws := t.TempDir()
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":["identity"]}`)
	scopeCfg := filepath.Join(ws, "identity", "putnami.json")
	writeProjectFile(t, scopeCfg, `{"includes":["(libs)/identity-client"]}`)
	writeProjectFile(t, filepath.Join(ws, "identity", "(libs)", "identity-client", "putnami.json"), `{"name":"identity-client"}`)
	writeProjectFile(t, filepath.Join(ws, "identity", "(workloads)", "auth-server", "putnami.json"), `{"name":"auth-server"}`)

	cfg := wsproto.Load(ws)
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}

	if got := readText(t, scopeCfg); !strings.Contains(got, `"(workloads)/auth-server"`) {
		t.Errorf("scope config must keep the physical grouped path:\n%s", got)
	}
}

// replaceClosureWorkspace builds a workspace already in membership sync whose
// go.work member `moda` is a local extension missing the replace for its
// workspace dependency `modb`.
func replaceClosureWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":["moda","modb"]}`)
	writeProjectFile(t, filepath.Join(ws, "go.work"), "go 1.26\n\nuse (\n\t./moda\n\t./modb\n)\n")
	writeProjectFile(t, filepath.Join(ws, "moda", "go.mod"), "module example.com/a\n\ngo 1.26\n\nrequire example.com/b v0.0.0\n")
	writeProjectFile(t, filepath.Join(ws, "moda", "putnami.json"), `{"name":"@fixture/moda"}`)
	writeProjectFile(t, filepath.Join(ws, "moda", "putnami.extension.json"), `{
  "name": "@fixture/moda",
  "version": "0.1.0",
  "cliContract": 4,
  "workspace": { "markers": ["go.mod"], "inputs": ["go.mod"], "syncTask": "workspace-sync-exec" },
  "commands": {
    "workspace-sync": {
      "description": "Synchronize native workspace state.",
      "visibility": "internal",
      "run": [{ "id": "workspace-sync", "task": "workspace-sync-exec" }]
    }
  },
  "tasks": { "workspace-sync-exec": { "kind": "command", "command": "echo", "cache": false } }
}`)
	writeProjectFile(t, filepath.Join(ws, "modb", "go.mod"), "module example.com/b\n\ngo 1.26\n")
	writeProjectFile(t, filepath.Join(ws, "modb", "putnami.json"), `{"name":"@fixture/modb"}`)
	workspace.InvalidateLoadCache(ws)
	t.Cleanup(func() { workspace.InvalidateLoadCache(ws) })
	return ws
}

// syncJobEnv accepts every workspace job the sync hands to an extension. The
// fixture's sync task has no real runtime, and what these tests assert is what
// CORE did, not what an extension would have.
func syncJobEnv() LifecycleEnv {
	return LifecycleEnv{Out: os.Stdout, RunJob: func(context.Context, WorkspaceJobRequest) (WorkspaceJobResult, error) {
		return WorkspaceJobResult{Outcome: WorkspaceJobOK}, nil
	}}
}

// The core writes no go.mod, not even the one of a local extension whose
// runtime it prepares: that extension's own prepare completes the replace
// closure when it builds, and its sync task maintains the closure. A dry run
// leaves the file alone too.
func TestProjectsSync_WritesNoGoMod(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		ws := replaceClosureWorkspace(t)
		goMod := filepath.Join(ws, "moda", "go.mod")
		before := readText(t, goMod)

		if err := ProjectsSync(context.Background(), ws, wsproto.Load(ws),
			[]string{"--skip-install"}, dryRun, syncJobEnv()); err != nil {
			t.Fatalf("ProjectsSync (dry run %t): %v", dryRun, err)
		}

		if after := readText(t, goMod); after != before {
			t.Errorf("ProjectsSync (dry run %t) rewrote the extension's go.mod:\n%s", dryRun, after)
		}
	}
}

func TestProjectsSync_InSyncIsNoOp(t *testing.T) {
	ws := t.TempDir()
	wsCfg := filepath.Join(ws, "putnami.workspace.json")
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a"}`)
	writeProjectFile(t, wsCfg, `{"includes":["svc-a"]}`)

	cfg := wsproto.Load(ws)
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}

	if got := readText(t, wsCfg); !strings.Contains(got, "svc-a") {
		t.Errorf("already-declared project should remain in config:\n%s", got)
	}
}

// `projects sync` is the full scan, so it is where the digest-authoritative
// workspace snapshot is (re)written. The snapshot must describe the
// tree the sync just reconciled.
func TestProjectsSync_WritesWorkspaceSnapshot(t *testing.T) {
	ws := t.TempDir()
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":[]}`)
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a"}`)

	cfg := wsproto.Load(ws)
	workspace.InvalidateLoadCache(ws)
	t.Cleanup(func() { workspace.InvalidateLoadCache(ws) })
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}

	snapshot, err := workspace.LoadSnapshot(ws)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if snapshot == nil {
		t.Fatal("projects sync did not write .putnami/workspace-index.json")
	}
	if len(snapshot.Projects) == 0 || snapshot.IdentityDigest == "" {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if verdict := snapshot.Validate(ws); !verdict.Valid {
		t.Errorf("the snapshot a sync just wrote is invalid: %+v", verdict)
	}
}

// Under --dry-run nothing is persisted, including the snapshot: a speculative
// run must not become the workspace's recorded identity.
func TestProjectsSync_DryRunWritesNoSnapshot(t *testing.T) {
	ws := t.TempDir()
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":[]}`)
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a"}`)

	cfg := wsproto.Load(ws)
	workspace.InvalidateLoadCache(ws)
	t.Cleanup(func() { workspace.InvalidateLoadCache(ws) })
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, true, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync dry-run: %v", err)
	}

	if _, err := os.Stat(workspace.SnapshotPath(ws)); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote the workspace snapshot (stat err = %v)", err)
	}
}

// A sync that changes nothing must not rewrite the snapshot: the persisted
// identity plus a content re-hash of the recorded metadata inputs already says
// it holds. Proven by pinning the file's modification time and observing that
// the second sync leaves it alone.
func TestProjectsSync_UnchangedTreeDoesNotRewriteSnapshot(t *testing.T) {
	ws := t.TempDir()
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":[]}`)
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a"}`)

	cfg := wsproto.Load(ws)
	workspace.InvalidateLoadCache(ws)
	t.Cleanup(func() { workspace.InvalidateLoadCache(ws) })
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("first sync: %v", err)
	}

	snapshotFile := workspace.SnapshotPath(ws)
	pinned := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(snapshotFile, pinned, pinned); err != nil {
		t.Fatal(err)
	}

	if err := ProjectsSync(context.Background(), ws, wsproto.Load(ws), []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	info, err := os.Stat(snapshotFile)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(pinned) {
		t.Errorf("an unchanged tree rewrote the snapshot (mtime %v, want %v)", info.ModTime(), pinned)
	}

	// A metadata change must bring the write back.
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a","tags":["go","extra"]}`)
	if err := ProjectsSync(context.Background(), ws, wsproto.Load(ws), []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("third sync: %v", err)
	}
	info, err = os.Stat(snapshotFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Equal(pinned) {
		t.Error("a metadata change did not refresh the snapshot")
	}
}

func TestProjectsSync_NamesByPathOnlyTheMembersWhoseNamesCollide(t *testing.T) {
	ws := t.TempDir()
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":["apps","services"]}`)
	writeProjectFile(t, filepath.Join(ws, "apps", "putnami.json"), `{"includes":[],"publishConfig":{"npm":{"namePattern":"@acme/app-{name}"}}}`)
	writeProjectFile(t, filepath.Join(ws, "services", "putnami.json"), `{"includes":[],"publishConfig":{"npm":{"namePattern":"@acme/svc-{name}"}}}`)
	writeProjectFile(t, filepath.Join(ws, "apps", "api", "putnami.json"), `{}`)
	writeProjectFile(t, filepath.Join(ws, "services", "api", "putnami.json"), `{}`)
	writeProjectFile(t, filepath.Join(ws, "libs", "foo", "putnami.json"), `{}`)
	writeProjectFile(t, filepath.Join(ws, "tools", "foo", "putnami.json"), `{}`)

	cfg := wsproto.Load(ws)
	if err := ProjectsSync(context.Background(), ws, cfg, []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}
	for _, member := range []string{"libs/foo", "tools/foo"} {
		if got := readText(t, filepath.Join(ws, member, "putnami.json")); !strings.Contains(got, `"name": "`+member+`"`) {
			t.Errorf("%s is named by its path: %s", member, got)
		}
	}
	for _, member := range []string{"apps/api", "services/api"} {
		if got := readText(t, filepath.Join(ws, member, "putnami.json")); strings.Contains(got, `"name"`) {
			t.Errorf("%s resolves through its scope and keeps no written name: %s", member, got)
		}
	}
}

// sourceNameProvider answers a probe with the names it was given.
type sourceNameProvider struct {
	names map[string]string
	err   error
}

func (p *sourceNameProvider) Name() string { return "@test/names" }

func (p *sourceNameProvider) Probe(request wsproto.ProbeRequest) (wsproto.ProbeResult, error) {
	if p.err != nil {
		return wsproto.ProbeResult{}, p.err
	}
	result := wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: p.Name()}
	for _, path := range request.Paths {
		result.Projects = append(result.Projects, wsproto.ProbeProject{Path: path, SourceName: p.names[path]})
	}
	return result, nil
}

func TestNameCollidingMembers_WritesTheProviderNameAndOtherwiseThePath(t *testing.T) {
	cases := []struct {
		name     string
		added    []string
		provider *sourceNameProvider
		want     map[string]string
	}{
		{
			name:     "a provider name wins and a member without one takes its path",
			added:    []string{"apps/foo", "libs/foo"},
			provider: &sourceNameProvider{names: map[string]string{"apps/foo": "@acme/foo-app"}},
			want:     map[string]string{"apps/foo": "@acme/foo-app", "libs/foo": "libs/foo"},
		},
		{
			name:     "a failed probe names by path",
			added:    []string{"apps/foo", "libs/foo"},
			provider: &sourceNameProvider{err: errors.New("boom")},
			want:     map[string]string{"apps/foo": "apps/foo", "libs/foo": "libs/foo"},
		},
		{
			name:     "two members that report one name take their paths",
			added:    []string{"apps/foo", "libs/foo"},
			provider: &sourceNameProvider{names: map[string]string{"apps/foo": "@acme/foo", "libs/foo": "@acme/foo"}},
			want:     map[string]string{"apps/foo": "apps/foo", "libs/foo": "libs/foo"},
		},
		{
			name:     "a reported name that another project resolves to is refused",
			added:    []string{"apps/foo"},
			provider: &sourceNameProvider{names: map[string]string{"apps/foo": "foo"}},
			want:     map[string]string{"apps/foo": "apps/foo"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := collidingWorkspace(t)
			providers := []workspace.ProviderBinding{{Provider: tc.provider}}
			if err := nameCollidingMembers(ws, tc.added, providers); err != nil {
				t.Fatalf("nameCollidingMembers: %v", err)
			}
			for member, name := range tc.want {
				if got := readText(t, filepath.Join(ws, member, "putnami.json")); !strings.Contains(got, `"name": "`+name+`"`) {
					t.Errorf("%s is named %s: %s", member, name, got)
				}
			}
			if _, err := workspace.Load(ws); err != nil {
				t.Errorf("the workspace loads with no provider view: %v", err)
			}
		})
	}
}

func TestSyncRuntimeResolver_AnswersForAWorkspaceWhoseMembersCollide(t *testing.T) {
	ws := collidingWorkspace(t)
	ext := &extensionmodel.ExtensionDescription{Name: "@test/names"}
	_, err := syncRuntimeResolver(context.Background(), ws, ext)()
	var duplicates *workspacemodel.DuplicateNamesError
	if errors.As(err, &duplicates) {
		t.Fatalf("the resolver stops on the names it is called to settle: %v", err)
	}
}

func TestNameCollidingMembers_APathReportedByAnotherMemberIsRefused(t *testing.T) {
	ws := workspaceWithMembers(t, "apps/foo", "libs/foo", "tools/foo")
	provider := &sourceNameProvider{names: map[string]string{
		"apps/foo":  "@acme/foo",
		"libs/foo":  "@acme/foo",
		"tools/foo": "apps/foo",
	}}
	added := []string{"apps/foo", "libs/foo", "tools/foo"}
	if err := nameCollidingMembers(ws, added, []workspace.ProviderBinding{{Provider: provider}}); err != nil {
		t.Fatalf("nameCollidingMembers: %v", err)
	}
	for _, member := range added {
		if got := readText(t, filepath.Join(ws, member, "putnami.json")); !strings.Contains(got, `"name": "`+member+`"`) {
			t.Errorf("%s is named by its path: %s", member, got)
		}
	}
	if _, err := workspace.Load(ws); err != nil {
		t.Errorf("the workspace loads with no provider view: %v", err)
	}
}

func TestNameCollidingMembers_KeepsAStatedName(t *testing.T) {
	ws := workspaceWithMembers(t, "apps/foo", "libs/foo")
	stated := `{"name":"foo"}`
	writeProjectFile(t, filepath.Join(ws, "apps", "foo", "putnami.json"), stated)
	provider := &sourceNameProvider{names: map[string]string{"libs/foo": "foo"}}
	added := []string{"apps/foo", "libs/foo"}
	if err := nameCollidingMembers(ws, added, []workspace.ProviderBinding{{Provider: provider}}); err != nil {
		t.Fatalf("nameCollidingMembers: %v", err)
	}
	if got := readText(t, filepath.Join(ws, "apps", "foo", "putnami.json")); got != stated {
		t.Errorf("apps/foo keeps its file: %s", got)
	}
	if got := readText(t, filepath.Join(ws, "libs", "foo", "putnami.json")); !strings.Contains(got, `"name": "libs/foo"`) {
		t.Errorf("libs/foo is named by its path: %s", got)
	}
}

func TestNameCollidingMembers_StopsWhenAStatedNameEqualsAPath(t *testing.T) {
	ws := workspaceWithMembers(t, "apps/foo", "libs/foo", "tools/foo")
	stated := `{"name":"apps/foo"}`
	writeProjectFile(t, filepath.Join(ws, "tools", "foo", "putnami.json"), stated)
	added := []string{"apps/foo", "libs/foo", "tools/foo"}
	if err := nameCollidingMembers(ws, added, nil); err != nil {
		t.Fatalf("nameCollidingMembers: %v", err)
	}
	if got := readText(t, filepath.Join(ws, "tools", "foo", "putnami.json")); got != stated {
		t.Errorf("tools/foo keeps its file: %s", got)
	}
}

// collidingWorkspace has two members that resolve to the name foo.
func collidingWorkspace(t *testing.T) string {
	t.Helper()
	return workspaceWithMembers(t, "apps/foo", "libs/foo")
}

func workspaceWithMembers(t *testing.T, members ...string) string {
	t.Helper()
	ws := t.TempDir()
	writeProjectFile(t, filepath.Join(ws, "putnami.workspace.json"), `{"includes":["`+strings.Join(members, `","`)+`"]}`)
	for _, member := range members {
		writeProjectFile(t, filepath.Join(ws, filepath.FromSlash(member), "putnami.json"), `{}`)
	}
	t.Cleanup(func() { workspace.InvalidateLoadCache(ws) })
	return ws
}

// The sync rewrites a putnami.json without HTML escaping: a command holding
// "&&", "<" and ">" keeps those bytes, where json.MarshalIndent would write
// "&", "<" and ">".
func TestProjectsSync_RewritesAConfigWithoutEscapingHTML(t *testing.T) {
	const command = `"run": "a && b < in > out"`
	ws := t.TempDir()
	scopeCfg := filepath.Join(ws, "scope1", "putnami.json")
	writeProjectFile(t, scopeCfg, `{"includes":["a"],"options":{`+command+`}}`)
	if err := updateScopeProjects(ws, "scope1", []string{"b"}, nil); err != nil {
		t.Fatalf("updateScopeProjects: %v", err)
	}
	member := filepath.Join(ws, "libs", "foo", "putnami.json")
	writeProjectFile(t, member, `{"options":{`+command+`}}`)
	if _, err := nameMember(ws, "libs/foo", "libs/foo", false); err != nil {
		t.Fatalf("nameMember: %v", err)
	}
	for _, file := range []string{scopeCfg, member} {
		if got := readText(t, file); !strings.Contains(got, command) {
			t.Errorf("%s =\n%s\nwant it to hold %s", file, got, command)
		}
	}
}

// A formatted putnami.workspace.json whose content the sync leaves equal
// keeps its bytes, and a new member changes its includes line alone.
func TestProjectsSync_KeepsTheLayoutOfAFormattedWorkspaceConfig(t *testing.T) {
	ws := t.TempDir()
	wsCfg := filepath.Join(ws, "putnami.workspace.json")
	writeProjectFile(t, filepath.Join(ws, "svc-a", "putnami.json"), `{"name":"svc-a"}`)
	formatted := "{\n" +
		"\t\"name\": \"demo\",\n" +
		"\t\"extensions\": [\"@putnami/go\"],\n" +
		"\t\"includes\": [\"svc-a\"]\n" +
		"}\n"
	writeProjectFile(t, wsCfg, formatted)

	if err := ProjectsSync(context.Background(), ws, wsproto.Load(ws), []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}
	if got := readText(t, wsCfg); got != formatted {
		t.Fatalf("an unchanged sync rewrote putnami.workspace.json:\n%s\nwant it kept as formatted:\n%s", got, formatted)
	}

	writeProjectFile(t, filepath.Join(ws, "svc-b", "putnami.json"), `{"name":"svc-b"}`)
	if err := ProjectsSync(context.Background(), ws, wsproto.Load(ws), []string{"--skip-install"}, false, LifecycleEnv{}); err != nil {
		t.Fatalf("ProjectsSync: %v", err)
	}
	want := strings.Replace(formatted, `["svc-a"]`, `["svc-a", "svc-b"]`, 1)
	if got := readText(t, wsCfg); got != want {
		t.Errorf("putnami.workspace.json =\n%s\nwant only its includes line changed:\n%s", got, want)
	}
}
