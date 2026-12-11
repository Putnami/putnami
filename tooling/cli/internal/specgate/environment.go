package specgate

import (
	"fmt"
	"sort"

	diag "go.putnami.dev/protocol/diagnostic"
	features "go.putnami.dev/protocol/features"
)

// The environment half of the gate.
//
// A threshold over a rolling window is measured by the environment its
// criterion names, from that environment's telemetry after deploy. A run
// measures one invocation, not the window, so no run proves it. When no
// observation of its check reached the evaluation, in the session or from an
// attester's cache entry, the gate leaves the requirement to its environment:
// it resolves unobserved, is warned and is never sanctioned. An observation of
// its check that did arrive is evaluated like any other, so a stale, skipped,
// failed, duplicated or contradicted one keeps blocking: features.Unobservable
// admits none of them.

// measuredByEnvironment reports whether criterion is a threshold over a
// rolling window. Validation requires such a criterion to name its environment
// and refuses an environment on any other criterion, so the window decides.
func measuredByEnvironment(criterion *features.VerificationCriterion) bool {
	return criterion != nil && criterion.Kind == features.VerificationKindThreshold &&
		criterion.Window != nil && criterion.Window.Kind == features.WindowKindRolling
}

// environmentMeasured maps each requirement of criteria that an environment
// measures to that environment.
func environmentMeasured(criteria features.SpecCriteriaGroup) map[string]string {
	measured := make(map[string]string)
	for _, requirement := range criteria.Requirements {
		if measuredByEnvironment(requirement.Verification) {
			measured[requirement.ID] = requirement.Verification.Environment
		}
	}
	return measured
}

// reclassifyEnvironmentMeasured leaves to their environment the requirements
// it measures whose only defect is a check no observation reported
// (features.Unobservable), and returns their indexes.
func reclassifyEnvironmentMeasured(verdicts []features.SpecRequirementVerdict, measured map[string]string) []int {
	var moved []int
	for i := range verdicts {
		if _, found := measured[verdicts[i].Requirement]; found && features.Unobservable(verdicts[i]) {
			verdicts[i].State = features.RequirementUnobserved
			moved = append(moved, i)
		}
	}
	return moved
}

// environmentMeasuredDiagnostic names, for the requirements left to their
// environment, each requirement and the environment that measures it, so the
// reader knows the requirement is decided after deploy rather than unproven.
func environmentMeasuredDiagnostic(feature, spec string, verdicts []features.SpecRequirementVerdict,
	moved []int, measured map[string]string) diag.Diagnostic {
	names := make([]string, 0, len(moved))
	for _, index := range moved {
		requirement := verdicts[index].Requirement
		names = append(names, fmt.Sprintf("%s (environment %s)", requirement, measured[requirement]))
	}
	sort.Strings(names)
	return diag.Warningf(features.WarningCodeUnobservedRequirement, spec,
		"%d requirement(s) of feature %q are measured by the environment each names, not by a run: %s. "+
			"Each is a threshold over a rolling window and no observation of its check arrived in this run, "+
			"so it is reported as unobserved and did not fail the run; that environment's telemetry "+
			"decides it after deploy.",
		len(moved), feature, joinBounded(names))
}
