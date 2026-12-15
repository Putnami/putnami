package workspace

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// toolchainGoManifest is an installed Go extension whose compile and test
// tasks declare the Go toolchain and whose describe task declares none.
const toolchainGoManifest = `{
  "name": "@fixture/go",
  "version": "1.0.0",
  "runtime": {
    "executable": "bin/putnami-go",
    "toolchains": {"go": {"lock": "go", "candidates": [{"from": "path", "path": "go"}], "probe": {"args": ["version"], "expect": "go{version}"}}}
  },
  "commands": {
    "build": {"run": [
      {"id": "describe", "task": "go-describe"},
      {"id": "compile", "task": "go-compile", "dependsOn": ["describe"]}
    ]},
    "test": {"run": [{"id": "test", "task": "go-test"}]}
  },
  "tasks": {
    "go-describe": {"kind": "exec", "command": "{extensionRuntime}", "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}},
    "go-compile": {"kind": "exec", "command": "{extensionRuntime}", "toolchains": ["go"], "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}},
    "go-test": {"kind": "exec", "command": "{extensionRuntime}", "toolchains": ["go"], "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}}
  }
}
`

// toolchainTSManifest is an installed TypeScript extension every task of
// which runs Bun, through its runtime's runToolchains.
const toolchainTSManifest = `{
  "name": "@fixture/typescript",
  "version": "1.0.0",
  "runtime": {
    "executable": "bin/putnami-ts",
    "toolchains": {"bun": {"lock": "bun", "candidates": [{"from": "path", "path": "bun"}], "probe": {"args": ["--version"], "expect": "{version}"}}},
    "runToolchains": ["bun"]
  },
  "commands": {
    "build": {"run": [{"id": "bundle", "task": "ts-bundle"}]}
  },
  "tasks": {
    "ts-bundle": {"kind": "exec", "command": "{extensionRuntime}", "inputs": {"sources": {"from": "project", "files": ["**/*.ts"]}}}
  }
}
`

// toolchainExtManifest is an in-workspace extension whose runtime is
// prepared with the Go toolchain, and whose task declares none.
const toolchainExtManifest = `{
  "name": "@fixture/ext",
  "version": "1.0.0",
  "runtime": {
    "executable": "bin/ext",
    "toolchains": {"go": {"lock": "go", "candidates": [{"from": "path", "path": "go"}], "probe": {"args": ["version"], "expect": "go{version}"}}},
    "prepare": {"command": "go", "inputs": ["**/*.go"], "toolchains": ["go"]}
  },
  "commands": {
    "check": {"run": [{"id": "check", "task": "ext-check"}]}
  },
  "tasks": {
    "ext-check": {"kind": "exec", "command": "{extensionRuntime}", "inputs": {"sources": {"from": "project", "files": ["**/*.go"]}}}
  }
}
`

// toolchainPin is a version 5 lock entry: the archive of this host and of
// one other platform, each with its integrity.
type toolchainPin struct {
	version, host, other string
}

func (p toolchainPin) entry(name string) lockfile.LockEntry {
	hostPlatform := runtime.GOOS + "/" + runtime.GOARCH
	otherPlatform := "windows/arm64"
	if hostPlatform == otherPlatform {
		otherPlatform = "linux/amd64"
	}
	archive := func(platform string) lockfile.LockArchive {
		return lockfile.LockArchive{
			URL:        "https://example.test/" + name + "-" + p.version + "-" + strings.ReplaceAll(platform, "/", "-") + ".tar.gz",
			Format:     "tar.gz",
			Executable: name + "/bin/" + name,
		}
	}
	return lockfile.LockEntry{
		Version:     p.version,
		Archives:    map[string]lockfile.LockArchive{hostPlatform: archive(hostPlatform), otherPlatform: archive(otherPlatform)},
		Integrities: map[string]string{hostPlatform: p.host, otherPlatform: p.other},
	}
}

func digestOf(char string) string { return strings.Repeat(char, 64) }

// toolchainLock is a lock that pins the fixture extensions and the
// toolchains given.
func toolchainLock(t *testing.T, pins map[string]toolchainPin) string {
	t.Helper()
	lock := &lockfile.LockFile{
		Version:    5,
		Toolchains: make(map[string]lockfile.LockEntry, len(pins)),
		Extensions: map[string]lockfile.LockEntry{
			"@fixture/go":         {Version: "1.0.0"},
			"@fixture/typescript": {Version: "1.0.0"},
		},
		Templates: map[string]lockfile.LockEntry{},
	}
	for name, pin := range pins {
		lock.Toolchains[name] = pin.entry(name)
	}
	data, err := lockfile.MarshalLockFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

var (
	go1261  = toolchainPin{version: "1.26.1", host: digestOf("a"), other: digestOf("b")}
	go1262  = toolchainPin{version: "1.26.2", host: digestOf("c"), other: digestOf("d")}
	bun145  = toolchainPin{version: "1.4.5", host: digestOf("e"), other: digestOf("f")}
	bun146  = toolchainPin{version: "1.4.6", host: digestOf("1"), other: digestOf("2")}
	node22  = toolchainPin{version: "22.1.0", host: digestOf("3"), other: digestOf("4")}
	node24  = toolchainPin{version: "24.0.0", host: digestOf("5"), other: digestOf("6")}
	go1261b = toolchainPin{version: "1.26.1", host: digestOf("a"), other: digestOf("9")}
)

// selectToolchainMove commits a workspace whose lock is base, writes head in
// the working tree, and selects against main with the toolchain comparison
// of a run. A Go service depends on a Go library, a web project runs
// TypeScript, a mixed project runs both, and an in-workspace extension
// prepared with Go serves one more project.
func selectToolchainMove(t *testing.T, base, head string, foreign bool) ImpactedSelection {
	t.Helper()
	root := t.TempDir()
	gitInitWithBaseline(t, root)
	for _, file := range []string{
		"apps/svc/main.go", "apps/lib/lib.go", "apps/web/main.ts", "apps/mixed/main.go", "apps/mixed/main.ts",
		"tools/ext/main.go", "apps/user/main.go",
	} {
		writeFile(t, filepath.Join(root, file), "// fixture\n")
	}
	if base != "" {
		writeFile(t, filepath.Join(root, "putnami.lock.json"), base)
	}
	runGitForImpact(t, root, "add", "-A")
	runGitForImpact(t, root, "commit", "-m", "fixture")
	writeFile(t, filepath.Join(root, "putnami.lock.json"), head)

	ws := workspacemodel.NewWorkspace(root, nil, []*workspacemodel.Project{
		{ID: "/apps/lib", Name: "lib", Path: "apps/lib", Extensions: []string{"@fixture/go"}},
		{ID: "/apps/svc", Name: "svc", Path: "apps/svc", Dependencies: []string{"lib"}, Extensions: []string{"@fixture/go"}},
		{ID: "/apps/web", Name: "web", Path: "apps/web", Extensions: []string{"@fixture/typescript"}},
		{ID: "/apps/mixed", Name: "mixed", Path: "apps/mixed", Extensions: []string{"@fixture/go", "@fixture/typescript"}},
		{ID: "/tools/ext", Name: "@fixture/ext", Path: "tools/ext", Extensions: []string{"@fixture/go"}},
		{ID: "/apps/user", Name: "user", Path: "apps/user", Extensions: []string{"/tools/ext"}},
	})
	ext := installedFixture(t, toolchainExtManifest)
	ext.Path, ext.RelPath, ext.LocalSource = filepath.Join(root, "tools", "ext"), "tools/ext", true
	extensions := []*extensionmodel.ExtensionDescription{
		installedFixture(t, toolchainGoManifest), installedFixture(t, toolchainTSManifest), ext,
	}
	selection, err := ImpactedSelectionWithOptions(ws, "main", ImpactedSelectionOptions{
		Tasks: NewTaskIndex(ws, extensions, nil),
		CompareToolchains: func(diffBase string) []ToolchainComparison {
			return CompareToolchainPins(ws, extensions, diffBase, foreign, toolchain.MovedRuntimeToolchains)
		},
		CompareRuntimes: func(candidates []string, _ string) []RuntimeComparison {
			answers := make([]RuntimeComparison, 0, len(candidates))
			for _, id := range candidates {
				answers = append(answers, RuntimeComparison{Project: id, Reason: "the prepare toolchains differ"})
			}
			return answers
		},
	})
	if err != nil {
		t.Fatalf("ImpactedSelectionWithOptions: %v", err)
	}
	return selection
}

// scopes maps each selected project to the tasks it runs, "*" for all.
func scopes(selection ImpactedSelection) map[string]string {
	out := make(map[string]string, len(selection.Projects))
	for _, p := range selection.Projects {
		scope := selection.Trace.ScopeOf(p.ID)
		if scope == nil {
			out[p.ID] = "*"
			continue
		}
		out[p.ID] = strings.Join(scope, ",")
	}
	return out
}

func assertScopes(t *testing.T, selection ImpactedSelection, want map[string]string) {
	t.Helper()
	got := scopes(selection)
	if len(got) != len(want) {
		t.Errorf("selected %v, want %v", got, want)
	}
	for id, tasks := range want {
		if got[id] != tasks {
			t.Errorf("%s runs %q, want %q", id, got[id], tasks)
		}
	}
}

// A Go pin move selects the Go tasks that declare the toolchain, where they
// may run, and every task of the in-workspace extension whose runtime is
// prepared with it; the Go describe task, every TypeScript task, the web
// project and the mixed project's TypeScript task stay out.
func TestImpactedSelection_AGoPinMoveSelectsTheTasksThatDeclareGo(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-toolchain-pin-move-selects-the-tasks-that-declare-it")
	selection := selectToolchainMove(t,
		toolchainLock(t, map[string]toolchainPin{"go": go1261, "bun": bun145}),
		toolchainLock(t, map[string]toolchainPin{"go": go1262, "bun": bun145}), false)

	assertScopes(t, selection, map[string]string{
		"/apps/lib":   "build~compile,test~test",
		"/apps/svc":   "build~compile,test~test",
		"/apps/mixed": "build~compile,test~test",
		"/tools/ext":  "build~compile,test~test",
		"/apps/user":  "check~check",
	})
	for id, kind := range map[string]string{"/apps/lib": "@fixture/go", "/apps/user": "@fixture/ext"} {
		seeds := selection.Trace.Seeds[id]
		if len(seeds) != 1 || seeds[0].Kind != "toolchain-pin" || seeds[0].Via != kind || seeds[0].File != "putnami.lock.json" {
			t.Errorf("%s seeds = %+v, want one toolchain-pin seed of %s", id, seeds, kind)
		}
	}
	note := selection.ToolchainComparisonsExplanation()
	for _, want := range []string{"@fixture/go re-keys its tasks that declare go", "@fixture/ext re-keys every task (its runtime is prepared with go)"} {
		if !strings.Contains(note, want) {
			t.Errorf("explanation = %q, want %q", note, want)
		}
	}
	if strings.Contains(note, "@fixture/typescript") {
		t.Errorf("explanation = %q names an extension whose toolchains did not move", note)
	}
}

// A Bun pin move selects the TypeScript tasks, which declare Bun through
// their runtime's runToolchains, and no Go task.
func TestImpactedSelection_ABunPinMoveSelectsTheTasksThatRunBun(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-toolchain-pin-move-selects-the-tasks-that-declare-it")
	selection := selectToolchainMove(t,
		toolchainLock(t, map[string]toolchainPin{"go": go1261, "bun": bun145}),
		toolchainLock(t, map[string]toolchainPin{"go": go1261, "bun": bun146}), false)
	assertScopes(t, selection, map[string]string{
		"/apps/web":   "build~bundle",
		"/apps/mixed": "build~bundle",
	})
}

// A pin move that changes nothing a task declares selects nothing: a
// toolchain no extension declares, and a Go pin whose only change is the
// archive of another platform, which no key of this host holds.
func TestImpactedSelection_AToolchainPinMoveThatChangesNothingATaskDeclaresSelectsNothing(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-toolchain-pin-move-that-changes-nothing-a-task-declares-selects-nothing")
	for name, heads := range map[string][2]map[string]toolchainPin{
		"an undeclared toolchain":       {{"go": go1261, "node": node22}, {"go": go1261, "node": node24}},
		"another platform's archive":    {{"go": go1261, "bun": bun145}, {"go": go1261b, "bun": bun145}},
		"an undeclared toolchain added": {{"go": go1261}, {"go": go1261, "node": node22}},
	} {
		selection := selectToolchainMove(t, toolchainLock(t, heads[0]), toolchainLock(t, heads[1]), false)
		if len(selection.Projects) != 0 {
			t.Errorf("%s: selected %v, want nothing", name, scopes(selection))
		}
		if note := selection.ToolchainComparisonsExplanation(); note != "" {
			t.Errorf("%s: explanation = %q, want none", name, note)
		}
	}
}

// A run another platform executes reads no integrity of this host: there a
// pin whose other archive moved re-keys the tasks that declare it.
func TestImpactedSelection_AForeignRunSelectsTheTasksOfAPinWhoseEntryMoved(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-toolchain-pin-move-selects-the-tasks-that-declare-it")
	selection := selectToolchainMove(t,
		toolchainLock(t, map[string]toolchainPin{"go": go1261, "bun": bun145}),
		toolchainLock(t, map[string]toolchainPin{"go": go1261b, "bun": bun145}), true)
	if got := scopes(selection)["/apps/lib"]; got != "build~compile,test~test" {
		t.Errorf("/apps/lib runs %q, want the Go tasks", got)
	}
	if _, ok := scopes(selection)["/apps/web"]; ok {
		t.Errorf("a foreign run selected the web project: %v", scopes(selection))
	}
}

// A base without a lock pins no toolchain: every task that declares one is
// selected. A base lock that cannot be read counts every alias as moved.
func TestImpactedSelection_AToolchainPinWithoutABaseSelectsEveryTaskThatDeclaresOne(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-toolchain-pin-move-selects-the-tasks-that-declare-it")
	head := toolchainLock(t, map[string]toolchainPin{"go": go1261, "bun": bun145})
	want := map[string]string{
		"/apps/lib":   "build~compile,test~test",
		"/apps/svc":   "build~compile,test~test",
		"/apps/mixed": "build~bundle,build~compile,test~test",
		"/apps/web":   "build~bundle",
		"/tools/ext":  "build~compile,test~test",
		"/apps/user":  "check~check",
	}
	assertScopes(t, selectToolchainMove(t, "", head, false), want)
	unreadable := selectToolchainMove(t, "{not a lock", head, false)
	assertScopes(t, unreadable, want)
	if note := unreadable.ToolchainComparisonsExplanation(); !strings.Contains(note, "read the base lock") {
		t.Errorf("explanation = %q, want the reason", note)
	}
}

// A lock that moves an extension pin and no toolchain asks the toolchain
// comparison, which answers nothing: the toolchain seeds add no task.
func TestCompareToolchainPins_AnswersNothingWithoutAMovement(t *testing.T) {
	if got := CompareToolchainPins(nil, nil, "main", false, toolchain.MovedRuntimeToolchains); got != nil {
		t.Errorf("no workspace: %+v", got)
	}
	ws := workspacemodel.NewWorkspace(t.TempDir(), nil, nil)
	if got := CompareToolchainPins(ws, []*extensionmodel.ExtensionDescription{installedFixture(t, toolchainGoManifest)}, "main", false, nil); got != nil {
		t.Errorf("no movement: %+v", got)
	}
	if got := toolchainSeeds(ws, nil, []ToolchainComparison{{Extension: "@fixture/go", Moved: []string{"go"}}}); len(got) != 0 {
		t.Errorf("no project: %+v", got)
	}
	ws = workspacemodel.NewWorkspace(t.TempDir(), nil, []*workspacemodel.Project{{ID: "/a", Name: "a", Path: "a"}})
	got := toolchainSeeds(ws, nil, []ToolchainComparison{{Extension: "@fixture/go", Moved: []string{"go"}}})
	if len(got) != 1 || len(got[0].Tasks) != 0 || !got[0].Toolchain {
		t.Errorf("without an index a moved toolchain seeds every project whole: %+v", got)
	}
	if !slices.Equal(declaredToolchains(&extensionmodel.ExtensionDescription{}, []string{"b", "a", "b"}), []string{"a", "b"}) {
		t.Error("declaredToolchains does not sort and compact")
	}
}

// A base git cannot read is not a base without a lock: it may have pinned a
// toolchain the tree dropped, so every alias counts as moved.
func TestCompareToolchainPins_ABaseGitCannotReadCountsEveryAliasAsMoved(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-toolchain-pin-move-selects-the-tasks-that-declare-it")
	root := t.TempDir()
	gitInitWithBaseline(t, root)
	writeFile(t, filepath.Join(root, "putnami.lock.json"), toolchainLock(t, map[string]toolchainPin{"go": go1261}))
	ws := workspacemodel.NewWorkspace(root, nil, nil)
	extensions := []*extensionmodel.ExtensionDescription{installedFixture(t, toolchainGoManifest)}
	got := CompareToolchainPins(ws, extensions, strings.Repeat("0", 40), false, toolchain.MovedRuntimeToolchains)
	if len(got) != 1 || !slices.Equal(got[0].Moved, []string{"go"}) || got[0].Reason != "the base lock cannot be read" {
		t.Fatalf("an unreadable base answered %+v, want every alias moved with the reason", got)
	}
	if !recordsNoLock(root, "main") {
		t.Error("a base commit that records no lock was not proved so")
	}
	if recordsNoLock(root, "main:putnami.lock.json") || recordsNoLock(root, strings.Repeat("0", 40)) {
		t.Error("a revision git cannot list was taken for a base without a lock")
	}
}

// Only a local extension inside the workspace keys its tasks on the
// toolchains its runtime is prepared with.
func TestKeysOnPrepareToolchains_OnlyAnExtensionInsideTheWorkspace(t *testing.T) {
	ext := installedFixture(t, toolchainExtManifest)
	if keysOnPrepareToolchains(ext) {
		t.Error("an installed extension keys on its prepare toolchains")
	}
	ext.LocalSource = true
	for relPath, want := range map[string]bool{"": true, ".": true, "tools/ext": true, "../outside/ext": false, "..": false} {
		ext.RelPath = relPath
		if got := keysOnPrepareToolchains(ext); got != want {
			t.Errorf("RelPath %q: %v, want %v", relPath, got, want)
		}
	}
	ext.Runtime = &extensionmodel.RuntimeDefinition{Executable: "bin/ext"}
	ext.RelPath = "tools/ext"
	if keysOnPrepareToolchains(ext) {
		t.Error("an extension that prepares no runtime keys on prepare toolchains")
	}
}
