package remotecache

import (
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// TestTheEvidenceFileIsAPostRunReport pins that a task declaring the evidence
// fragment file never takes a status-only hit: the evidence verdict reads the
// file from the command output directory after the scheduler finishes, so a
// hit that placed no bytes would read as a refused file.
func TestTheEvidenceFileIsAPostRunReport(t *testing.T) {
	job := declaredJob("validate~features", "features-validate", &extensionmodel.TaskDeclaration{
		Outputs: map[string]extensionmodel.DeclaredOutput{
			"evidence": fileDeclaration(extensionmodel.OutputRootCommandOutput, cachekey.EvidenceFragmentFilename, true),
		},
	})
	if !declaresPostRunReport(job) {
		t.Fatal("a task declaring putnami-evidence.jsonl does not declare a post-run report")
	}
	project := declaredJob("validate~features", "features-validate", &extensionmodel.TaskDeclaration{
		Outputs: map[string]extensionmodel.DeclaredOutput{
			"evidence": fileDeclaration(extensionmodel.OutputRootProject, cachekey.EvidenceFragmentFilename, true),
		},
	})
	if declaresPostRunReport(project) {
		t.Fatal("the fragment file name in the project tree is not the reserved command output")
	}
}
