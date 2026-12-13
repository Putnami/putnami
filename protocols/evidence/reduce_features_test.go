package evidence

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
)

const evaluationInstant = "2026-08-18T10:00:00Z"

func evaluatedAt(t *testing.T) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, evaluationInstant)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func target(value float64) *float64 { return &value }

func acceptanceRequirement(checks ...string) features.Requirement {
	return features.Requirement{
		ID: "lifecycle", Stage: features.MaturityCoded, EvidenceKinds: []features.EvidenceKind{features.EvidenceKindAttestation},
		Verification: &features.VerificationCriterion{Kind: features.VerificationKindAcceptance, Checks: checks},
	}
}

func invocationThresholdRequirement() features.Requirement {
	return features.Requirement{
		ID: "flush-latency", Stage: features.MaturityCoded, EvidenceKinds: []features.EvidenceKind{features.EvidenceKindAttestation},
		Verification: &features.VerificationCriterion{
			Kind: features.VerificationKindThreshold, Checks: []string{"flush-benchmark"},
			Metric: "logger.flush.duration", Aggregation: features.AggregationP95, Operator: features.OperatorLte,
			Target: target(25), Unit: "ms", Window: &features.VerificationWindow{Kind: features.WindowKindInvocation},
		},
	}
}

func rollingThresholdRequirement() features.Requirement {
	return features.Requirement{
		ID: "delivery-slo", Stage: features.MaturityLiveVerified, EvidenceKinds: []features.EvidenceKind{features.EvidenceKindAttestation},
		Verification: &features.VerificationCriterion{
			Kind: features.VerificationKindThreshold, Checks: []string{"production-delivery-slo"},
			Metric: "logging.delivery.success", Aggregation: features.AggregationRatio, Operator: features.OperatorGte,
			Target: target(0.999), Unit: "ratio",
			Window:      &features.VerificationWindow{Kind: features.WindowKindRolling, Seconds: 2592000},
			Environment: "production", MaxAgeSeconds: 3600,
		},
	}
}

func statusObservation(requirement, check string, status features.ObservationStatus) features.VerificationObservation {
	return features.VerificationObservation{
		Feature: "logging/structured-logging", Requirement: requirement, Check: check, Status: status,
		Provenance: features.ObservationProvenance{Path: "logger_test.go", Symbol: "TestLogger"},
	}
}

func measuredObservation(requirement, check string, measurement features.ObservationMeasurement, window features.ObservedWindow, environment string) features.VerificationObservation {
	return features.VerificationObservation{
		Feature: "logging/structured-logging", Requirement: requirement, Check: check,
		Measurement: &measurement, Window: &window, Environment: environment,
		Provenance: features.ObservationProvenance{Path: "internal/slo/delivery.go", Symbol: "ObserveDeliverySLO"},
	}
}

func TestEvaluationJoinsOnRequirementIdentity(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "acceptance-verdicts", "evaluation-joins-spec-and-manifest-on-requirement-identity")
	requirements := []features.Requirement{
		acceptanceRequirement("flush-visits-every-sink"),
		{ID: "sink-wiring", Stage: features.MaturityWired, EvidenceKinds: []features.EvidenceKind{features.EvidenceKindCapability}},
	}
	spec := []features.SpecRequirement{
		{ID: "lifecycle", Text: features.SpecText{"Flushing a logger visits every configured sink."}},
		{ID: "sink-wiring", Text: features.SpecText{"A configured sink is wired before the first record."}},
		{ID: "retention", Text: features.SpecText{"A record stays retrievable for the configured retention period."}},
	}
	observations := []features.VerificationObservation{statusObservation("lifecycle", "flush-visits-every-sink", features.ObservationPassed)}

	results := EvaluateSpecRequirements("logging/structured-logging", spec, requirements, observations, evaluatedAt(t))
	want := map[string]features.RequirementVerificationState{
		"lifecycle":   features.RequirementVerified,
		"sink-wiring": features.RequirementUnexecutable,
		"retention":   features.RequirementUnmapped,
	}
	if len(results) != len(want) {
		t.Fatalf("evaluated %d requirements", len(results))
	}
	for _, result := range results {
		if result.State != want[result.Requirement] {
			t.Errorf("%s = %q, want %q", result.Requirement, result.State, want[result.Requirement])
		}
	}
	if !slices.IsSortedFunc(results, func(a, b features.SpecRequirementEvaluation) int {
		return strings.Compare(a.Requirement, b.Requirement)
	}) {
		t.Fatal("results are not deterministically ordered")
	}

	// An authored requirement without a textual counterpart is allowed and is
	// never invented into a spec statement.
	if len(results) != 3 || results[0].Requirement != "lifecycle" {
		t.Fatalf("unexpected join: %+v", results)
	}

	shuffled := EvaluateSpecRequirements("logging/structured-logging", []features.SpecRequirement{spec[2], spec[0], spec[1]}, requirements, observations, evaluatedAt(t))
	if !reflect.DeepEqual(results, shuffled) {
		t.Fatal("authored order changed the evaluation")
	}
}

func TestAcceptanceEvaluationRequiresEveryDeclaredCheck(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "acceptance-verdicts", "an-acceptance-requirement-needs-every-declared-check-to-pass")
	requirement := acceptanceRequirement("close-visits-every-sink", "flush-visits-every-sink")
	for _, test := range []struct {
		name         string
		observations []features.VerificationObservation
		want         features.RequirementVerificationState
		wantReason   string
	}{
		{
			name: "every check passes",
			observations: []features.VerificationObservation{
				statusObservation("lifecycle", "close-visits-every-sink", features.ObservationPassed),
				statusObservation("lifecycle", "flush-visits-every-sink", features.ObservationPassed),
			},
			want: features.RequirementVerified, wantReason: features.ReasonCheckPassed,
		},
		{
			name:         "one passing check cannot hide a missing one",
			observations: []features.VerificationObservation{statusObservation("lifecycle", "close-visits-every-sink", features.ObservationPassed)},
			want:         features.RequirementMissing, wantReason: features.ReasonCheckNotObserved,
		},
		{
			name: "a skipped check is missing",
			observations: []features.VerificationObservation{
				statusObservation("lifecycle", "close-visits-every-sink", features.ObservationPassed),
				statusObservation("lifecycle", "flush-visits-every-sink", features.ObservationSkipped),
			},
			want: features.RequirementMissing, wantReason: features.ReasonCheckSkipped,
		},
		{
			name: "any active contradiction wins",
			observations: []features.VerificationObservation{
				statusObservation("lifecycle", "close-visits-every-sink", features.ObservationFailed),
			},
			want: features.RequirementContradicted, wantReason: features.ReasonCheckFailed,
		},
		{
			name: "a duplicated check never resolves itself",
			observations: []features.VerificationObservation{
				statusObservation("lifecycle", "close-visits-every-sink", features.ObservationPassed),
				statusObservation("lifecycle", "close-visits-every-sink", features.ObservationFailed),
				statusObservation("lifecycle", "flush-visits-every-sink", features.ObservationPassed),
			},
			want: features.RequirementMissing, wantReason: features.ReasonDuplicateObservation,
		},
		{
			name:         "no observation at all",
			observations: nil,
			want:         features.RequirementMissing, wantReason: features.ReasonCheckNotObserved,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			evaluation := EvaluateRequirement("logging/structured-logging", requirement, test.observations, evaluatedAt(t))
			if evaluation.State != test.want {
				t.Fatalf("state = %q, want %q; checks: %+v", evaluation.State, test.want, evaluation.Checks)
			}
			reasons := make([]string, 0, len(evaluation.Checks))
			for _, check := range evaluation.Checks {
				reasons = append(reasons, check.Reason)
			}
			if !slices.Contains(reasons, test.wantReason) {
				t.Fatalf("reasons = %v, want %q", reasons, test.wantReason)
			}
			if !slices.IsSorted([]string{evaluation.Checks[0].Check, evaluation.Checks[len(evaluation.Checks)-1].Check}) {
				t.Fatal("checks are not deterministically ordered")
			}
		})
	}

	// An observation for a check no criterion declares is reported but never
	// grants support, and the declared checks still decide the state.
	observations := []features.VerificationObservation{
		statusObservation("lifecycle", "close-visits-every-sink", features.ObservationPassed),
		statusObservation("lifecycle", "flush-visits-every-sink", features.ObservationPassed),
		statusObservation("lifecycle", "undeclared-side-effect", features.ObservationPassed),
	}
	evaluation := EvaluateRequirement("logging/structured-logging", requirement, observations, evaluatedAt(t))
	if evaluation.State != features.RequirementVerified {
		t.Fatalf("undeclared observation changed the state: %q", evaluation.State)
	}
	if len(evaluation.Unexpected) != 1 || evaluation.Unexpected[0].Reason != features.ReasonUndeclaredCheck {
		t.Fatalf("undeclared observation was not reported: %+v", evaluation.Unexpected)
	}
	if _, granted := evaluation.Unexpected[0].EvidenceOutcome(); granted {
		t.Fatal("an undeclared observation granted evidence")
	}

	// Observations belonging to another feature or requirement never leak in.
	foreign := statusObservation("lifecycle", "close-visits-every-sink", features.ObservationPassed)
	foreign.Feature = "logging/flush-performance"
	if got := EvaluateRequirement("logging/structured-logging", requirement, []features.VerificationObservation{foreign}, evaluatedAt(t)); got.State != features.RequirementMissing {
		t.Fatalf("a foreign observation was joined: %q", got.State)
	}
}

func TestThresholdEvaluationRecomputesTheAuthoredObjective(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "objective-verdicts", "a-threshold-is-recomputed-from-the-measured-value")
	requirement := invocationThresholdRequirement()
	window := features.ObservedWindow{Start: "2026-08-18T09:59:00Z", End: evaluationInstant}
	measured := func(value float64) []features.VerificationObservation {
		return []features.VerificationObservation{measuredObservation("flush-latency", "flush-benchmark",
			features.ObservationMeasurement{Name: "logger.flush.duration", Aggregation: features.AggregationP95, Value: value, Unit: "ms"}, window, "")}
	}

	for _, test := range []struct {
		name     string
		operator features.VerificationOperator
		target   float64
		value    float64
		want     features.RequirementVerificationState
	}{
		{name: "below the ceiling", operator: features.OperatorLte, target: 25, value: 18.5, want: features.RequirementVerified},
		{name: "exactly at the ceiling", operator: features.OperatorLte, target: 25, value: 25, want: features.RequirementVerified},
		{name: "above the ceiling", operator: features.OperatorLte, target: 25, value: 25.000001, want: features.RequirementContradicted},
		{name: "exactly at the floor", operator: features.OperatorGte, target: 0.999, value: 0.999, want: features.RequirementVerified},
		{name: "below the floor", operator: features.OperatorGte, target: 0.999, value: 0.9989, want: features.RequirementContradicted},
		{name: "exact equality", operator: features.OperatorEq, target: 0, value: 0, want: features.RequirementVerified},
		{name: "near equality is not equality", operator: features.OperatorEq, target: 0, value: 1e-12, want: features.RequirementContradicted},
		{name: "negative objective met", operator: features.OperatorLte, target: -3, value: -4, want: features.RequirementVerified},
	} {
		t.Run(test.name, func(t *testing.T) {
			criterion := *requirement.Verification
			criterion.Operator, criterion.Target = test.operator, target(test.target)
			scoped := requirement
			scoped.Verification = &criterion
			evaluation := EvaluateRequirement("logging/structured-logging", scoped, measured(test.value), evaluatedAt(t))
			if evaluation.State != test.want {
				t.Fatalf("state = %q, want %q", evaluation.State, test.want)
			}
		})
	}

	// A producer may report that a benchmark did not run, but never that a
	// numeric objective passed: only the observed value can settle that.
	selfDeclared := []features.VerificationObservation{statusObservation("flush-latency", "flush-benchmark", features.ObservationPassed)}
	evaluation := EvaluateRequirement("logging/structured-logging", requirement, selfDeclared, evaluatedAt(t))
	if evaluation.State != features.RequirementMissing || evaluation.Checks[0].Reason != features.ReasonMeasurementMissing {
		t.Fatalf("a self-declared objective verdict was accepted: %q %+v", evaluation.State, evaluation.Checks)
	}
	skipped := []features.VerificationObservation{statusObservation("flush-latency", "flush-benchmark", features.ObservationSkipped)}
	if got := EvaluateRequirement("logging/structured-logging", requirement, skipped, evaluatedAt(t)); got.Checks[0].Reason != features.ReasonCheckSkipped {
		t.Fatalf("a skipped benchmark was not reported as skipped: %+v", got.Checks)
	}

	for _, test := range []struct {
		name       string
		mutate     func(*features.ObservationMeasurement)
		wantReason string
	}{
		{name: "another metric", mutate: func(m *features.ObservationMeasurement) { m.Name = "logger.write.duration" }, wantReason: features.ReasonMetricMismatch},
		{name: "another aggregation", mutate: func(m *features.ObservationMeasurement) { m.Aggregation = features.AggregationAvg }, wantReason: features.ReasonAggregationMismatch},
		{name: "another unit", mutate: func(m *features.ObservationMeasurement) { m.Unit = "s" }, wantReason: features.ReasonUnitMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			observations := measured(1)
			test.mutate(observations[0].Measurement)
			evaluation := EvaluateRequirement("logging/structured-logging", requirement, observations, evaluatedAt(t))
			if evaluation.State != features.RequirementMissing || evaluation.Checks[0].Reason != test.wantReason {
				t.Fatalf("state = %q reason = %q, want missing/%s", evaluation.State, evaluation.Checks[0].Reason, test.wantReason)
			}
			if _, granted := evaluation.Checks[0].EvidenceOutcome(); granted {
				t.Fatal("a mismatched measurement granted evidence")
			}
		})
	}
}

func TestRollingEvaluationEnforcesWindowEnvironmentAndFreshness(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "objective-verdicts", "a-rolling-objective-needs-a-current-window-in-the-declared-environment")
	requirement := rollingThresholdRequirement()
	measurement := features.ObservationMeasurement{Name: "logging.delivery.success", Aggregation: features.AggregationRatio, Value: 0.9994, Unit: "ratio"}
	observe := func(start, end, environment string) []features.VerificationObservation {
		return []features.VerificationObservation{measuredObservation("delivery-slo", "production-delivery-slo", measurement,
			features.ObservedWindow{Start: start, End: end}, environment)}
	}
	now := evaluatedAt(t)

	for _, test := range []struct {
		name       string
		start      string
		end        string
		env        string
		instant    time.Time
		want       features.RequirementVerificationState
		wantReason string
	}{
		{
			name: "current production window", start: "2026-07-19T10:00:00Z", end: evaluationInstant,
			env: "production", instant: now, want: features.RequirementVerified, wantReason: features.ReasonObjectiveMet,
		},
		{
			name: "exactly at the freshness bound", start: "2026-07-19T09:00:00Z", end: "2026-08-18T09:00:00Z",
			env: "production", instant: now, want: features.RequirementVerified, wantReason: features.ReasonObjectiveMet,
		},
		{
			name: "one second past the freshness bound", start: "2026-07-19T08:59:59Z", end: "2026-08-18T08:59:59Z",
			env: "production", instant: now, want: features.RequirementStale, wantReason: features.ReasonObservationExpired,
		},
		{
			name: "window shorter than declared", start: "2026-08-11T10:00:00Z", end: evaluationInstant,
			env: "production", instant: now, want: features.RequirementStale, wantReason: features.ReasonWindowTooShort,
		},
		{
			name: "another environment", start: "2026-07-19T10:00:00Z", end: evaluationInstant,
			env: "staging", instant: now, want: features.RequirementStale, wantReason: features.ReasonEnvironmentMismatch,
		},
		{
			name: "observed after the evaluation instant", start: "2026-07-19T10:00:00Z", end: "2026-08-18T10:00:01Z",
			env: "production", instant: now, want: features.RequirementStale, wantReason: features.ReasonObservationAhead,
		},
		{
			name: "no evaluation clock", start: "2026-07-19T10:00:00Z", end: evaluationInstant,
			env: "production", instant: time.Time{}, want: features.RequirementStale, wantReason: features.ReasonEvaluationInstantMissing,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			evaluation := EvaluateRequirement("logging/structured-logging", requirement, observe(test.start, test.end, test.env), test.instant)
			if evaluation.State != test.want || evaluation.Checks[0].Reason != test.wantReason {
				t.Fatalf("state = %q reason = %q, want %q/%s", evaluation.State, evaluation.Checks[0].Reason, test.want, test.wantReason)
			}
		})
	}

	// A current window whose objective is missed is a contradiction, not stale.
	missed := observe("2026-07-19T10:00:00Z", evaluationInstant, "production")
	missed[0].Measurement = &features.ObservationMeasurement{Name: measurement.Name, Aggregation: measurement.Aggregation, Value: 0.99, Unit: measurement.Unit}
	if got := EvaluateRequirement("logging/structured-logging", requirement, missed, now); got.State != features.RequirementContradicted {
		t.Fatalf("a missed current objective = %q", got.State)
	}

	// An unparsable window cannot be shown to cover the declared duration.
	unusable := observe("2026-07-19", evaluationInstant, "production")
	if got := EvaluateRequirement("logging/structured-logging", requirement, unusable, now); got.State != features.RequirementStale || got.Checks[0].Reason != features.ReasonWindowUnusable {
		t.Fatalf("unusable window = %q/%q", got.State, got.Checks[0].Reason)
	}
}

func TestAnUnauthoredObjectiveNeverProducesAVerdict(t *testing.T) {
	spectest.Proves(t, "features/feature-contracts", "objective-verdicts", "an-unauthored-objective-never-produces-a-verdict")
	// features.Manifest validation refuses a threshold without a target. A caller that
	// builds one directly must still get nothing rather than a verdict against
	// an objective nobody authored.
	requirement := invocationThresholdRequirement()
	requirement.Verification.Target = nil
	observations := []features.VerificationObservation{measuredObservation("flush-latency", "flush-benchmark",
		features.ObservationMeasurement{Name: "logger.flush.duration", Aggregation: features.AggregationP95, Value: 1, Unit: "ms"},
		features.ObservedWindow{Start: "2026-08-18T09:59:00Z", End: evaluationInstant}, "")}

	evaluation := EvaluateRequirement("logging/structured-logging", requirement, observations, evaluatedAt(t))
	if evaluation.State != features.RequirementMissing || evaluation.Checks[0].Reason != features.ReasonObjectiveUnauthored {
		t.Fatalf("state = %q reason = %q", evaluation.State, evaluation.Checks[0].Reason)
	}
	if _, granted := evaluation.Checks[0].EvidenceOutcome(); granted {
		t.Fatal("an unauthored objective granted evidence")
	}
}

func unsupportedHostObservation(requirement, check string, hosts ...string) features.VerificationObservation {
	observation := statusObservation(requirement, check, features.ObservationUnsupportedHost)
	observation.Hosts = hosts
	return observation
}

func TestAnUnsupportedHostCheckStaysMissing(t *testing.T) {
	requirement := acceptanceRequirement("close-visits-every-sink", "flush-visits-every-sink")
	evaluation := EvaluateRequirement("logging/structured-logging", requirement, []features.VerificationObservation{
		statusObservation("lifecycle", "close-visits-every-sink", features.ObservationPassed),
		unsupportedHostObservation("lifecycle", "flush-visits-every-sink", "linux"),
	}, time.Time{})
	if evaluation.State != features.RequirementMissing {
		t.Fatalf("state = %s, want missing", evaluation.State)
	}
	check := evaluation.Checks[1]
	if check.State != features.CheckMissing || check.Reason != features.ReasonCheckUnsupportedHost || !slices.Equal(check.Hosts, []string{"linux"}) {
		t.Fatalf("check = %+v, want missing with %s and hosts [linux]", check, features.ReasonCheckUnsupportedHost)
	}
	if _, supports := check.EvidenceOutcome(); supports {
		t.Error("an unsupported-host check granted evidence")
	}
}
