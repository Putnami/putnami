package cachekey

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A machine file the catalog names that is there and cannot be read fails
// the key of the extension's cached tasks, naming the file and the error;
// one that is absent keys as absent.
func TestEnvironmentKey_AnUnreadableMachineFileFailsTheKey(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "an-unreadable-input-fails-the-key-naming-the-path")
	if _, err := os.Stat("/proc/self/mem"); err != nil {
		t.Skipf("no /proc/self/mem: %v", err)
	}
	f := newEnvironmentFixture(t)
	reader, _ := f.readerAndOther()
	f.key(reader)
	settings := filepath.Join(f.home, ".tool", "settings.xml")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	// Every user opens /proc/self/mem, and none reads it at offset 0.
	if err := os.Symlink("/proc/self/mem", settings); err != nil {
		t.Fatal(err)
	}
	cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
	_, err := ComputeJobCacheHash(f.ws, reader, nil, nil, cm, nil)
	if err == nil || !strings.Contains(err.Error(), "read the machine file "+settings) || !strings.Contains(err.Error(), "input/output error") {
		t.Fatalf("err = %v, want one naming %s and the read error", err, settings)
	}
}

// A machine file whose path runs through a file, or through a loop of
// links, is absent, as the tools that read it find it.
func TestMachineFileDigest_APathThroughAFileOrALinkLoopIsAbsent(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-path-through-a-file-or-a-link-loop-is-absent")
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(dir, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(file, "settings.xml"), loop, filepath.Join(dir, "missing.xml")} {
		if got, err := machineFileDigest(p, extensionproto.MachineFile{}); err != nil || got != machineFileAbsent {
			t.Errorf("machineFileDigest(%s) = %q, %v, want absent", p, got, err)
		}
	}
}
