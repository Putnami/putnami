package specgate

import (
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
)

// budgetCriteria is a spec group of one threshold requirement: at most 100
// processes, measured over one invocation.
func budgetCriteria() features.SpecCriteriaGroup {
	target := 100.0
	return features.SpecCriteriaGroup{
		Feature:          "cli/hot-path-budgets",
		Spec:             "tooling/cli/specs/hot-path-budgets.json",
		SpecRequirements: []string{"planning-processes"},
		Requirements: []features.Requirement{{
			ID: "planning-processes", Stage: features.MaturityCoded,
			EvidenceKinds: []features.EvidenceKind{features.EvidenceKindAttestation},
			Verification: &features.VerificationCriterion{
				Kind: features.VerificationKindThreshold, Checks: []string{"planning-starts-few-processes"},
				Metric: "planning.processes", Aggregation: features.AggregationValue,
				Operator: features.OperatorLte, Target: &target, Unit: "processes",
				Window: &features.VerificationWindow{Kind: features.WindowKindInvocation},
			},
		}},
	}
}

// budgetVerdicts evaluates the budget against one measured value.
func budgetVerdicts(t *testing.T, value float64) []features.SpecRequirementVerdict {
	t.Helper()
	criteria := budgetCriteria()
	verdicts, unexpected := evaluateVerdicts(criteria, []features.SpecRequirement{{ID: "planning-processes"}},
		[]features.VerificationObservation{{
			Feature: criteria.Feature, Requirement: "planning-processes", Check: "planning-starts-few-processes",
			Measurement: &features.ObservationMeasurement{
				Name: "planning.processes", Aggregation: features.AggregationValue, Value: value, Unit: "processes",
			},
			Window:     &features.ObservedWindow{Start: "2026-12-11T10:00:00Z", End: "2026-12-11T10:00:01Z"},
			Provenance: features.ObservationProvenance{Path: "budgets_test.go", Symbol: "TestThePlanningBudget"},
		}}, time.Date(2026, 12, 11, 10, 0, 2, 0, time.UTC))
	if len(unexpected) != 0 {
		t.Fatalf("unexpected observations: %v", unexpected)
	}
	return verdicts
}

func TestAMissedBudgetFailsWithTheMeasuredValueAndTheBudget(t *testing.T) {
	spectest.Proves(t, "cli/hot-path-budgets", "a-missed-budget-names-its-value-and-its-budget",
		"the-failure-names-the-measured-value-and-the-budget")
	criteria := budgetCriteria()

	if met := missedObjectiveDiagnostics(criteria, budgetVerdicts(t, 100)); len(met) != 0 {
		t.Fatalf("a measured value at its budget was reported missed: %v", met)
	}

	verdicts := budgetVerdicts(t, 112)
	missed := missedObjectiveDiagnostics(criteria, verdicts)
	if len(missed) != 1 || missed[0].Code != features.WarningCodeObjectiveMissed {
		t.Fatalf("missed objective findings = %v, want one %s", missed, features.WarningCodeObjectiveMissed)
	}
	want := `requirement "planning-processes" of feature "cli/hot-path-budgets": check "planning-starts-few-processes" measured planning.processes 112 processes, which misses its budget of at most 100 processes`
	if missed[0].Message != want {
		t.Errorf("finding = %q, want %q", missed[0].Message, want)
	}

	// Under enforce, the one failure of the project repeats the finding.
	blocked := features.SpecVerificationGroup{
		Project: "/tooling/cli", Feature: criteria.Feature, Mode: features.VerificationModeEnforce,
		Requirements: verdicts, Diagnostics: missed,
		Counts: features.CountSpecVerdicts(verdicts),
	}
	blocked.Blocked = features.GroupBlocks(blocked.Mode, verdicts, missed)
	if !blocked.Blocked {
		t.Fatal("a missed budget did not block its group under enforce")
	}
	record := &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{blocked}}
	if message := Sanctions(record)["/tooling/cli"].Message; !strings.Contains(message, want) || !strings.Contains(message, "contradicted 1") {
		t.Errorf("sanction %q does not carry the missed budget %q", message, want)
	}
	if warned := WarningMessages(record)["/tooling/cli"]; len(warned) != 0 {
		t.Errorf("a blocked group's missed budget was also warned: %v", warned)
	}

	// Under report, the run does not fail and still says it.
	reported := blocked
	reported.Mode, reported.Blocked = features.VerificationModeReport, false
	record = &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{reported}}
	if len(Sanctions(record)) != 0 {
		t.Error("a missed budget failed a report-mode run")
	}
	if warned := WarningMessages(record)["/tooling/cli"]; len(warned) != 1 || warned[0] != want {
		t.Errorf("report-mode warnings = %v, want the missed budget", warned)
	}
}

func TestOnlyAMissedThresholdIsNamedAsAMissedBudget(t *testing.T) {
	spectest.Proves(t, "cli/hot-path-budgets", "a-missed-budget-names-its-value-and-its-budget",
		"only-a-missed-threshold-is-named")
	criteria := budgetCriteria()
	verdicts := budgetVerdicts(t, 112)
	// An acceptance criterion and a missing criterion name no budget, and nor
	// does a violated check without a measurement.
	acceptance := criteria
	acceptance.Requirements = []features.Requirement{{ID: "planning-processes",
		Verification: &features.VerificationCriterion{Kind: features.VerificationKindAcceptance, Checks: []string{"planning-starts-few-processes"}}}}
	unverified := criteria
	unverified.Requirements = []features.Requirement{{ID: "planning-processes"}}
	unmeasured := []features.SpecRequirementVerdict{{Requirement: "planning-processes", Checks: []features.SpecCheckVerdict{{
		Check: "planning-starts-few-processes", State: features.CheckViolated, Reason: features.ReasonObjectiveMissed,
	}}}}
	for name, findings := range map[string]int{
		"acceptance": len(missedObjectiveDiagnostics(acceptance, verdicts)),
		"unverified": len(missedObjectiveDiagnostics(unverified, verdicts)),
		"unmeasured": len(missedObjectiveDiagnostics(criteria, unmeasured)),
	} {
		if findings != 0 {
			t.Errorf("%s: %d missed budget finding(s), want none", name, findings)
		}
	}
	for _, value := range []struct {
		value, against float64
		want           string
	}{
		{135.78333333333333, 120, "135.783"},
		{1000001, 1e6, "1000001"},
		{1e6, 1000001, "1000000"},
		{0.9989996, 0.999, "0.9989996"},
		{0.999, 0.9989996, "0.999"},
		{2, 1, "2"},
	} {
		if got := readableValue(value.value, value.against); got != value.want {
			t.Errorf("readableValue(%v, %v) = %q, want %q", value.value, value.against, got, value.want)
		}
	}
	for operator, words := range map[features.VerificationOperator]string{
		features.OperatorLte: "at most", features.OperatorGte: "at least", features.OperatorEq: "exactly",
	} {
		if operatorWords[operator] != words {
			t.Errorf("operator %s reads %q, want %q", operator, operatorWords[operator], words)
		}
	}
}
