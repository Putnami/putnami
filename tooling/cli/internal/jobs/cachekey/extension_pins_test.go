package cachekey

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
)

// TestAJobThatReadsNoPinKeysTheWorkspaceFilesWithoutPins: the job key of a
// task that declares extensionPins none holds the workspace config and lock
// without their extension pins, and the key of a task that does not declare it
// moves with the pin.
func TestAJobThatReadsNoPinKeysTheWorkspaceFilesWithoutPins(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "a-pin-move-keeps-the-key-of-a-task-that-reads-no-pin")
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "a-pin-move-re-keys-a-task-that-reads-the-pins")
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const pinned = `{"name":"probe","extensions":{"@putnami/sdd":"0.6.3-a"},"options":{"sdd":{"owners":["@team"]}}}`
	const lock = `{"version":5,"extensions":{"@putnami/sdd":{"version":"0.6.3-a","integrity":"sha256-a"}}}`
	write("putnami.workspace.json", pinned)
	write("putnami.lock.json", lock)
	write("app/src/main.txt", "hello\n")

	project := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app", Type: "library"}
	other := &workspacemodel.Project{ID: "/other", Name: "other", Path: "other", Type: "library"}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "probe"}, []*workspacemodel.Project{project, other})
	job := func(pins string) *jobmodel.ScheduledJob {
		return &jobmodel.ScheduledJob{
			Project: project,
			Extension: &extensionmodel.ExtensionDescription{
				Name:    "@putnami/sdd",
				Version: "0.6.3-a",
				Tasks: map[string]extensionmodel.TaskDefinition{
					"check": {ExtensionPins: pins},
				},
			},
			JobDef: &extensionmodel.JobDefinition{
				Name:          "validate~check",
				CommandName:   "validate",
				ExtensionName: "@putnami/sdd",
				Cache:         true,
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
					Files:          []string{"src/*.txt"},
					WorkspaceFiles: []string{"putnami.workspace.json", "putnami.lock.json"},
				}},
			},
			Step: &extensionmodel.PipelineStep{Task: "check"},
		}
	}
	if scope := JobConfigScope(ws, job("none")); scope.UnpinnedRoot != root {
		t.Fatalf("scope of a task that reads no pin = %+v, want UnpinnedRoot %s", scope, root)
	}
	if scope := JobConfigScope(ws, job("")); scope.UnpinnedRoot != "" {
		t.Fatalf("scope of a task that may read the pins = %+v, want no UnpinnedRoot", scope)
	}
	key := func(pins string) string {
		t.Helper()
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(t.TempDir(), "store")))
		got, err := ComputeJobCacheHash(ws, job(pins), nil, nil, cache, nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	unpinned, readsPins := key("none"), key("")
	write("putnami.workspace.json", strings.Replace(pinned, "0.6.3-a", "0.7.0-b", 1))
	write("putnami.lock.json", strings.NewReplacer("0.6.3-a", "0.7.0-b", "sha256-a", "sha256-b").Replace(lock))
	if got := key("none"); got != unpinned {
		t.Errorf("a pin move re-keyed a task that reads no pin: %s -> %s", unpinned, got)
	}
	if got := key(""); got == readsPins {
		t.Error("a pin move kept the key of a task that may read the pins: a stale hit")
	}
	write("putnami.workspace.json", strings.Replace(pinned, `"@team"`, `"@other"`, 1))
	if got := key("none"); got == unpinned {
		t.Error("an option edit kept the key of a task that reads no pin")
	}
	write("putnami.workspace.json", pinned)

	// The declaration narrows the file key and nothing else: a task that reads
	// the graph keys the membership through a git: input, not through it.
	settled := key("none")
	other.Type = "application"
	if got := key("none"); got != settled {
		t.Error("extensionPins none folded the membership of a task with no git: input")
	}
}

// A lock write that records other platforms' digests of an extension, at an
// unchanged version, re-keys no task that reads no pin, through the real key
// path: the task keys the lock without its extension entries, and a change to
// another member of the lock still moves its key. A task that may read the
// pins keys every byte of the lock, and re-keys on that write as on any other.
func TestAForeignPlatformDigestChangesNoImplementationKey(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform",
		"a-foreign-platform-digest-changes-no-implementation-key")
	t.Setenv("PUTNAMI_ARTIFACT_DIR", t.TempDir())
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lock := func(integrities, bunVersion string) string {
		return `{"version":5,"cli":{"source":"workspace"},` +
			`"toolchains":{"bun":{"version":"` + bunVersion + `","archives":{"linux/amd64":{"url":"https://example.test/bun.zip","format":"zip","executable":"bun/bun"}},"integrities":{"linux/amd64":"bun-digest"}}},` +
			`"extensions":{"@putnami/go":{"version":"` + canaryVersion + `","integrities":{` + integrities + `}}},"templates":{}}` + "\n"
	}
	host := `"` + runtime.GOOS + "/" + runtime.GOARCH + `":"host-digest"`
	every := `"darwin/amd64":"a","darwin/arm64":"b","linux/amd64":"c","linux/arm64":"d"`
	write("putnami.workspace.json", `{"name":"probe","extensions":{"@putnami/go":"`+canaryVersion+`"}}`)
	write("app/src/main.txt", "hello\n")
	installed := filepath.Join(t.TempDir(), "installed")
	writeInstalledExtension(t, installed, canaryVersion, "  ")

	project := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app", Type: "library"}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{Name: "probe"}, []*workspacemodel.Project{project})
	key := func(pins string) string {
		t.Helper()
		job := installedExtensionJob(installed, canaryVersion)
		job.Project = project
		job.Extension.Tasks = map[string]extensionmodel.TaskDefinition{"build": {ExtensionPins: pins}}
		job.Step = &extensionmodel.PipelineStep{Task: "build"}
		job.JobDef.TaskCachePolicy = &extensionmodel.TaskCachePolicy{Key: &extensionmodel.TaskCacheKey{
			Files:          []string{"src/*.txt"},
			WorkspaceFiles: []string{"putnami.lock.json"},
		}}
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(t.TempDir(), "store")))
		got, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	write("putnami.lock.json", lock(host, "1.4.5"))
	unpinned, readsPins := key("none"), key("")
	write("putnami.lock.json", lock(every+","+host, "1.4.5"))
	if got := key("none"); got != unpinned {
		t.Errorf("other platforms' digests re-keyed a task that reads no pin: %s -> %s", unpinned, got)
	}
	if got := key(""); got == readsPins {
		t.Error("a task that keys every byte of the lock kept its key across a lock edit")
	}
	write("putnami.lock.json", lock(every+","+host, "1.4.6"))
	if got := key("none"); got == unpinned {
		t.Error("a toolchain move kept the key of a task that reads the lock: the key does not read it")
	}
}
