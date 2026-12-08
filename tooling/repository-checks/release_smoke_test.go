package repositorychecks

import (
	"regexp"
	"testing"
)

// The release install tests run from a workflow of their own public
// repository: no workflow of this repository runs the release smoke scripts.

var releaseSmokeScript = regexp.MustCompile(`smoke-(check-release|first-use)\.(sh|ps1)`)

func TestNoWorkflowRunsTheReleaseSmoke(t *testing.T) {
	t.Parallel()
	root, paths := repositoryPaths(t)
	workflows, findings, err := workflowLinesMatching(paths, repositoryFileReader(root), releaseSmokeScript)
	if err != nil {
		t.Fatal(err)
	}
	if workflows == 0 {
		t.Fatal("no file under .github/workflows/: refusing a vacuous check")
	}
	for _, finding := range findings {
		t.Errorf("%s: a workflow runs the release smoke, which runs in its own public repository", finding)
	}
}

func TestAWorkflowRunningTheReleaseSmokeIsRefused(t *testing.T) {
	t.Parallel()
	contents := map[string]string{
		".github/workflows/release.yml": "steps:\n  - run: tooling/cli/scripts/smoke-check-release.sh v1\n",
		".github/workflows/first.yml":   "steps:\n  - run: sh smoke-first-use.sh\n",
		".github/workflows/windows.yml": "steps:\n  - run: pwsh smoke-check-release.ps1\n",
		".github/workflows/ci.yml":      "steps:\n  - run: ./putnamiw test\n",
		"tooling/cli/scripts/run.sh":    "tooling/cli/scripts/smoke-check-release.sh\n",
	}
	paths := make([]string, 0, len(contents))
	for repoPath := range contents {
		paths = append(paths, repoPath)
	}
	workflows, findings, err := workflowLinesMatching(paths, func(repoPath string) (string, error) {
		return contents[repoPath], nil
	}, releaseSmokeScript)
	if err != nil {
		t.Fatal(err)
	}
	if workflows != 4 {
		t.Errorf("counted %d workflows, want 4", workflows)
	}
	assertFindings(t, findings,
		".github/workflows/release.yml:2: - run: tooling/cli/scripts/smoke-check-release.sh v1",
		".github/workflows/first.yml:2: - run: sh smoke-first-use.sh",
		".github/workflows/windows.yml:2: - run: pwsh smoke-check-release.ps1",
	)
}
