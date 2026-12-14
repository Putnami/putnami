package evidence

import (
	"sort"
	"time"

	features "go.putnami.dev/protocol/features"
)

// The reduction of a requirement's observations to its state: the one rule
// the CLI's spec gate and Delivery share. It moved here from
// go.putnami.dev/protocol/features, which keeps the vocabulary it answers in.

// EvaluateRequirement classifies the observations reported for one authored
// criterion. It is pure: it reads no filesystem, no clock, and no CLI state.
//
// At is the evaluation instant and is used only by rolling freshness. Passing
// the zero instant with a rolling criterion is treated as an absent clock and
// resolves stale, because a gate must not read an unbounded observation as
// current.
func EvaluateRequirement(feature string, requirement features.Requirement, observations []features.VerificationObservation, at time.Time) features.RequirementEvaluation {
	evaluation := features.RequirementEvaluation{Feature: feature, Requirement: requirement.ID, Stage: requirement.Stage}
	if requirement.Verification == nil {
		evaluation.State = features.RequirementUnexecutable
		return evaluation
	}
	criterion := *requirement.Verification
	evaluation.Kind = criterion.Kind

	declared := make(map[string]bool, len(criterion.Checks))
	for _, check := range criterion.Checks {
		declared[check] = true
	}
	observed, duplicated := indexObservations(feature, requirement.ID, observations)

	checks := make([]features.CheckEvaluation, 0, len(declared))
	for _, check := range sortedKeys(declared) {
		checks = append(checks, evaluateCheck(check, criterion, observed[check], duplicated[check], at))
	}
	evaluation.Checks = checks

	for _, check := range sortedKeys(observed) {
		if declared[check] {
			continue
		}
		observation := observed[check]
		evaluation.Unexpected = append(evaluation.Unexpected, features.CheckEvaluation{
			Check:       check,
			State:       features.CheckUnclassified,
			Reason:      features.ReasonUndeclaredCheck,
			Measurement: copyMeasurement(observation.Measurement),
			Provenance:  &features.ObservationProvenance{Path: observation.Provenance.Path, Symbol: observation.Provenance.Symbol},
		})
	}
	evaluation.State = reduceCheckStates(checks)
	return evaluation
}

// copyMeasurement keeps an evaluation independent of the report it read, so a
// caller that inspects a result cannot reach back into the observation.
func copyMeasurement(measurement *features.ObservationMeasurement) *features.ObservationMeasurement {
	if measurement == nil {
		return nil
	}
	copied := *measurement
	return &copied
}

// indexObservations selects the observations that belong to one requirement and
// records which checks were reported more than once. A repeated check is never
// resolved by preferring one report: a duplicate is exactly the case where two
// producers could disagree, so it is reported and blocks instead.
func indexObservations(feature, requirement string, observations []features.VerificationObservation) (map[string]features.VerificationObservation, map[string]bool) {
	observed := make(map[string]features.VerificationObservation)
	duplicated := make(map[string]bool)
	for _, observation := range observations {
		if observation.Feature != feature || observation.Requirement != requirement {
			continue
		}
		if _, exists := observed[observation.Check]; exists {
			duplicated[observation.Check] = true
			continue
		}
		observed[observation.Check] = observation
	}
	return observed, duplicated
}

func evaluateCheck(check string, criterion features.VerificationCriterion, observation features.VerificationObservation, duplicated bool, at time.Time) features.CheckEvaluation {
	evaluation := features.CheckEvaluation{Check: check}
	if duplicated {
		evaluation.State, evaluation.Reason = features.CheckUnclassified, features.ReasonDuplicateObservation
		return evaluation
	}
	if observation.Check == "" {
		evaluation.State, evaluation.Reason = features.CheckMissing, features.ReasonCheckNotObserved
		return evaluation
	}
	evaluation.Provenance = &features.ObservationProvenance{Path: observation.Provenance.Path, Symbol: observation.Provenance.Symbol}
	evaluation.Measurement = copyMeasurement(observation.Measurement)
	if observation.Status == features.ObservationSkipped {
		evaluation.State, evaluation.Reason = features.CheckMissing, features.ReasonCheckSkipped
		return evaluation
	}
	if observation.Status == features.ObservationUnsupportedHost {
		// The check did not run here. It stays missing whatever the host: only
		// a collector that knows the host it runs on may set it apart.
		evaluation.State, evaluation.Reason = features.CheckMissing, features.ReasonCheckUnsupportedHost
		evaluation.Hosts = append([]string(nil), observation.Hosts...)
		sort.Strings(evaluation.Hosts)
		return evaluation
	}
	if criterion.Kind == features.VerificationKindAcceptance {
		return evaluateAcceptanceCheck(evaluation, observation)
	}
	return evaluateThresholdCheck(evaluation, criterion, observation, at)
}

func evaluateAcceptanceCheck(evaluation features.CheckEvaluation, observation features.VerificationObservation) features.CheckEvaluation {
	switch observation.Status {
	case features.ObservationPassed:
		evaluation.State, evaluation.Reason = features.CheckSatisfied, features.ReasonCheckPassed
	case features.ObservationFailed:
		evaluation.State, evaluation.Reason = features.CheckViolated, features.ReasonCheckFailed
	default:
		// A measurement answers a question an acceptance criterion never asked.
		evaluation.State, evaluation.Reason = features.CheckUnclassified, features.ReasonMeasurementUnexpected
	}
	return evaluation
}

func evaluateThresholdCheck(evaluation features.CheckEvaluation, criterion features.VerificationCriterion, observation features.VerificationObservation, at time.Time) features.CheckEvaluation {
	// A producer may report that a benchmark did not run, but never that it
	// passed: the verdict for a numeric objective is recomputed here from the
	// authored target, so a self-declared status is not usable support.
	if observation.Measurement == nil {
		evaluation.State, evaluation.Reason = features.CheckUnclassified, features.ReasonMeasurementMissing
		return evaluation
	}
	measurement := *observation.Measurement
	switch {
	case measurement.Name != criterion.Metric:
		evaluation.State, evaluation.Reason = features.CheckUnclassified, features.ReasonMetricMismatch
		return evaluation
	case measurement.Aggregation != criterion.Aggregation:
		evaluation.State, evaluation.Reason = features.CheckUnclassified, features.ReasonAggregationMismatch
		return evaluation
	case measurement.Unit != criterion.Unit:
		evaluation.State, evaluation.Reason = features.CheckUnclassified, features.ReasonUnitMismatch
		return evaluation
	}
	if criterion.Window != nil && criterion.Window.Kind == features.WindowKindRolling {
		if reason, stale := rollingStaleReason(criterion, observation, at); stale {
			evaluation.State, evaluation.Reason = features.CheckStale, reason
			return evaluation
		}
	}
	// A criterion without a target is refused by manifest validation. Reaching
	// here means the caller built one directly, so the check grants nothing
	// rather than reporting a verdict against an objective nobody authored.
	if criterion.Target == nil {
		evaluation.State, evaluation.Reason = features.CheckUnclassified, features.ReasonObjectiveUnauthored
		return evaluation
	}
	if satisfiesTarget(measurement.Value, criterion.Operator, *criterion.Target) {
		evaluation.State, evaluation.Reason = features.CheckSatisfied, features.ReasonObjectiveMet
		return evaluation
	}
	evaluation.State, evaluation.Reason = features.CheckViolated, features.ReasonObjectiveMissed
	return evaluation
}

// rollingStaleReason decides whether a rolling observation is still current.
// The observation must have been taken in the declared environment, must cover
// at least the declared duration, and must be no older than the declared
// freshness bound at the evaluation instant.
func rollingStaleReason(criterion features.VerificationCriterion, observation features.VerificationObservation, at time.Time) (string, bool) {
	if observation.Environment != criterion.Environment {
		return features.ReasonEnvironmentMismatch, true
	}
	start, startErr := time.Parse(time.RFC3339, windowBound(observation.Window, true))
	end, endErr := time.Parse(time.RFC3339, windowBound(observation.Window, false))
	if startErr != nil || endErr != nil {
		return features.ReasonWindowUnusable, true
	}
	if end.Sub(start) < time.Duration(criterion.Window.Seconds)*time.Second {
		return features.ReasonWindowTooShort, true
	}
	if at.IsZero() {
		return features.ReasonEvaluationInstantMissing, true
	}
	if end.After(at) {
		return features.ReasonObservationAhead, true
	}
	if at.Sub(end) > time.Duration(criterion.MaxAgeSeconds)*time.Second {
		return features.ReasonObservationExpired, true
	}
	return "", false
}

func windowBound(window *features.ObservedWindow, start bool) string {
	if window == nil {
		return ""
	}
	if start {
		return window.Start
	}
	return window.End
}

// satisfiesTarget compares an observed aggregate to the authored objective.
// Equality is exact: an authored target is a reviewed number, and silently
// widening it with a tolerance would let a producer choose its own margin.
func satisfiesTarget(value float64, operator features.VerificationOperator, target float64) bool {
	switch operator {
	case features.OperatorEq:
		return value == target
	case features.OperatorLte:
		return value <= target
	case features.OperatorGte:
		return value >= target
	default:
		return false
	}
}

// reduceCheckStates folds declared-check states into one requirement state. An
// active contradiction always wins, and one passing check can never hide a
// check that did not run.
func reduceCheckStates(checks []features.CheckEvaluation) features.RequirementVerificationState {
	if len(checks) == 0 {
		return features.RequirementMissing
	}
	state := features.RequirementVerified
	for _, check := range checks {
		switch check.State {
		case features.CheckViolated:
			return features.RequirementContradicted
		case features.CheckMissing, features.CheckUnclassified:
			state = features.RequirementMissing
		case features.CheckStale:
			if state != features.RequirementMissing {
				state = features.RequirementStale
			}
		}
	}
	return state
}

// EvaluateSpecRequirements joins one spec's textual requirements to the same
// feature's authored requirements and the observations reported for them. The
// join key is the requirement ID, so a sentence becomes executable only when
// the feature declares a requirement with that exact ID and a criterion.
//
// features.Feature requirements without a matching textual requirement are deliberately
// left alone: they express maturity evidence the spec never states. Results are
// returned sorted by requirement ID so two callers reading the same inputs in a
// different order report the same thing.
func EvaluateSpecRequirements(feature string, specRequirements []features.SpecRequirement, requirements []features.Requirement, observations []features.VerificationObservation, at time.Time) []features.SpecRequirementEvaluation {
	byID := make(map[string]features.Requirement, len(requirements))
	for _, requirement := range requirements {
		if _, exists := byID[requirement.ID]; !exists {
			byID[requirement.ID] = requirement
		}
	}
	results := make([]features.SpecRequirementEvaluation, 0, len(specRequirements))
	for _, specRequirement := range specRequirements {
		result := features.SpecRequirementEvaluation{Feature: feature, Requirement: specRequirement.ID}
		requirement, mapped := byID[specRequirement.ID]
		switch {
		case !mapped:
			result.State = features.RequirementUnmapped
		case requirement.Verification == nil:
			result.State = features.RequirementUnexecutable
		default:
			evaluation := EvaluateRequirement(feature, requirement, observations, at)
			result.State, result.Evaluation = evaluation.State, &evaluation
		}
		results = append(results, result)
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Requirement < results[j].Requirement })
	return results
}

// sortedKeys returns the keys of values in ascending order.
func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
