package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/gittest"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

func writePinFile(t *testing.T, dir, rel, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func pinGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := gittest.Command(root, args...)
	cmd.Env = append(cmd.Env,
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// writePinnedTree lays out an installed tree of @fixture/go at version, with a
// main executable and a codegen entry.
func writePinnedTree(t *testing.T, dir, version, main, codegen string) {
	t.Helper()
	writePinFile(t, dir, extensionmodel.ManifestFilename, fmt.Sprintf(`{"name": "@fixture/go", "version": %q}`+"\n", version), 0o644)
	writePinFile(t, dir, "config/defaults.json", "{}\n", 0o644)
	writePinFile(t, dir, "bin/putnami-go", main, 0o755)
	writePinFile(t, dir, "bin/putnami-go-codegen", codegen, 0o755)
}

func pinnedLockJSON(goVersion, goDigest string) string {
	return fmt.Sprintf(`{"version":5,"cli":{"source":"workspace"},"extensions":{`+
		`"@fixture/go":{"version":%q,"integrities":{%q:%q}},`+
		`"@fixture/typescript":{"version":"1.0.0","integrities":{%q:%q}}},"templates":{}}`+"\n",
		goVersion, lockfile.PlatformKey(runtime.GOOS, runtime.GOARCH), goDigest,
		lockfile.PlatformKey(runtime.GOOS, runtime.GOARCH), "ts-digest")
}

// pinComparisonRepo commits a lock that pins @fixture/go 1.0.0 under
// "base-digest", writes a lock that moves it to 1.1.0 under "head-digest",
// and lays out both installed trees: the head tree as the run loads it, the
// base tree where the admitter finds it.
func pinComparisonRepo(t *testing.T, headCodegen string) (*workspacemodel.Workspace, []*extensionmodel.ExtensionDescription, string, string) {
	t.Helper()
	root := t.TempDir()
	writePinFile(t, root, "putnami.lock.json", pinnedLockJSON("1.0.0", "base-digest"), 0o644)
	for _, args := range [][]string{{"init", "--quiet"}, {"config", "commit.gpgsign", "false"}, {"add", "-A"}, {"commit", "--quiet", "-m", "base"}} {
		pinGit(t, root, args...)
	}
	base := pinGit(t, root, "rev-parse", "HEAD")
	writePinFile(t, root, "putnami.lock.json", pinnedLockJSON("1.1.0", "head-digest"), 0o644)

	baseDir := filepath.Join(t.TempDir(), "base")
	headDir := filepath.Join(t.TempDir(), "head")
	writePinnedTree(t, baseDir, "1.0.0", "main bytes", "codegen bytes")
	writePinnedTree(t, headDir, "1.1.0", "main bytes", headCodegen)
	goExt := &extensionmodel.ExtensionDescription{
		Name: "@fixture/go", Version: "1.1.0", Path: headDir,
		Runtime: &extensionmodel.RuntimeDefinition{
			Executable:     "bin/putnami-go",
			Entries:        map[string]extensionmodel.RuntimeEntry{"codegen": {Executable: "bin/putnami-go-codegen"}},
			CompiledInputs: []string{"cmd/**"},
		},
	}
	tsExt := &extensionmodel.ExtensionDescription{Name: "@fixture/typescript", Version: "1.0.0", Path: filepath.Join(t.TempDir(), "ts")}
	return &workspacemodel.Workspace{Root: root}, []*extensionmodel.ExtensionDescription{goExt, tsExt}, base, baseDir
}

// codegenMovement stands for cachekey.PinMovement, which a test of its own
// checks against the keys: it reports the codegen entry moved when its bytes
// differ between the two trees.
func codegenMovement(ext *extensionmodel.ExtensionDescription, baseDir string) (bool, []string, error) {
	head, err := os.ReadFile(filepath.Join(ext.Path, "bin", "putnami-go-codegen"))
	if err != nil {
		return false, nil, err
	}
	base, err := os.ReadFile(filepath.Join(baseDir, "bin", "putnami-go-codegen"))
	if err != nil {
		return false, nil, err
	}
	if string(head) != string(base) {
		return false, []string{"codegen"}, nil
	}
	return false, nil, nil
}

// The comparison reads the moved pin alone, admits its base archive under the
// base lock's digest for this platform, and names the entry whose tasks
// re-key; an unchanged codegen entry re-keys nothing.
func TestCompareExtensionPins_NamesTheEntriesThePinMoveReKeys(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-selects-the-tasks-whose-key-moved")
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-with-unchanged-handlers-selects-nothing-more")
	t.Setenv("PUTNAMI_ARTIFACT_DIR", t.TempDir())
	for _, tc := range []struct {
		codegen string
		want    []string
	}{
		{codegen: "codegen bytes"},
		{codegen: "changed codegen bytes", want: []string{"codegen"}},
	} {
		ws, extensions, base, baseDir := pinComparisonRepo(t, tc.codegen)
		var admitted []string
		admit := func(_ context.Context, name string, entry lockfile.LockEntry) (string, error) {
			admitted = append(admitted, name+"@"+entry.Version+"="+entry.IntegrityFor(runtime.GOOS, runtime.GOARCH))
			return baseDir, nil
		}
		got := CompareExtensionPins(context.Background(), ws, extensions, base, false, admit, codegenMovement)
		if len(got) != 1 || got[0].Extension != "@fixture/go" || got[0].Every || !slices.Equal(got[0].MovedEntries, tc.want) {
			t.Fatalf("codegen %q compared %+v, want @fixture/go moving %q", tc.codegen, got, tc.want)
		}
		if want := []string{"@fixture/go@1.0.0=base-digest"}; !slices.Equal(admitted, want) {
			t.Errorf("admitted %v, want %v", admitted, want)
		}
	}
}

// A base archive that cannot be read, and a run on another platform, select
// every task of the moved extension.
func TestCompareExtensionPins_AnUncomparablePinSelectsEveryTask(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-without-a-base-archive-selects-every-task-of-the-extension")
	t.Setenv("PUTNAMI_ARTIFACT_DIR", t.TempDir())
	ws, extensions, base, baseDir := pinComparisonRepo(t, "codegen bytes")
	offline := func(context.Context, string, lockfile.LockEntry) (string, error) {
		return "", errors.New("offline")
	}
	got := CompareExtensionPins(context.Background(), ws, extensions, base, false, offline, codegenMovement)
	if len(got) != 1 || !got[0].Every || got[0].Reason == "" || !got[0].ProbeMoved {
		t.Fatalf("an unreadable base archive compared %+v, want every task and every project it may describe", got)
	}
	found := func(context.Context, string, lockfile.LockEntry) (string, error) { return baseDir, nil }
	got = CompareExtensionPins(context.Background(), ws, extensions, base, true, found, codegenMovement)
	if len(got) != 1 || !got[0].Every || !got[0].ProbeMoved {
		t.Fatalf("a run on another platform compared %+v, want every task and every project it may describe", got)
	}
	failing := func(*extensionmodel.ExtensionDescription, string) (bool, []string, error) {
		return false, nil, errors.New("unreadable tree")
	}
	got = CompareExtensionPins(context.Background(), ws, extensions, base, false, found, failing)
	if len(got) != 1 || !got[0].Every {
		t.Fatalf("a failed comparison compared %+v, want every task", got)
	}
	whole := func(*extensionmodel.ExtensionDescription, string) (bool, []string, error) { return true, nil, nil }
	got = CompareExtensionPins(context.Background(), ws, extensions, base, false, found, whole)
	if len(got) != 1 || !got[0].Every || got[0].Reason == "" || got[0].ProbeMoved {
		t.Fatalf("a tree that moved beside its executables compared %+v, want every task, no probe", got)
	}
	// A base that declared a workspace provider the tree dropped moved its
	// probe's answers.
	writePinFile(t, baseDir, extensionmodel.ManifestFilename, `{"name": "@fixture/go", "version": "1.0.0", "workspace": {"provider": {}}}`+"\n", 0o644)
	got = CompareExtensionPins(context.Background(), ws, extensions, base, false, found, whole)
	if len(got) != 1 || !got[0].ProbeMoved {
		t.Fatalf("a dropped provider compared %+v, want every project it described", got)
	}
}

// A lock that gains digests at an unchanged version moves no pin, this
// platform's included: a lock written on another machine, then completed,
// selects nothing and admits no base archive. A digest that differs at the
// same version still moves the pin.
func TestCompareExtensionPins_ANewlyRecordedDigestMovesNoPin(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform",
		"a-newly-recorded-digest-moves-no-pin")
	host := lockfile.PlatformKey(runtime.GOOS, runtime.GOARCH)
	other := "linux/arm64"
	if host == other {
		other = "linux/amd64"
	}
	lock := func(integrities string) string {
		return `{"version":5,"cli":{"source":"workspace"},"extensions":{` +
			`"@fixture/go":{"version":"1.1.0","manifestHash":"m","integrities":{` + integrities + `}},` +
			`"@fixture/typescript":{"version":"1.0.0","integrities":{"` + host + `":"ts-digest"}}},"templates":{}}` + "\n"
	}
	for _, tc := range []struct {
		name, base, head string
		moved            bool
	}{
		{"this platform's digest appears", `"` + other + `":"other-digest"`, `"` + other + `":"other-digest","` + host + `":"host-digest"`, false},
		{"another platform's digest appears", `"` + host + `":"host-digest"`, `"` + other + `":"other-digest","` + host + `":"host-digest"`, false},
		{"this platform's digest changes", `"` + host + `":"host-digest"`, `"` + host + `":"other-host-digest"`, true},
		{"this platform's digest disappears", `"` + host + `":"host-digest"`, `"` + other + `":"other-digest"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, extensions, _, baseDir := pinComparisonRepo(t, "codegen bytes")
			root := ws.Root
			writePinFile(t, root, "putnami.lock.json", lock(tc.base), 0o644)
			pinGit(t, root, "add", "-A")
			pinGit(t, root, "commit", "--quiet", "-m", "base")
			base := pinGit(t, root, "rev-parse", "HEAD")
			writePinFile(t, root, "putnami.lock.json", lock(tc.head), 0o644)

			admitted := 0
			admit := func(context.Context, string, lockfile.LockEntry) (string, error) {
				admitted++
				return baseDir, nil
			}
			got := CompareExtensionPins(context.Background(), ws, extensions, base, false, admit, codegenMovement)
			if moved := len(got) != 0; moved != tc.moved {
				t.Fatalf("compared %+v, want moved=%v", got, tc.moved)
			}
			if !tc.moved && admitted != 0 {
				t.Errorf("admitted %d base archives, want none", admitted)
			}
		})
	}
}
