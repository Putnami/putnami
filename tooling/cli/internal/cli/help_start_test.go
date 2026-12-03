package cli

import (
	"bytes"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// startHelpMaxBytes bounds the help printed outside a workspace.
const startHelpMaxBytes = 1200

// topLevelHelpOutsideAWorkspace returns the top-level help printed with no
// workspace, with or without --all.
func topLevelHelpOutsideAWorkspace(all bool) string {
	var out bytes.Buffer
	printTopLevelHelpTo(&out, "", nil, all)
	return out.String()
}

// Outside a workspace, the top-level help is the start help: short, it names
// init with its default template, the starter templates, and the command
// that prints every command.
func TestHelpOutsideAWorkspaceIsTheStartHelp(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/first-use-path", "start-help-outside-a-workspace", "help-outside-a-workspace-is-the-start-help")
	out := topLevelHelpOutsideAWorkspace(false)
	if len(out) > startHelpMaxBytes {
		t.Errorf("help prints %d bytes outside a workspace, want at most %d:\n%s", len(out), startHelpMaxBytes, out)
	}
	for _, want := range []string{"putnami init <project>", "template typescript-web", "--template <name>", "typescript-server", "go-server", "python-server", "putnami help init", "putnami help --all"} {
		if !strings.Contains(out, want) {
			t.Errorf("help outside a workspace does not name %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Global Options") || strings.Contains(out, "No extension is loaded") {
		t.Errorf("help outside a workspace prints the full help:\n%s", out)
	}
	// A hosted launcher reads the custody level from `<pinned CLI> --help`
	// run outside any workspace.
	if level, listed := runcredential.AdvertisedCustodyLevel([]byte(out)); !listed || level != runcredential.CustodyLevel {
		t.Errorf("help outside a workspace advertises custody level %d (listed %v), want %d:\n%s", level, listed, runcredential.CustodyLevel, out)
	}
}

// putnami help --all prints the full help outside a workspace.
func TestHelpAllPrintsEveryCommandOutsideAWorkspace(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/first-use-path", "start-help-outside-a-workspace", "help-all-prints-every-command-outside-a-workspace")
	if out, want := topLevelHelpOutsideAWorkspace(true), renderHelp(nil); out != want {
		t.Errorf("help --all outside a workspace is not the full help:\n%s", out)
	}
}
