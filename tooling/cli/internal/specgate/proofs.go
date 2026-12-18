package specgate

import (
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
)

// observationArtifact reports whether an artifact a producer reports carries
// observations: its evidence fragment file, whose proofs are observations.
func observationArtifact(id string) bool {
	return id == evidence.FragmentArtifactID
}

// readObservations reads the proofs of one producer's fragment file strictly,
// and nothing of its findings, which the evidence verdict reads. A file its
// reader refuses gives no observation.
func readObservations(data []byte) ([]features.VerificationObservation, []diag.Diagnostic) {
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
