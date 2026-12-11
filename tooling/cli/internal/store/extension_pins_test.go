package store

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

const (
	pinsWorkspace = "{\n  \"name\": \"probe\",\n  \"extensions\": {\n    \"@putnami/sdd\": \"0.6.3-20261208183955-f51578bc2\",\n    \"@putnami/cloud\": \"0.6.3-20261208183955-f51578bc2\"\n  },\n  \"options\": {\"sdd\": {\"owners\": [\"@team\"]}}\n}\n"
	pinsLock      = "{\n  \"version\": 5,\n  \"extensions\": {\n    \"@putnami/sdd\": {\"version\": \"0.6.3-20261208183955-f51578bc2\", \"integrity\": \"sha256-a\"},\n    \"@putnami/cloud\": {\"version\": \"0.6.3-20261208183955-f51578bc2\", \"integrity\": \"sha256-b\"}\n  },\n  \"templates\": {}\n}\n"
)

// movePin moves the pin of @putnami/sdd in both files, as `extensions update`
// does, and leaves every other byte.
func movePin(t *testing.T, root string) {
	t.Helper()
	for name, body := range map[string]string{
		"putnami.workspace.json": pinsWorkspace,
		"putnami.lock.json":      pinsLock,
	} {
		moved := []byte(body)
		moved = replaceOnce(t, moved, "\"@putnami/sdd\": \"0.6.3-20261208183955-f51578bc2\"", "\"@putnami/sdd\": \"0.7.0-20261211120000-0123456789\"")
		moved = replaceOnce(t, moved, "{\"version\": \"0.6.3-20261208183955-f51578bc2\", \"integrity\": \"sha256-a\"}", "{\"version\": \"0.7.0-20261211120000-0123456789\", \"integrity\": \"sha256-c\"}")
		if string(moved) == body {
			t.Fatalf("%s: the pin did not move", name)
		}
		writePinsFile(t, root, name, string(moved))
	}
}

func replaceOnce(t *testing.T, data []byte, old, new string) []byte {
	t.Helper()
	s := string(data)
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			return []byte(s[:i] + new + s[i+len(old):])
		}
	}
	return data
}

func writePinsFile(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pinsKey(t *testing.T, cm *CacheManager, root string, scope ProjectConfigScope, expander InputExpander, patterns []string, workspacePatterns []string) string {
	t.Helper()
	key := &CacheKey{ProjectRoot: root, WorkspaceRoot: root, FilePatterns: patterns, WorkspaceFilePatterns: workspacePatterns, ConfigScope: scope, InputExpander: expander}
	digest, err := key.ComputeHashUsing(cm)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

// TestAPinMoveKeepsTheKeyOfATaskThatReadsNoPin moves one extension pin and
// computes the key of a task that reads no pin and of one that may, through
// every way an input selects the two files: by name, by a glob, by a
// workspace pattern, and through a git: cut.
func TestAPinMoveKeepsTheKeyOfATaskThatReadsNoPin(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "a-pin-move-keeps-the-key-of-a-task-that-reads-no-pin")
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "a-pin-move-re-keys-a-task-that-reads-the-pins")
	for name, selection := range map[string]struct{ patterns, workspace []string }{
		"named":       {patterns: []string{"putnami.workspace.json", "putnami.lock.json"}},
		"glob":        {patterns: []string{"*.json"}},
		"workspace":   {workspace: []string{"putnami.workspace.json", "putnami.lock.json"}},
		"git cut":     {patterns: []string{"git:**"}},
		"git file":    {workspace: []string{"git:putnami.workspace.json", "git:putnami.lock.json"}},
		"double-star": {patterns: []string{"**/putnami.workspace.json", "**/putnami.lock.json"}},
	} {
		t.Run(name, func(t *testing.T) {
			root := gitInputPhysicalRoot(t)
			writePinsFile(t, root, "putnami.workspace.json", pinsWorkspace)
			writePinsFile(t, root, "putnami.lock.json", pinsLock)
			gitInputRun(t, root, "add", ".")
			unpinned := ProjectConfigScope{UnpinnedRoot: root}
			readsPins := ProjectConfigScope{}

			// One manager serves both tasks, as one run does: the two must
			// never share a memoized digest.
			cm := NewCacheManager(nil)
			beforeUnpinned := pinsKey(t, cm, root, unpinned, nil, selection.patterns, selection.workspace)
			beforePinned := pinsKey(t, cm, root, readsPins, nil, selection.patterns, selection.workspace)
			if beforeUnpinned == beforePinned {
				t.Fatal("a task that reads no pin shares its digest with one that reads every byte")
			}
			movePin(t, root)
			cm.InvalidateFileHashes()
			if got := pinsKey(t, cm, root, unpinned, nil, selection.patterns, selection.workspace); got != beforeUnpinned {
				t.Errorf("a pin move re-keyed a task that reads no pin: %s -> %s", beforeUnpinned, got)
			}
			if got := pinsKey(t, cm, root, readsPins, nil, selection.patterns, selection.workspace); got == beforePinned {
				t.Error("a pin move kept the key of a task that reads the pins: a stale hit")
			}
			// A fresh manager answers what the memo answered.
			if got := pinsKey(t, NewCacheManager(nil), root, unpinned, nil, selection.patterns, selection.workspace); got != beforeUnpinned {
				t.Errorf("a fresh collection gives %s, the memo %s", got, beforeUnpinned)
			}

			// Every other member still moves the key of the task that reads no
			// pin: an extension name, an option, the lock's other members.
			for what, edit := range map[string][2]string{
				"an extension added": {"putnami.workspace.json", `"@putnami/web": "1.0.0",` + "\n    \"@putnami/sdd\""},
				"an option":          {"putnami.workspace.json", `"owners": ["@other"]`},
				"a lock template":    {"putnami.lock.json", `"templates": {"go-server": {"version": "1.0.0"}}`},
				"a lock entry added": {"putnami.lock.json", `"@putnami/web": {"version": "1.0.0"},` + "\n    \"@putnami/sdd\""},
			} {
				t.Run(what, func(t *testing.T) {
					path := filepath.Join(root, edit[0])
					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					var old string
					switch what {
					case "an extension added", "a lock entry added":
						old = "\"@putnami/sdd\""
					case "an option":
						old = `"owners": ["@team"]`
					case "a lock template":
						old = `"templates": {}`
					}
					edited := replaceOnce(t, data, old, edit[1])
					if string(edited) == string(data) {
						t.Fatalf("the edit %q did not apply", what)
					}
					writePinsFile(t, root, edit[0], string(edited))
					defer writePinsFile(t, root, edit[0], string(data))
					if got := pinsKey(t, NewCacheManager(nil), root, unpinned, nil, selection.patterns, selection.workspace); got == beforeUnpinned {
						t.Errorf("%s kept the key of a task that reads no pin", what)
					}
				})
			}
		})
	}
}

// A nested putnami.workspace.json, a fixture or a sample, pins nothing for
// this workspace: it keeps every byte.
func TestOnlyTheRootFilesAreReadWithoutPins(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "samples"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePinsFile(t, root, "samples/putnami.workspace.json", pinsWorkspace)
	scope := ProjectConfigScope{UnpinnedRoot: root}
	before := pinsKey(t, NewCacheManager(nil), root, scope, nil, []string{"samples/putnami.workspace.json"}, nil)
	writePinsFile(t, root, "samples/putnami.workspace.json", string(replaceOnce(t, []byte(pinsWorkspace), "0.6.3-20261208183955-f51578bc2", "0.7.0")))
	if got := pinsKey(t, NewCacheManager(nil), root, scope, nil, []string{"samples/putnami.workspace.json"}, nil); got == before {
		t.Error("a pin move in a nested workspace file kept the key")
	}
}

// TestAFileAnInputSelectorListsKeepsItsPins: the extension that answers a
// selector said the task reads that file, so its key holds every byte, even
// when another pattern of the task selects the same file.
func TestAFileAnInputSelectorListsKeepsItsPins(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "a-file-an-input-selector-lists-keeps-its-pins")
	root := t.TempDir()
	writePinsFile(t, root, "putnami.workspace.json", pinsWorkspace)
	writePinsFile(t, root, "putnami.lock.json", pinsLock)
	scope := ProjectConfigScope{UnpinnedRoot: root}
	expander := listExpander{"decisions:workspace": {"putnami.workspace.json"}}
	for name, patterns := range map[string][]string{
		"selector alone":       {"decisions:workspace"},
		"selector and pattern": {"decisions:workspace", "putnami.workspace.json"},
	} {
		t.Run(name, func(t *testing.T) {
			writePinsFile(t, root, "putnami.workspace.json", pinsWorkspace)
			before := pinsKey(t, NewCacheManager(nil), root, scope, expander, patterns, nil)
			movePin(t, root)
			defer writePinsFile(t, root, "putnami.workspace.json", pinsWorkspace)
			if got := pinsKey(t, NewCacheManager(nil), root, scope, expander, patterns, nil); got == before {
				t.Error("a pin move kept the key of a task whose selector lists the workspace config")
			}
		})
	}
}

// A source-rewriting task reads its configs as text: a task that reads no pin
// keeps its key across a pin move, and a layout edit outside the pins still
// moves it, so the mutation detector sees every edit the task could make.
func TestAVerbatimScopeKeepsTheLayoutAndDropsThePins(t *testing.T) {
	root := t.TempDir()
	writePinsFile(t, root, "putnami.workspace.json", pinsWorkspace)
	writePinsFile(t, root, "putnami.lock.json", pinsLock)
	scope := ProjectConfigScope{Verbatim: true, UnpinnedRoot: root}
	before := pinsKey(t, NewCacheManager(nil), root, scope, nil, []string{"putnami.workspace.json"}, nil)
	movePin(t, root)
	if got := pinsKey(t, NewCacheManager(nil), root, scope, nil, []string{"putnami.workspace.json"}, nil); got != before {
		t.Error("a pin move re-keyed a source-rewriting task that reads no pin")
	}
	writePinsFile(t, root, "putnami.workspace.json", pinsWorkspace+"\n")
	if got := pinsKey(t, NewCacheManager(nil), root, scope, nil, []string{"putnami.workspace.json"}, nil); got == before {
		t.Error("a layout edit kept the key of a task that reads its configs as text")
	}
	if got := pinsKey(t, NewCacheManager(nil), root, ProjectConfigScope{Verbatim: true}, nil, []string{"putnami.workspace.json"}, nil); got == before {
		t.Error("a rewriter that may read the pins shares the key of one that reads none")
	}
}

// TestWithoutExtensionPins pins the projection: only the pin values go, and a
// shape the projection does not know keeps every byte.
func TestWithoutExtensionPins(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lock     bool
		in, want string
	}{
		{"workspace object", false, `{"a":1, "extensions" : {"@x/b":"1.0.0","@x/a":"^2"},"z":[1]}`, `{"a":1, "extensions":{"@x/a":"","@x/b":""},"z":[1]}`},
		{"workspace array", false, `{"extensions":["@x/a","/path"]}`, `{"extensions":["@x/a","/path"]}`},
		{"workspace null", false, `{"extensions":null}`, `{"extensions":null}`},
		{"workspace without the member", false, `{"name":"w"}`, `{"name":"w"}`},
		{"workspace non-string constraint", false, `{"extensions":{"@x/a":{"version":"1"}}}`, `{"extensions":{"@x/a":{"version":"1"}}}`},
		{"lock entries", true, `{"version":5,"extensions":{"@x/a":{"version":"1","integrity":"i"}},"templates":{}}`, `{"version":5,"extensions":{"@x/a":""},"templates":{}}`},
		{"lock array", true, `{"extensions":["@x/a"]}`, `{"extensions":["@x/a"]}`},
		{"member spelled in another case", false, `{"Extensions":{"@x/a":"1"}}`, `{"Extensions":{"@x/a":""}}`},
		{"two members", false, `{"extensions":{"@x/a":"1"},"extensions":{"@x/b":"2"}}`, `{"extensions":{"@x/a":""},"extensions":{"@x/b":""}}`},
		{"not an object", false, `["extensions"]`, `["extensions"]`},
		{"invalid", false, `{"extensions":{"@x/a":"1"}`, `{"extensions":{"@x/a":"1"}`},
		{"trailing document", false, `{"extensions":{"@x/a":"1"}} {}`, `{"extensions":{"@x/a":"1"}} {}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(WithoutExtensionPins([]byte(tc.in), tc.lock)); got != tc.want {
				t.Errorf("WithoutExtensionPins(%s) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

// A workspace reached through a symbolic link names its root logically, while
// a git: input lists the candidates under the physical directory: the two
// root files are still read without their pins.
func TestARootReachedThroughALinkIsReadWithoutPins(t *testing.T) {
	physical := gitInputPhysicalRoot(t)
	writePinsFile(t, physical, "putnami.workspace.json", pinsWorkspace)
	writePinsFile(t, physical, "putnami.lock.json", pinsLock)
	gitInputRun(t, physical, "add", ".")
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.Symlink(physical, root); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	scope := ProjectConfigScope{UnpinnedRoot: root}
	for _, patterns := range [][]string{{"git:**"}, {"putnami.workspace.json", "putnami.lock.json"}} {
		before := pinsKey(t, NewCacheManager(nil), root, scope, nil, patterns, nil)
		movePin(t, physical)
		if got := pinsKey(t, NewCacheManager(nil), root, scope, nil, patterns, nil); got != before {
			t.Errorf("%v: a pin move re-keyed a task that reads no pin under a linked root", patterns)
		}
		writePinsFile(t, physical, "putnami.workspace.json", pinsWorkspace)
		writePinsFile(t, physical, "putnami.lock.json", pinsLock)
	}
}
