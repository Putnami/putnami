package cli

import (
	"testing"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// The credential seam mints a bearer for one host. Every Go job of a run starts
// it, so it must not resolve the version lines, which walks the work tree once
// per job. Any other interactive command still gets its lines.
func TestInteractiveCommandVersionsSkipsTheCredentialSeam(t *testing.T) {
	t.Parallel()
	ws := workspacemodel.NewWorkspace(t.TempDir(), nil, nil)
	resolved := 0
	captured := &git.VersionInfo{SHA: "abc123", Branch: "main"}
	resolve := func(*workspacemodel.Workspace) (cachekey.RunVersions, *git.VersionInfo, error) {
		resolved++
		return cachekey.RunVersions{"app": {Base: "1.2.3", Line: "app"}}, captured, nil
	}

	versions, tree, err := interactiveCommandVersions(ws, "cloud", "registry-token", resolve)
	if err != nil || versions != nil || tree != nil || resolved != 0 {
		t.Fatalf("seam versions = %v, %v, %v after %d resolutions, want none and no resolution", versions, tree, err, resolved)
	}

	versions, tree, err = interactiveCommandVersions(ws, "cloud", "release-set", resolve)
	if err != nil || resolved != 1 || versions["app"] == nil || versions["app"].Base != "1.2.3" || tree != captured {
		t.Fatalf("release-set versions = %+v, %v, %v after %d resolutions, want the resolved lines and their tree", versions, tree, err, resolved)
	}
}
