package specgate

import (
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
)

// observationArtifact reports whether an artifact a producer reports carries
// observations: its verification report, or its evidence fragment file, whose
// proofs are observations.
func observationArtifact(id string) bool {
	return id == features.VerificationReportArtifactID || id == evidence.FragmentArtifactID
}

// readObservations reads the observations of one producer file strictly: a
// fragment file gives its proofs and nothing of its findings, which the
// evidence verdict reads; otherwise the file is a verification report. A file
// its reader refuses gives no observation.
func readObservations(fragments bool, data []byte) ([]features.VerificationObservation, []diag.Diagnostic) {
	if !fragments {
		report, findings := features.ParseAndValidateVerificationReport(data)
		if report == nil || diag.HasErrors(findings) {
			return nil, findings
		}
		return report.Observations, nil
	}
	parsed, findings := evidence.ParseFragments(data)
	if findings != nil {
		return nil, findings
	}
	var observations []features.VerificationObservation
	for _, fragment := range parsed {
		if fragment.Kind == evidence.FragmentKindProof {
			observations = append(observations, fragment.Observation())
		}
	}
	return observations, nil
}
