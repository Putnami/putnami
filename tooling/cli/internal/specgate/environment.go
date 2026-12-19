package specgate

import (
	"fmt"
	"sort"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
	features "go.putnami.dev/protocol/features"
)

// The environment half of the gate.
//
// A threshold over a rolling window is measured by the environment its
// criterion names, from that environment's telemetry after deploy. A run
// measures one invocation, not the window, so no run proves it. When no
// observation of its check reached the gate, in the session or from an
// attester's cache entry, the gate leaves the requirement to its environment:
// it resolves unobserved, is warned and is never sanctioned. An observation of
// its check that did arrive is evaluated like any other, so a stale, skipped,
// failed, duplicated or contradicted one keeps blocking: features.Unobservable
// admits none of them. An observation that arrived and could not be read, in a
// report the gate refused or with a provenance it dropped, arrived all the
// same: the requirement it may name stays missing and keeps blocking.

// measuredByEnvironment reports whether criterion is a threshold over a
// rolling window. Validation requires such a criterion to name its environment
// and refuses an environment on any other criterion, so the window decides.
func measuredByEnvironment(criterion *features.VerificationCriterion) bool {
	return criterion != nil && criterion.Kind == features.VerificationKindThreshold &&
		criterion.Window != nil && criterion.Window.Kind == features.WindowKindRolling
}

// environmentMeasured maps each requirement of criteria that an environment
// measures to that environment, except a requirement unread evidence the
// owner's scope admits may hold an observation of.
func environmentMeasured(criteria features.SpecCriteriaGroup, unread unreadEvidence, scope *scopeOf) map[string]string {
	measured := make(map[string]string)
	for _, requirement := range criteria.Requirements {
		if measuredByEnvironment(requirement.Verification) && !unread.mayHold(criteria.Feature, requirement.ID, scope) {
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

// environmentMeasuredDiagnostics is one warning per requirement left to its
// environment, naming the requirement and the environment that measures it,
// so the reader knows it is decided after deploy rather than unproven. Its
// field is environmentField, which leftToEnvironment reads back.
func environmentMeasuredDiagnostics(feature, spec string, verdicts []features.SpecRequirementVerdict,
	moved []int, measured map[string]string) []diag.Diagnostic {
	diagnostics := make([]diag.Diagnostic, 0, len(moved))
	for _, index := range moved {
		requirement := verdicts[index].Requirement
		environment := measured[requirement]
		diagnostics = append(diagnostics, diag.Warningf(features.WarningCodeUnobservedRequirement,
			environmentField(spec, requirement),
			"requirement %q of feature %q is measured by the environment it names, %s, not by a run. "+
				"It is a threshold over a rolling window and no observation of its check arrived in this run, "+
				"so it is reported as unobserved and did not fail the run; the telemetry of %s decides it "+
				"after deploy.",
			requirement, feature, environment, environment))
	}
	return diagnostics
}

// environmentField locates a requirement of a spec: the spec's path, then the
// requirement.
func environmentField(spec, requirement string) string {
	return spec + "#" + requirement
}

// leftToEnvironment returns the requirements of group that the gate left to
// their environment: the unobserved rows an environment warning names.
func leftToEnvironment(group features.SpecVerificationGroup) map[string]bool {
	named := make(map[string]bool)
	for _, finding := range group.Diagnostics {
		if finding.Code != features.WarningCodeUnobservedRequirement || finding.Severity != diag.Warning {
			continue
		}
		if requirement, found := strings.CutPrefix(finding.Field, group.Spec+"#"); found {
			named[requirement] = true
		}
	}
	left := make(map[string]bool)
	for _, verdict := range group.Requirements {
		if verdict.State == features.RequirementUnobserved && named[verdict.Requirement] {
			left[verdict.Requirement] = true
		}
	}
	return left
}

// environmentClause states, in a failure, the requirements of the failing
// project that were left to their environment.
func environmentClause(count int) string {
	switch count {
	case 0:
		return ""
	case 1:
		return "; a further 1 is measured by the environment it names, not by a run, and was warned, not sanctioned"
	}
	return fmt.Sprintf("; a further %d are measured by the environment each names, not by a run, "+
		"and were warned, not sanctioned", count)
}

// unreadEvidence is what reached the gate and could not be read: the projects
// whose declared report was refused, which may have carried any requirement
// their reports reach, and the requirements an observation named that was
// dropped.
type unreadEvidence struct {
	reporters    map[string]bool
	requirements map[string]bool
	// stales holds, per project, the message that names its extension when
	// it still declares the withdrawn report.
	stales map[string]string
}

// stale records that project's extension declares the withdrawn report.
func (unread *unreadEvidence) stale(project, message string) {
	if unread.stales == nil {
		unread.stales = make(map[string]string)
	}
	unread.stales[project] = message
}

// staleIn returns, sorted by project, an error on spec for each project the
// scope admits whose extension declares the withdrawn report.
func (unread unreadEvidence) staleIn(spec string, scope *scopeOf) []diag.Diagnostic {
	projects := make([]string, 0, len(unread.stales))
	for project := range unread.stales {
		if scope.admits(project) {
			projects = append(projects, project)
		}
	}
	sort.Strings(projects)
	findings := make([]diag.Diagnostic, 0, len(projects))
	for _, project := range projects {
		findings = append(findings, diag.Errorf(features.ErrorCodeInvalidObservation, spec, "%s", unread.stales[project]))
	}
	return findings
}

// refuse records that project's declared report could not be read.
func (unread *unreadEvidence) refuse(project string) {
	if unread.reporters == nil {
		unread.reporters = make(map[string]bool)
	}
	unread.reporters[project] = true
}

// drop records that observation was dropped.
func (unread *unreadEvidence) drop(observation features.VerificationObservation) {
	if unread.requirements == nil {
		unread.requirements = make(map[string]bool)
	}
	unread.requirements[requirementKey(observation.Feature, observation.Requirement)] = true
}

// with returns the union of two records without changing either: the
// session's is shared by every group.
func (unread unreadEvidence) with(other unreadEvidence) unreadEvidence {
	union := unreadEvidence{}
	for _, record := range []unreadEvidence{unread, other} {
		for project := range record.reporters {
			union.refuse(project)
		}
		for project, message := range record.stales {
			union.stale(project, message)
		}
		for key := range record.requirements {
			if union.requirements == nil {
				union.requirements = make(map[string]bool)
			}
			union.requirements[key] = true
		}
	}
	return union
}

// mayHold reports whether unread evidence may hold an observation of a
// requirement: an observation naming it was dropped, or a project the
// owner's scope admits had its report refused.
func (unread unreadEvidence) mayHold(feature, requirement string, scope *scopeOf) bool {
	if unread.requirements[requirementKey(feature, requirement)] {
		return true
	}
	for project := range unread.reporters {
		if scope.admits(project) {
			return true
		}
	}
	return false
}

func requirementKey(feature, requirement string) string {
	return feature + "\x00" + requirement
}
