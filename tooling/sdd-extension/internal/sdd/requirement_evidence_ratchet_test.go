package sdd

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// workspaceConfigWithEvidenceDebt is a putnami.workspace.json whose
// requirement-evidence debt list is debt.
func workspaceConfigWithEvidenceDebt(t *testing.T, debt []string) string {
	t.Helper()
	encoded, err := json.MarshalIndent(map[string]any{"name": "w", "options": map[string]any{"sdd": map[string]any{
		requirementEvidenceOption: map[string]any{"debt": debt},
	}}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded) + "\n"
}

func evidenceDebtOptions(debt ...string) map[string]map[string]any {
	entries := make([]any, 0, len(debt))
	for _, entry := range debt {
		entries = append(entries, entry)
	}
	return map[string]map[string]any{"sdd": {requirementEvidenceOption: map[string]any{"debt": entries}}}
}

// The requirement-evidence debt list only shrinks: a new entry fails naming
// it, and a removed or kept one passes.
func TestANewEvidenceDebtEntryFailsNamingIt(t *testing.T) {
	spectest.Proves(t, coverageRatchetFeature, coverageRatchetRequirement, "a-new-evidence-debt-entry-fails-naming-it")
	repo, root := coverageRatchetRepository(t, "", nil)
	commitFile(t, repo, "putnami.workspace.json", workspaceConfigWithEvidenceDebt(t, []string{"a/f#x", "a/f#y"}), "chore: adopt")
	gitIn(t, repo, "branch", "-f", "main", "HEAD")

	commitFile(t, repo, "putnami.workspace.json", workspaceConfigWithEvidenceDebt(t, []string{"a/f#y", "a/f#z"}), "chore: defer z")
	report, err := BuildFeatureCoverageRatchetResultFrom(nil, root, evidenceDebtOptions("a/f#y", "a/f#z"), "main")
	if err == nil || !strings.Contains(err.Error(), "1 new debt entry") {
		t.Fatalf("err = %v, want one new debt entry", err)
	}
	want := []string{errorCodeGrownEvidenceDebt + " putnami.workspace.json#options.sdd.requirementEvidence.debt[1]"}
	if got := coverageRatchetFindings(report); !reflect.DeepEqual(got, want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	if !strings.Contains(report.Diagnostics[0].Message, "a/f#z") || !reflect.DeepEqual(report.GrownEvidence, []string{"a/f#z"}) || report.Adopted || !report.EvidenceAdopted {
		t.Fatalf("report = %+v, want a/f#z grown under the evidence list alone", report)
	}

	for name, current := range map[string][]string{"removed": {"a/f#y"}, "kept": {"a/f#x", "a/f#y"}, "emptied": {}} {
		t.Run(name, func(t *testing.T) {
			if report, err := BuildFeatureCoverageRatchetResultFrom(nil, root, evidenceDebtOptions(current...), "main"); err != nil {
				t.Fatalf("a %s list failed: %v (%v)", name, err, coverageRatchetFindings(report))
			}
		})
	}
}

// A merge base without the option is the change that adopts the gate.
func TestAnUnadoptedMergeBaseAdoptsTheEvidenceGate(t *testing.T) {
	repo, root := coverageRatchetRepository(t, "", nil)
	commitFile(t, repo, "putnami.workspace.json", workspaceConfigWithEvidenceDebt(t, []string{"a/f#x"}), "chore: adopt")
	report, err := BuildFeatureCoverageRatchetResultFrom(nil, root, evidenceDebtOptions("a/f#x"), "main")
	if err != nil || !strings.Contains(report.Note, "adopts the gate") || !strings.Contains(report.Note, requirementEvidenceOption) {
		t.Fatalf("report = %+v, err = %v; want a note that the change adopts the evidence gate", report, err)
	}
}
