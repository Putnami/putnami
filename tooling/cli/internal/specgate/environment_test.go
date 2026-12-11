package specgate

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	diag "go.putnami.dev/protocol/diagnostic"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
)

const (
	// environmentRequirement is billing's threshold over a rolling window,
	// which its prod environment measures.
	environmentRequirement = "reads-answer-within-two-seconds"
	environmentCheck       = "production-latency-p95"
	// environmentWarning is the phrase only the environment's warning says.
	environmentWarning = "not by a run"
	// attesterWarning is the phrase only the unconsulted-attester warning says.
	attesterWarning = "NO observation source reported"
)

// environmentProjection is billing's spec with an acceptance requirement
// (issue) and a latency threshold. A rolling threshold is one the prod
// environment measures; otherwise it is measured over one invocation.
func environmentProjection(rolling bool) string {
	stage, window := "coded", `"window": {"kind": "invocation"}`
	if rolling {
		stage = "live-verified"
		window = `"window": {"kind": "rolling", "seconds": 3600}, "environment": "prod", "maxAgeSeconds": 7200`
	}
	return `{
  "protocolVersion": 1,
  "groups": [
    {
      "feature": "billing/invoicing",
      "spec": "billing/specs/invoicing.json",
      "specRequirements": ["issue", "` + environmentRequirement + `"],
      "requirements": [
        {
          "id": "issue",
          "stage": "coded",
          "evidenceKinds": ["attestation"],
          "verification": {"kind": "acceptance", "checks": ["issue-check"]}
        },
        {
          "id": "` + environmentRequirement + `",
          "stage": "` + stage + `",
          "evidenceKinds": ["attestation"],
          "verification": {"kind": "threshold", "checks": ["` + environmentCheck + `"],
            "metric": "http.server.duration", "aggregation": "p95", "operator": "lte", "target": 2000, "unit": "ms",
            ` + window + `}
        }
      ]
    }
  ]
}`
}

// issuePassed is billing's own passing proof of its acceptance requirement.
const issuePassed = `{"feature": "billing/invoicing", "requirement": "issue", "check": "issue-check",
  "status": "passed", "provenance": {"path": "invoice_test.go", "symbol": "TestInvoiceIssued"}}`

// latencyMeasured is a measurement of the latency check over the hour that
// ends at end, taken in environment.
func latencyMeasured(provenance string, value float64, end time.Time, environment string) string {
	return fmt.Sprintf(`{"feature": "billing/invoicing", "requirement": %q, "check": %q,
  "measurement": {"name": "http.server.duration", "aggregation": "p95", "value": %v, "unit": "ms"},
  "window": {"start": %q, "end": %q}, "environment": %q,
  "provenance": {"path": %q, "symbol": "TestReadLatency"}}`,
		environmentRequirement, environmentCheck, value, end.Add(-time.Hour).Format(time.RFC3339),
		end.Format(time.RFC3339), environment, provenance)
}

// latencyStatus is an observation of the latency check that carries a status
// instead of a measurement.
func latencyStatus(provenance, status string) string {
	return fmt.Sprintf(`{"feature": "billing/invoicing", "requirement": %q, "check": %q, "status": %q,
  "provenance": {"path": %q, "symbol": "TestReadLatency"}}`,
		environmentRequirement, environmentCheck, status, provenance)
}

func verificationReport(observations ...string) string {
	return `{"protocolVersion": 1, "observations": [` + strings.Join(observations, ",\n") + `]}`
}

// gateInstant is the evaluation instant of collect (collect_test.go).
var gateInstant = time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)

// environmentGate is billing's enforce-mode session over environmentProjection,
// whose own test reported observations.
func environmentGate(t *testing.T, rolling bool, observations ...string) *features.SpecVerificationRecord {
	t.Helper()
	fixture := newGateFixture(t, environmentProjection(rolling), verificationReport(observations...))
	fixture.setPolicy("project", "enforce")
	return collect(t, fixture)
}

// environmentAttested is the attested fixture over environmentProjection, in
// which billing's own test proved issue and nothing reported the latency check.
func environmentAttested(t *testing.T) *attestedFixture {
	t.Helper()
	fixture := newAttestedFixture(t)
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "billing", "~validate", "spec-criteria.json"),
		environmentProjection(true))
	writeFile(t, filepath.Join(fixture.root, "billing", "invoice_test.go"), "package billing\n")
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "billing", "~test",
		features.VerificationReportFilename), verificationReport(issuePassed))
	fixture.results[testStep(fixture.ws.ProjectByID("/billing"), "test", true).Key()] = resultWithArtifact(
		"success", features.VerificationReportArtifactID, features.VerificationReportFilename)
	return fixture
}

// environmentFindings returns the group's findings that leave a requirement
// to its environment.
func environmentFindings(group features.SpecVerificationGroup) []diag.Diagnostic {
	var findings []diag.Diagnostic
	for _, finding := range group.Diagnostics {
		if finding.Code == features.WarningCodeUnobservedRequirement && strings.Contains(finding.Message, environmentWarning) {
			findings = append(findings, finding)
		}
	}
	return findings
}

// assertLeftToTheEnvironment checks that the group left the latency threshold
// to prod: unobserved, counted apart, warned and not blocking.
func assertLeftToTheEnvironment(t *testing.T, group features.SpecVerificationGroup) {
	t.Helper()
	if got := requirementState(t, group, environmentRequirement); got != features.RequirementUnobserved {
		t.Fatalf("%s = %s, want unobserved", environmentRequirement, got)
	}
	if got := requirementState(t, group, "issue"); got != features.RequirementVerified {
		t.Fatalf("issue = %s, want verified", got)
	}
	if group.Blocked {
		t.Fatal("a threshold its environment measures blocked the group under enforce")
	}
	if group.Counts.Unobserved != 1 || group.Counts.Missing != 0 || group.Counts.Verified != 1 {
		t.Errorf("counts = %+v, want one verified and one unobserved requirement", group.Counts)
	}
	findings := environmentFindings(group)
	if len(findings) != 1 {
		t.Fatalf("environment findings = %+v, want one", findings)
	}
	if findings[0].Severity != diag.Warning || findings[0].Field != "billing/specs/invoicing.json" {
		t.Errorf("finding = %+v, want a warning on the spec", findings[0])
	}
	for _, want := range []string{`"billing/invoicing"`, environmentRequirement + " (environment prod)",
		"measured by the environment each names, not by a run", "did not fail the run"} {
		if !strings.Contains(findings[0].Message, want) {
			t.Errorf("finding %q does not say %q", findings[0].Message, want)
		}
	}
	for _, finding := range group.Diagnostics {
		if strings.Contains(finding.Message, attesterWarning) || strings.Contains(finding.Message, "evidence scope is exhausted") {
			t.Errorf("the requirement its environment measures was also warned as a test's gap: %q", finding.Message)
		}
	}
}

func TestAnEnvironmentThresholdNoRunObservedIsLeftToItsEnvironment(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate-leaves-an-environment-threshold-to-its-environment",
		"an-unobserved-environment-threshold-warns-and-does-not-block")

	t.Run("a session that consults no cache", func(t *testing.T) {
		t.Parallel()
		record := environmentGate(t, true, issuePassed)
		group := soleGroup(t, record)
		assertLeftToTheEnvironment(t, group)
		if _, failed := Sanctions(record)["/billing"]; failed {
			t.Errorf("sanctions = %v, want none", Sanctions(record))
		}
		if warnings := WarningMessages(record)["/billing"]; len(warnings) != 1 || !strings.Contains(warnings[0], environmentWarning) {
			t.Errorf("warnings = %v, want the environment's warning printed", warnings)
		}

		// The state rests on exactly the verdict a replay recomputes: the pure
		// evaluator's own verdict for these observations is one
		// features.Unobservable admits, and the record changed its state only.
		projection, findings := features.ParseAndValidateSpecCriteriaProjection([]byte(environmentProjection(true)))
		if projection == nil || diag.HasErrors(findings) {
			t.Fatalf("projection: %v", findings)
		}
		criteria := projection.Groups[0]
		evaluated, _ := evaluateVerdicts(criteria, []features.SpecRequirement{{ID: "issue"}, {ID: environmentRequirement}}, nil, gateInstant)
		for i, verdict := range evaluated {
			if verdict.Requirement != environmentRequirement {
				continue
			}
			if !features.Unobservable(verdict) {
				t.Errorf("the evaluator's verdict %+v is not one features.Unobservable admits", verdict)
			}
			recorded := group.Requirements[i]
			recorded.State = verdict.State
			if !reflect.DeepEqual(recorded, verdict) {
				t.Errorf("recorded %+v, want the evaluator's verdict %+v with its state changed only", group.Requirements[i], verdict)
			}
		}
	})

	t.Run("every attester consulted and silent", func(t *testing.T) {
		t.Parallel()
		fixture := environmentAttested(t)
		silent := fixture.writeCachedReport(t, verificationReport())
		recovery := &stubRecovery{answer: Recovery{Reports: []RecoveredReport{silent}}}
		group := soleGroup(t, fixture.collect(t, recovery))
		if len(recovery.asked) != 1 {
			t.Errorf("recovery was asked %v, want once: a restored observation of the check would be evaluated", recovery.asked)
		}
		assertLeftToTheEnvironment(t, group)
	})

	t.Run("an attester unconsulted", func(t *testing.T) {
		t.Parallel()
		fixture := environmentAttested(t)
		recovery := &stubRecovery{answer: Recovery{Unconsulted: []UnconsultedProject{
			{Project: "/ledger", Reason: "--no-cache: no cached observation may be served", Code: features.UnconsultedNoCache},
		}}}
		group := soleGroup(t, fixture.collect(t, recovery))
		assertLeftToTheEnvironment(t, group)
		if len(group.Unconsulted) != 1 || group.Unconsulted[0].Project != "/ledger" {
			t.Errorf("unconsulted = %+v, want the ledger recorded", group.Unconsulted)
		}
	})
}

func TestAnObservedEnvironmentThresholdIsEvaluatedLikeAnyOther(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate-leaves-an-environment-threshold-to-its-environment",
		"an-observed-environment-threshold-is-evaluated-like-any-other")
	fresh := gateInstant.Add(-10 * time.Minute)
	for name, tc := range map[string]struct {
		observation string
		want        features.RequirementVerificationState
	}{
		"met in its environment":     {latencyMeasured("invoice_test.go", 1200, fresh, "prod"), features.RequirementVerified},
		"older than its bound":       {latencyMeasured("invoice_test.go", 1200, gateInstant.Add(-3*time.Hour), "prod"), features.RequirementStale},
		"measured in another":        {latencyMeasured("invoice_test.go", 1200, fresh, "staging"), features.RequirementStale},
		"missing its target":         {latencyMeasured("invoice_test.go", 2500, fresh, "prod"), features.RequirementContradicted},
		"reported failed":            {latencyStatus("invoice_test.go", "failed"), features.RequirementMissing},
		"reported skipped":           {latencyStatus("invoice_test.go", "skipped"), features.RequirementMissing},
		"reported without a measure": {latencyStatus("invoice_test.go", "passed"), features.RequirementMissing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			group := soleGroup(t, environmentGate(t, true, issuePassed, tc.observation))
			if got := requirementState(t, group, environmentRequirement); got != tc.want {
				t.Fatalf("%s = %s, want %s", environmentRequirement, got, tc.want)
			}
			if blocks := tc.want != features.RequirementVerified; group.Blocked != blocks {
				t.Errorf("blocked = %v, want %v under enforce", group.Blocked, blocks)
			}
			if findings := environmentFindings(group); len(findings) != 0 {
				t.Errorf("an observed threshold was left to its environment: %+v", findings)
			}
		})
	}

	t.Run("restored from an attester's cache entry", func(t *testing.T) {
		t.Parallel()
		fixture := environmentAttested(t)
		stale := fixture.writeCachedReport(t, verificationReport(
			latencyMeasured("ledger_test.go", 1200, time.Date(2026, 9, 9, 6, 0, 0, 0, time.UTC), "prod")))
		group := soleGroup(t, fixture.collect(t, &stubRecovery{answer: Recovery{Reports: []RecoveredReport{stale}}}))
		if got := requirementState(t, group, environmentRequirement); got != features.RequirementStale {
			t.Fatalf("%s = %s, want stale from the restored observation", environmentRequirement, got)
		}
		if !group.Blocked {
			t.Error("a stale restored observation did not block under enforce")
		}
		if findings := environmentFindings(group); len(findings) != 0 {
			t.Errorf("a restored observation was left to the environment: %+v", findings)
		}
	})
}

func TestARequirementARunMeasuresStillBlocksWhenMissing(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate-leaves-an-environment-threshold-to-its-environment",
		"an-acceptance-or-invocation-requirement-still-blocks")

	t.Run("an acceptance requirement", func(t *testing.T) {
		t.Parallel()
		record := environmentGate(t, true)
		group := soleGroup(t, record)
		if got := requirementState(t, group, "issue"); got != features.RequirementMissing {
			t.Fatalf("issue = %s, want missing", got)
		}
		if got := requirementState(t, group, environmentRequirement); got != features.RequirementUnobserved {
			t.Fatalf("%s = %s, want unobserved beside the missing acceptance", environmentRequirement, got)
		}
		if !group.Blocked {
			t.Fatal("a missing acceptance requirement stopped blocking under enforce")
		}
		sanction, failed := Sanctions(record)["/billing"]
		if !failed || !strings.Contains(sanction.Message, "1 of 2") || !strings.Contains(sanction.Message, "missing 1") ||
			!strings.Contains(sanction.Message, "a further 1 had no observation source") {
			t.Errorf("sanction = %+v, want billing failed on its acceptance requirement alone", sanction)
		}
	})

	t.Run("a threshold over one invocation", func(t *testing.T) {
		t.Parallel()
		group := soleGroup(t, environmentGate(t, false, issuePassed))
		if got := requirementState(t, group, environmentRequirement); got != features.RequirementMissing {
			t.Fatalf("%s = %s, want missing: a run measures an invocation", environmentRequirement, got)
		}
		if !group.Blocked {
			t.Fatal("a missing invocation threshold stopped blocking under enforce")
		}
		if findings := environmentFindings(group); len(findings) != 0 {
			t.Errorf("an invocation threshold was left to an environment: %+v", findings)
		}
	})
}

func TestOnlyARollingThresholdIsMeasuredByAnEnvironment(t *testing.T) {
	t.Parallel()
	target := 1.0
	for name, tc := range map[string]struct {
		criterion *features.VerificationCriterion
		want      bool
	}{
		"no criterion": {nil, false},
		"an acceptance check": {&features.VerificationCriterion{Kind: features.VerificationKindAcceptance,
			Checks: []string{"a"}}, false},
		"a threshold over one invocation": {&features.VerificationCriterion{Kind: features.VerificationKindThreshold,
			Checks: []string{"a"}, Target: &target, Window: &features.VerificationWindow{Kind: features.WindowKindInvocation}}, false},
		"a threshold with no window": {&features.VerificationCriterion{Kind: features.VerificationKindThreshold,
			Checks: []string{"a"}, Target: &target}, false},
		"a threshold over a rolling window": {&features.VerificationCriterion{Kind: features.VerificationKindThreshold,
			Checks: []string{"a"}, Target: &target, Environment: "prod",
			Window: &features.VerificationWindow{Kind: features.WindowKindRolling, Seconds: 3600}}, true},
	} {
		if got := measuredByEnvironment(tc.criterion); got != tc.want {
			t.Errorf("%s: measured by an environment = %v, want %v", name, got, tc.want)
		}
	}
}
