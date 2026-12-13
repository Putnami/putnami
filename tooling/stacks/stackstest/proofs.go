package stackstest

import (
	"os"
	"path/filepath"
	"testing"

	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/tooling/stacks"
)

// CheckCaseProofs checks that a stack's test task proves the checks its passed
// cases are named after. It declares, in the putnami.features.json of the
// project at projectAbs, a requirement whose check is the name of the passed
// case proved, and two requirements that share the check named after the
// passed case ambiguous; then run runs the project's test task and answers
// its command-output directory. The task must state one passed proof, of the
// first check, and none of the shared one.
func CheckCaseProofs(t testing.TB, projectAbs, proved, ambiguous string, run func() string) {
	t.Helper()
	provedCheck, sharedCheck := stacks.CheckName(proved), stacks.CheckName(ambiguous)
	WriteFile(t, projectAbs, features.ManifestFilename, `{"$schema": "https://putnami.dev/schemas/putnami-features.json", "protocolVersion": 2, "namespace": "fixture", "features": [
  {"id": "fixture/cases", "type": "feature", "name": "Cases", "outcome": "Cases prove checks.", "owner": "fixture", "target": "coded", "requirements": [
    {"id": "named", "stage": "coded", "evidenceKinds": ["attestation"], "verification": {"kind": "acceptance", "checks": ["`+provedCheck+`"]}},
    {"id": "first", "stage": "coded", "evidenceKinds": ["attestation"], "verification": {"kind": "acceptance", "checks": ["`+sharedCheck+`"]}},
    {"id": "second", "stage": "coded", "evidenceKinds": ["attestation"], "verification": {"kind": "acceptance", "checks": ["`+sharedCheck+`"]}}]}]}`)
	out := run()
	data, err := os.ReadFile(filepath.Join(out, evidence.FragmentFilename))
	if err != nil {
		t.Fatalf("the test task wrote no %s: %v", evidence.FragmentFilename, err)
	}
	proofs, diags := evidence.ParseFragments(data)
	if diags != nil {
		t.Fatalf("the proofs fail their reader: %v", diags)
	}
	if len(proofs) != 1 {
		t.Fatalf("proofs = %+v, want one proof of %s and none of the shared %s", proofs, provedCheck, sharedCheck)
	}
	proof := proofs[0]
	if proof.Kind != evidence.FragmentKindProof || proof.Feature != "fixture/cases" || proof.Requirement != "named" ||
		proof.Check != provedCheck || proof.Status != features.ObservationPassed {
		t.Fatalf("proof = %+v, want a passed proof of fixture/cases#named %s", proof, provedCheck)
	}
	if !isRegular(filepath.Join(projectAbs, filepath.FromSlash(proof.Subject.Path))) {
		t.Fatalf("the proof's subject %q is no file of the project", proof.Subject.Path)
	}
}

func isRegular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
