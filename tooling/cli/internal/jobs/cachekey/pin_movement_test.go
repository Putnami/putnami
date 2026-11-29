package cachekey

import (
	"path/filepath"
	"slices"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// PinMovement names exactly the runtime entries whose tasks' keys move between
// two pins: a release that changes the codegen entry moves the codegen tasks
// alone, a release that changes nothing but its version moves nothing, and one
// that changes a file beside the executables moves every task. Each answer is
// checked against the keys the tasks compute under each pin.
func TestPinMovementNamesTheEntriesWhoseKeysMove(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-selects-the-tasks-whose-key-moved")
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-pin-move",
		"a-pin-move-with-unchanged-handlers-selects-nothing-more")
	t.Setenv("PUTNAMI_ARTIFACT_DIR", t.TempDir())
	ws := makeExecutorTestWorkspace(t)

	cases := []struct {
		name      string
		change    func(t *testing.T, root string)
		wantEvery bool
		wantMoved []string
	}{
		{name: "version only", change: func(*testing.T, string) {}},
		{
			name:      "codegen entry",
			change:    func(t *testing.T, root string) { writeInstalledCodegenEntry(t, root, "changed codegen bytes") },
			wantMoved: []string{"codegen"},
		},
		{
			name: "main executable",
			change: func(t *testing.T, root string) {
				writeTestFile(t, filepath.Join(root, "compiled", "putnami-go"), "changed runtime bytes")
			},
			wantMoved: []string{""},
		},
		{
			name: "file beside the executables",
			change: func(t *testing.T, root string) {
				writeTestFile(t, filepath.Join(root, "config", "defaults.json"), "{\"race\": true}\n")
			},
			wantEvery: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := filepath.Join(t.TempDir(), "base")
			head := filepath.Join(t.TempDir(), "head")
			writeInstalledExtension(t, base, canaryVersion, "  ")
			writeInstalledCodegenEntry(t, base, "codegen bytes")
			writeInstalledExtension(t, head, nextVersion, "\t")
			writeInstalledCodegenEntry(t, head, "codegen bytes")
			tc.change(t, head)

			ext := installedEntryJob(head, nextVersion, "").Extension
			every, moved, err := PinMovement(ws.Root, ext, base, nil)
			if err != nil {
				t.Fatalf("PinMovement: %v", err)
			}
			if every != tc.wantEvery || !slices.Equal(moved, tc.wantMoved) {
				t.Fatalf("PinMovement = (%v, %q), want (%v, %q)", every, moved, tc.wantEvery, tc.wantMoved)
			}
			for _, entry := range []string{"", "codegen"} {
				keyMoved := installedJobKey(t, ws, installedEntryJob(base, canaryVersion, entry)) !=
					installedJobKey(t, ws, installedEntryJob(head, nextVersion, entry))
				if answered := every || slices.Contains(moved, entry); answered != keyMoved {
					t.Errorf("entry %q: PinMovement says moved=%v, the key moved=%v", entry, answered, keyMoved)
				}
			}
		})
	}
}
