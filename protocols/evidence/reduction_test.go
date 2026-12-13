package evidence

import (
	"testing"
	"time"

	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
)

const reductionFeature = "evidence/proof-reduction"

// reduce is the reduction the CLI's spec gate and Delivery both call.
func reduce(checks []string, observations ...features.VerificationObservation) features.RequirementEvaluation {
	requirement := features.Requirement{ID: "issue", Stage: features.MaturityCoded,
		Verification: &features.VerificationCriterion{Kind: features.VerificationKindAcceptance, Checks: checks}}
	return features.EvaluateRequirement("billing/invoicing", requirement, observations, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
}

func observed(check string, status features.ObservationStatus, path string) features.VerificationObservation {
	return features.VerificationObservation{Feature: "billing/invoicing", Requirement: "issue", Check: check,
		Status: status, Provenance: features.ObservationProvenance{Path: path}}
}

func TestReduction_OnlyEverySatisfiedCheckVerifies(t *testing.T) {
	spectest.Proves(t, reductionFeature, "a-requirement-is-verified-when-every-check-holds", "only-every-satisfied-check-verifies")
	both := reduce([]string{"issue", "void"},
		observed("issue", features.ObservationPassed, "a_test.go"), observed("void", features.ObservationPassed, "b_test.go"))
	if both.State != features.RequirementVerified {
		t.Fatalf("every check passed: state = %s, want verified", both.State)
	}
	one := reduce([]string{"issue", "void"}, observed("issue", features.ObservationPassed, "a_test.go"))
	if one.State == features.RequirementVerified {
		t.Fatal("one unobserved check: the requirement is verified")
	}
	// An observation of another requirement, or of a check the criterion does
	// not declare, grants nothing.
	other := observed("void", features.ObservationPassed, "b_test.go")
	other.Requirement = "refund"
	undeclared := reduce([]string{"issue", "void"},
		observed("issue", features.ObservationPassed, "a_test.go"), other, observed("extra", features.ObservationPassed, "c_test.go"))
	if undeclared.State != features.RequirementMissing || len(undeclared.Unexpected) != 1 {
		t.Fatalf("state = %s, unexpected = %+v, want missing with the undeclared check reported", undeclared.State, undeclared.Unexpected)
	}
}

func TestReduction_AFailedCheckContradictsAndAMissingOneLeavesItMissing(t *testing.T) {
	spectest.Proves(t, reductionFeature, "a-requirement-is-verified-when-every-check-holds",
		"a-failed-check-contradicts-and-a-missing-one-leaves-it-missing")
	failed := reduce([]string{"issue", "void"},
		observed("issue", features.ObservationFailed, "a_test.go"), observed("void", features.ObservationPassed, "b_test.go"))
	if failed.State != features.RequirementContradicted {
		t.Fatalf("a failed check: state = %s, want contradicted", failed.State)
	}
	for name, evaluation := range map[string]features.RequirementEvaluation{
		"unobserved": reduce([]string{"issue"}),
		"skipped":    reduce([]string{"issue"}, observed("issue", features.ObservationSkipped, "a_test.go")),
	} {
		if evaluation.State != features.RequirementMissing {
			t.Errorf("%s: state = %s, want missing", name, evaluation.State)
		}
	}
}

func TestReduction_ASecondObservationOfACheckLeavesItADuplicate(t *testing.T) {
	spectest.Proves(t, reductionFeature, "two-observations-of-one-check-block", "a-second-observation-of-a-check-leaves-it-a-duplicate")
	// Two passing observations of one check, as a JUnit case and a spectest
	// binding would state, from two declarations.
	evaluation := reduce([]string{"issue"},
		observed("issue", features.ObservationPassed, "src/test/IssueTest.java"),
		observed("issue", features.ObservationPassed, "issue_test.go"))
	if evaluation.State != features.RequirementMissing {
		t.Fatalf("state = %s, want missing", evaluation.State)
	}
	if check := evaluation.Checks[0]; check.Reason != features.ReasonDuplicateObservation || check.State == features.CheckSatisfied {
		t.Fatalf("check = %+v, want an unsatisfied duplicate", check)
	}
}
