package repositorychecks

import (
	"io/fs"
	"strings"
	"testing"
)

// The CLI and the SDD extension both compute the source-v1 binding of a
// project's worktree, and a binding one of them records is compared with the
// binding the other computes. Both go through sourcebinding.Project of the
// extension SDK, so the computation exists once and stays byte-compatible.
var sourceBindingCallers = []string{
	"tooling/cli/internal/git/source_binding.go",
	"tooling/sdd-extension/internal/gitread/source_binding.go",
}

// sourceBindingCopies returns a finding for each caller that does not call
// sourcebinding.Project, or that assembles a binding itself.
func sourceBindingCopies(read func(string) (string, error), callers []string) []string {
	var findings []string
	for _, caller := range callers {
		source, err := read(caller)
		if err != nil {
			findings = append(findings, caller+": unreadable")
			continue
		}
		if !strings.Contains(source, "sourcebinding.Project(") {
			findings = append(findings, caller+": does not call sourcebinding.Project")
		}
		if strings.Contains(source, "ComputeSourceBinding(") || strings.Contains(source, "RecordThrough(") || strings.Contains(source, "sourcebinding.Record(") {
			findings = append(findings, caller+": computes a binding itself")
		}
	}
	return findings
}

func TestTheWorktreeSourceBindingIsComputedOnce(t *testing.T) {
	t.Parallel()
	read := repositoryFileReader(repositoryRoot(t))
	for _, finding := range sourceBindingCopies(read, sourceBindingCallers) {
		t.Errorf("%s; compute the worktree binding through sourcebinding.Project of tooling/extension-sdk", finding)
	}
}

func TestASecondCopyOfTheSourceBindingIsRefused(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"shared.go": "binding, err := sourcebinding.Project(nil, run, repo, project, tracked, untracked, true)",
		"copy.go":   "record, ok, err := sourcebinding.Record(run, repo, project, path, mode, object, true)\nbinding, err := protocaps.ComputeSourceBinding(records)",
		"mixed.go":  "sourcebinding.Project(nil, run, repo, project, nil, nil, true)\nsourcebinding.RecordThrough(digest, run, repo, project, path, \"\", \"\", true)",
	}
	read := func(path string) (string, error) {
		source, ok := files[path]
		if !ok {
			return "", fs.ErrNotExist
		}
		return source, nil
	}
	findings := sourceBindingCopies(read, []string{"shared.go", "copy.go", "mixed.go", "gone.go"})
	assertFindings(t, findings,
		"copy.go: does not call sourcebinding.Project",
		"copy.go: computes a binding itself",
		"mixed.go: computes a binding itself",
		"gone.go: unreadable",
	)
}
