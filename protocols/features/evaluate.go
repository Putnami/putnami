package features

// RequirementVerificationState is the closed executable-verification vocabulary
// reported for one textual spec requirement.
//
// It answers one question only: does the run that just executed prove the
// sentence the team agreed to? Durable evidence freshness and maturity stay
// with the repository evidence resolver, which remains the only state reducer
// over committed evidence. Nothing here derives a maturity stage.
type RequirementVerificationState string

const (
	// RequirementUnmapped says no feature requirement shares the spec
	// requirement's ID, so nothing can execute it.
	RequirementUnmapped RequirementVerificationState = "unmapped"
	// RequirementUnexecutable says the same-ID feature requirement exists but
	// declares no machine verification criterion.
	RequirementUnexecutable RequirementVerificationState = "unexecutable"
	// RequirementMissing says an expected check or measurement did not run, was
	// skipped, or was reported in a shape the criterion cannot accept.
	RequirementMissing RequirementVerificationState = "missing"
	// RequirementStale says the only support available is outside the declared
	// rolling window, environment, or freshness bound.
	RequirementStale RequirementVerificationState = "stale"
	// RequirementContradicted says an active check failed or an objective was
	// missed.
	RequirementContradicted RequirementVerificationState = "contradicted"
	// RequirementUnobserved says every unresolved check of the requirement had
	// NO observation source in this run's scope at all — no producer reported
	// on it, and none could be consulted. It is deliberately distinct from
	// RequirementMissing, which means a source WAS consulted and still did not
	// support the check.
	//
	// The pure evaluator never returns it: with no observations, "nothing ran"
	// must keep reading as missing (RequirementMissing) so a reader replaying a
	// record cannot mistake absence for an excuse. Only a collector that knows
	// which producers were in scope — and therefore that a source was never
	// consulted rather than consulted and silent — may reclassify a missing
	// requirement into this state, and GroupBlocks does not block on it. A
	// reader replaying a record accepts the state only where Unobservable holds
	// for the evaluator's own verdict.
	RequirementUnobserved RequirementVerificationState = "unobserved"
	// RequirementUnsupportedHost says every unresolved check of the requirement
	// was reported unsupported-host, naming only hosts other than the one the
	// gate runs on. Like RequirementUnobserved it is never returned by the pure
	// evaluator, which keeps such a check missing; only a collector that knows
	// its own host may reclassify a requirement into it, where
	// UnsupportedOnHost holds, and GroupBlocks does not block on it. On a host
	// an observation names, the check stays missing and blocks.
	RequirementUnsupportedHost RequirementVerificationState = "unsupported-host"
	// RequirementVerified says every expected check passed, or the current
	// objective was met, with no contradiction.
	RequirementVerified RequirementVerificationState = "verified"
)

// ValidRequirementVerificationStates is the closed vocabulary a persisted
// record may carry. It is exported so the record's strict reader and every
// surface that renders a state branch on ONE set, rather than each on a
// private switch that silently ignores a value it does not know.
//
// The record's protocol version is NOT bumped when a state is added. The
// version selects the document SHAPE, and the shape is unchanged; an older
// reader still parses every member it knows and reads the state as an opaque
// string, which degrades a roll-up count at worst. Bumping instead would make
// every older reader refuse the whole record — a strictly worse failure for a
// derived audit document.
var ValidRequirementVerificationStates = map[RequirementVerificationState]bool{
	RequirementUnmapped:        true,
	RequirementUnexecutable:    true,
	RequirementMissing:         true,
	RequirementStale:           true,
	RequirementContradicted:    true,
	RequirementVerified:        true,
	RequirementUnobserved:      true,
	RequirementUnsupportedHost: true,
}

// CheckState is the closed per-check classification of one declared check.
type CheckState string

const (
	// CheckSatisfied is a passing acceptance check or a met objective.
	CheckSatisfied CheckState = "satisfied"
	// CheckViolated is a failing acceptance check or a missed objective.
	CheckViolated CheckState = "violated"
	// CheckMissing is a declared check with no usable observation.
	CheckMissing CheckState = "missing"
	// CheckStale is an observation outside the declared window, environment, or
	// freshness bound.
	CheckStale CheckState = "stale"
	// CheckUnclassified is an observation the criterion cannot interpret. It
	// never grants support.
	CheckUnclassified CheckState = "unclassified"
)

// Stable bounded reason codes. They are automation vocabulary, so they never
// echo authored text, paths, or observed values.
const (
	ReasonCheckNotObserved         = "check-not-observed"
	ReasonCheckSkipped             = "check-skipped"
	ReasonCheckUnsupportedHost     = "check-unsupported-host"
	ReasonCheckFailed              = "check-failed"
	ReasonCheckPassed              = "check-passed"
	ReasonObjectiveMet             = "objective-met"
	ReasonObjectiveMissed          = "objective-missed"
	ReasonMeasurementMissing       = "measurement-missing"
	ReasonMeasurementUnexpected    = "measurement-unexpected"
	ReasonMetricMismatch           = "metric-mismatch"
	ReasonAggregationMismatch      = "aggregation-mismatch"
	ReasonUnitMismatch             = "unit-mismatch"
	ReasonEnvironmentMismatch      = "environment-mismatch"
	ReasonWindowTooShort           = "window-too-short"
	ReasonWindowUnusable           = "window-unusable"
	ReasonObjectiveUnauthored      = "objective-unauthored"
	ReasonObservationExpired       = "observation-expired"
	ReasonObservationAhead         = "observation-ahead-of-evaluation"
	ReasonEvaluationInstantMissing = "evaluation-instant-missing"
	ReasonUndeclaredCheck          = "undeclared-check"
	ReasonDuplicateObservation     = "duplicate-observation"
)

// CheckEvaluation is the deterministic classification of one check.
type CheckEvaluation struct {
	// Check is the declared or observed check identity.
	Check string
	// State is the closed per-check classification.
	State CheckState
	// Reason is a stable bounded reason code explaining State.
	Reason string
	// Measurement echoes the observed aggregate of a threshold check.
	Measurement *ObservationMeasurement
	// Provenance echoes the reported declaration location, when one was observed.
	Provenance *ObservationProvenance
	// Hosts echoes the hosts an unsupported-host observation names.
	Hosts []string
}

// EvidenceOutcome maps one check classification onto the durable evidence
// vocabulary. The second result is false when the check grants neither support
// nor a contradiction, so an adapter emits no record at all rather than an
// empty one.
func (evaluation CheckEvaluation) EvidenceOutcome() (EvidenceOutcome, bool) {
	switch evaluation.State {
	case CheckSatisfied:
		return EvidenceOutcomeSupports, true
	case CheckViolated:
		return EvidenceOutcomeContradicts, true
	default:
		return "", false
	}
}

// RequirementEvaluation is the deterministic result of joining one authored
// criterion with the observations reported for it.
type RequirementEvaluation struct {
	// Feature is the exact feature identity the requirement belongs to.
	Feature string
	// Requirement is the feature-local requirement identity.
	Requirement string
	// State is the executable-verification state of the requirement.
	State RequirementVerificationState
	// Stage is the maturity stage the requirement contributes to.
	Stage MaturityStage
	// Kind is the verification family the criterion declares.
	Kind VerificationKind
	// Checks classifies every declared check, sorted by check identity.
	Checks []CheckEvaluation
	// Unexpected lists observations for checks the criterion never declared,
	// sorted by check identity. They are reported for review and never grant
	// support.
	Unexpected []CheckEvaluation
}

// AttestationClaim returns the automated claim code an adapter uses when it
// turns this evaluation into an in-memory evidence record.
func (criterion VerificationCriterion) AttestationClaim() AttestationClaim {
	if criterion.Kind == VerificationKindThreshold {
		return AttestationClaimObjectiveMet
	}
	return AttestationClaimAcceptance
}

// SpecRequirementEvaluation is one textual requirement joined to the same
// feature's authored requirement of the same ID.
type SpecRequirementEvaluation struct {
	// Feature is the exact feature identity the spec details.
	Feature string
	// Requirement is the shared spec-local and feature-local requirement ID.
	Requirement string
	// State is the executable-verification state of the textual requirement.
	State RequirementVerificationState
	// Evaluation carries the per-check detail. It is nil when the requirement is
	// unmapped or has no criterion to execute.
	Evaluation *RequirementEvaluation
}
