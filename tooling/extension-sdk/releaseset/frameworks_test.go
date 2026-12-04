package releaseset

import (
	"strings"
	"testing"

	distribution "go.putnami.dev/protocol/distribution"
)

// testPlanWithFrameworks is testPlan over a head whose unchanged member
// recorded the framework versions its artifact was built with.
func testPlanWithFrameworks(t *testing.T) *Plan {
	t.Helper()
	plan := testPlan(t)
	head := plan.Heads["canary"]
	base := *head.ReleaseSet
	base.Members = append([]distribution.ReleaseSetMember(nil), base.Members...)
	for index := range base.Members {
		if base.Members[index].Coordinate == "@putnami/upstream" {
			base.Members[index].Frameworks = map[string]string{"@putnami/database": "0.6.0"}
		}
	}
	ref, diagnostics := distribution.DeriveReleaseSetRef(&base)
	if hasDiagnosticErrors(diagnostics) {
		t.Fatalf("derive base ref: %v", diagnostics)
	}
	plan.Heads["canary"] = &distribution.ChannelHead{Ref: ref, Generation: head.Generation, ReleaseSet: &base}
	for index := range plan.Members {
		if plan.Members[index].Coordinate == "@putnami/upstream" {
			plan.Members[index].Frameworks = map[string]string{"@putnami/database": "0.6.0"}
		}
	}
	return NormalizePlan(plan)
}

// TestValidatePlanHoldsFrameworksToTheArtifactRecord pins the frameworks as
// part of the artifact record: an unchanged member inherits them verbatim, and
// a selected member carries none until the coordinator commits the set.
func TestValidatePlanHoldsFrameworksToTheArtifactRecord(t *testing.T) {
	if err := ValidatePlan(testPlanWithFrameworks(t)); err != nil {
		t.Fatalf("an unchanged member that inherits its frameworks was refused: %v", err)
	}
	for _, test := range []struct {
		name string
		edit func(member *PlannedMember)
		want string
	}{
		{"an inherited member drops its frameworks", func(member *PlannedMember) {
			if member.Coordinate == "@putnami/upstream" {
				member.Frameworks = nil
			}
		}, "does not exactly inherit its baseline record"},
		{"an inherited member changes a version", func(member *PlannedMember) {
			if member.Coordinate == "@putnami/upstream" {
				member.Frameworks["@putnami/database"] = "0.7.0"
			}
		}, "does not exactly inherit its baseline record"},
		{"a selected member carries frameworks", func(member *PlannedMember) {
			if member.Selected {
				member.Frameworks = map[string]string{"@putnami/database": "0.6.0"}
			}
		}, "already carries framework versions"},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := testPlanWithFrameworks(t)
			for index := range plan.Members {
				test.edit(&plan.Members[index])
			}
			if err := ValidatePlan(plan); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ValidatePlan = %v, want %q", err, test.want)
			}
		})
	}
}

// TestClonePlanDoesNotAliasFrameworks keeps the immutability boundary between
// the coordinator and each extension for the frameworks map too.
func TestClonePlanDoesNotAliasFrameworks(t *testing.T) {
	plan := testPlanWithFrameworks(t)
	clone := ClonePlan(plan)
	for index := range clone.Members {
		if clone.Members[index].Frameworks != nil {
			clone.Members[index].Frameworks["@putnami/database"] = "9.9.9"
		}
	}
	for _, member := range plan.Members {
		if member.Frameworks != nil && member.Frameworks["@putnami/database"] != "0.6.0" {
			t.Fatalf("ClonePlan aliased the frameworks: %#v", member.Frameworks)
		}
	}
}
