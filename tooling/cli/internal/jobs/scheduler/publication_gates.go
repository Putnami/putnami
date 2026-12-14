package scheduler

import (
	"context"
	"fmt"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/sdk/extension/releaseset"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
)

// PlanProcessCapabilityGates materializes the captured runner-owned AFTER
// contract as functional dependencies. Authorization remains a separate check
// of the final DAG, and the scheduler still requires successful gate results.
// Repository-owned environment and serialization edges supply no authority.
//
// A release-set member publication is not gated here: it flows from
// its own package chain, and the release-set stamp — the finalizer, or the
// same-session barrier — is what waits for every gate command and every
// publication. The barrier itself, a deploy, and any protected job outside a
// release set keep the AFTER gate.
func PlanProcessCapabilityGates(ctx context.Context, planned []*jobmodel.ScheduledJob) error {
	capabilities := processCapabilitiesFromContext(ctx)
	if capabilities == nil || capabilities.cloudToken == "" || capabilities.after == "" {
		return nil
	}
	commands, err := parseCapabilityAfter(capabilities.after)
	if err != nil {
		return err
	}
	leaves := capabilityLeavesByCommand(planned)
	var required []string
	for _, command := range commands {
		required = append(required, leaves[command]...)
	}
	required = jobmodel.DedupeSorted(required)
	// Validate the candidate before changing the caller's graph. A gate that
	// depends on a protected write must remain an error, never a bypass.
	candidate := make([]*jobmodel.ScheduledJob, len(planned))
	for index, job := range planned {
		copy := *job
		copy.DependsOn = append([]string(nil), job.DependsOn...)
		if jobmodel.HasExternalEffects(job) && !jobmodel.IsFinalizerJob(job) && !isReleaseSetMemberPublication(job) {
			copy.DependsOn = jobmodel.DedupeSorted(append(copy.DependsOn, required...))
		}
		candidate[index] = &copy
	}
	if err := planner.ValidatePlanDAG(candidate); err != nil {
		return fmt.Errorf("runner publication gates are not schedulable: %w", err)
	}
	for index, job := range planned {
		job.DependsOn = candidate[index].DependsOn
	}
	return nil
}

// isReleaseSetMemberPublication reports whether a job is a registry
// publication (PublishesToRegistry) of a release-set member:
// attachReleaseSetContext bound the immutable plan to it.
// Such a job is admitted on its own functional ancestors; the AFTER gate
// applies to the release-set stamp instead.
//
// Presence of the key is not enough: a manifest's session-prerequisite params
// can bind any name into BoundParams, and a literal decodes as a map. Only the
// coordinator's typed plan counts, and only when it names this job's project
// as a member — otherwise a repository could exempt an arbitrary publish from
// the gate by spelling the key.
func isReleaseSetMemberPublication(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.Project == nil || !jobmodel.PublishesToRegistry(job) {
		return false
	}
	plan, ok := job.JobDef.BoundParams[releaseset.ContextParamName].(*releaseset.Plan)
	if !ok || plan == nil {
		return false
	}
	for _, member := range plan.Members {
		if member.ProjectID == job.Project.ID {
			return true
		}
	}
	return false
}

// PrepareProcessCapabilityAuthorization keeps graph preparation and independent
// authorization in the shared jobs layer before the engine starts execution.
func PrepareProcessCapabilityAuthorization(ctx context.Context, planned []*jobmodel.ScheduledJob, executesJobs bool) (*ProcessCapabilityAuthorization, error) {
	if err := PlanProcessCapabilityGates(ctx, planned); err != nil {
		return nil, err
	}
	return AuthorizeProcessCapabilities(ctx, planned, executesJobs)
}
