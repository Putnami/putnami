package specgate

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/machineproc"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// otherSystem is a GOOS the test process does not run on.
func otherSystem() string {
	if runtime.GOOS == "linux" {
		return "darwin"
	}
	return "linux"
}

// withHostPolicy makes the gate decide from policy until the test ends. A test
// that calls it must not run in parallel: it changes the whole package.
func withHostPolicy(t *testing.T, policy hostPolicy) {
	t.Helper()
	previous := currentHostPolicy
	currentHostPolicy = func() hostPolicy { return policy }
	t.Cleanup(func() { currentHostPolicy = previous })
}

// newUnsupportedHostFixture is the billing session whose own test reported
// billing's one check as unsupported-host, naming hosts.
func newUnsupportedHostFixture(t *testing.T, hosts string) *attestedFixture {
	t.Helper()
	fixture := newAttestedFixture(t)
	writeFile(t, filepath.Join(fixture.root, "billing", "invoice_other_test.go"), "package billing\n")
	report := strings.Replace(attestingReport("unsupported-host", "invoice_other_test.go"),
		`"status": "unsupported-host",`, `"status": "unsupported-host",
      "hosts": [`+hosts+`],`, 1)
	writeFile(t, filepath.Join(fixture.root, ".putnami", "out", "billing", "~test",
		features.VerificationReportFilename), report)
	fixture.results[testStep(fixture.ws.ProjectByID("/billing"), "test", true).Key()] = resultWithArtifact(
		"success", features.VerificationReportArtifactID, features.VerificationReportFilename)
	return fixture
}

func TestACheckOnlyOtherHostsRunWarnsAndDoesNotBlock(t *testing.T) {
	withHostPolicy(t, hostPolicy{host: runtimeHost, honored: true})
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate-sets-apart-a-check-only-another-host-runs",
		"a-check-only-other-hosts-run-warns-and-does-not-block")
	other := otherSystem()
	record := newUnsupportedHostFixture(t, `"`+other+`/amd64", "`+other+`/arm64"`).collect(t, nil)
	group := soleGroup(t, record)
	if got := requirementState(t, group, "issue"); got != features.RequirementUnsupportedHost {
		t.Fatalf("issue = %s, want unsupported-host", got)
	}
	if group.Blocked {
		t.Fatal("a check only other hosts run blocked the group under enforce")
	}
	if group.Counts.UnsupportedHost != 1 {
		t.Errorf("counts = %+v, want one unsupported-host requirement", group.Counts)
	}
	if hosts := group.Requirements[0].Checks[0].Hosts; len(hosts) != 2 {
		t.Errorf("the record lost the hosts that run the check: %v", hosts)
	}
	finding := findDiagnostic(t, group.Diagnostics, features.WarningCodeUnsupportedHostRequirement)
	if finding.Severity != "warning" {
		t.Errorf("finding severity = %q, want warning", finding.Severity)
	}
	for _, want := range []string{`"billing/invoicing"`, "issue#issue-check", other + "/amd64, " + other + "/arm64",
		runtimeHost, "did not fail the run"} {
		if !strings.Contains(finding.Message, want) {
			t.Errorf("finding %q does not name %s", finding.Message, want)
		}
	}
	if _, failed := Sanctions(record)["/billing"]; failed {
		t.Errorf("sanctions = %v, want none", Sanctions(record))
	}
	if warnings := WarningMessages(record)["/billing"]; len(warnings) == 0 || !strings.Contains(strings.Join(warnings, "\n"), "only other hosts run") {
		t.Errorf("warnings = %v, want the unsupported-host warning printed", warnings)
	}
}

func TestACheckThisHostCanRunStillBlocks(t *testing.T) {
	withHostPolicy(t, hostPolicy{host: runtimeHost, honored: true})
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate-sets-apart-a-check-only-another-host-runs",
		"a-check-this-host-can-run-still-blocks")
	for name, hosts := range map[string]string{
		"its system":      `"` + runtime.GOOS + `"`,
		"its GOOS/GOARCH": `"` + runtimeHost + `", "` + otherSystem() + `"`,
	} {
		t.Run(name, func(t *testing.T) {
			record := newUnsupportedHostFixture(t, hosts).collect(t, nil)
			group := soleGroup(t, record)
			if got := requirementState(t, group, "issue"); got != features.RequirementMissing {
				t.Fatalf("issue = %s, want missing", got)
			}
			if !group.Blocked {
				t.Fatal("a check this host can run did not block under enforce")
			}
			if reason := group.Requirements[0].Checks[0].Reason; reason != features.ReasonCheckUnsupportedHost {
				t.Errorf("check reason = %q, want %q", reason, features.ReasonCheckUnsupportedHost)
			}
			sanction, failed := Sanctions(record)["/billing"]
			if !failed || !strings.Contains(sanction.Message, "1 of 1") {
				t.Errorf("sanction = %+v, want billing failed on its one requirement", sanction)
			}
		})
	}
}

func TestACIOrHostedRunSetsNoCheckApart(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "spec-gate-sets-apart-a-check-only-another-host-runs",
		"a-ci-or-hosted-run-sets-no-check-apart")
	// The process's own policy reads the CI variables and the hosted credential.
	t.Setenv("CI", "true")
	if policy := currentHostPolicy(); policy.honored || policy.host != runtimeHost {
		t.Fatalf("policy under CI = %+v, want this host, not honored", policy)
	}
	for _, name := range machineproc.CIVariables {
		t.Setenv(name, "")
	}
	if policy := currentHostPolicy(); !policy.honored && !runcredential.Hosted() {
		t.Fatalf("policy of a local run = %+v, want honored", policy)
	}
	restore := runcredential.SetForTest("hosted-run-credential")
	hostedPolicy := currentHostPolicy()
	restore()
	if hostedPolicy.honored {
		t.Fatalf("policy of a hosted run = %+v, want not honored", hostedPolicy)
	}
	for name, tc := range map[string]struct {
		env    map[string]string
		hosted bool
		want   bool
	}{
		"a local run":               {want: false},
		"CI set":                    {env: map[string]string{"CI": "true"}, want: true},
		"CI=false still counts":     {env: map[string]string{"CI": "false"}, want: true},
		"a service that sets no CI": {env: map[string]string{"TF_BUILD": "True"}, want: true},
		"a hosted run without CI":   {hosted: true, want: true},
		"a blank variable is unset": {env: map[string]string{"CI": "  "}, want: false},
	} {
		getenv := func(name string) string { return tc.env[name] }
		if got := inCIOrHosted(getenv, tc.hosted); got != tc.want {
			t.Errorf("%s: inCIOrHosted = %v, want %v", name, got, tc.want)
		}
	}

	withHostPolicy(t, hostPolicy{host: runtimeHost, honored: false})
	other := otherSystem()
	record := newUnsupportedHostFixture(t, `"`+other+`"`).collect(t, nil)
	group := soleGroup(t, record)
	if got := requirementState(t, group, "issue"); got != features.RequirementMissing {
		t.Fatalf("issue = %s, want missing under CI", got)
	}
	if !group.Blocked {
		t.Fatal("a CI run set a check apart")
	}
	for _, finding := range group.Diagnostics {
		if finding.Code == features.WarningCodeUnsupportedHostRequirement {
			t.Errorf("a CI run warned as if it set a check apart: %s", finding.Message)
		}
	}
}

// TestASetApartRequirementStartsNoRecovery pins that recovery is asked only
// for what it could resolve: it cannot make this host run a check.
func TestASetApartRequirementStartsNoRecovery(t *testing.T) {
	withHostPolicy(t, hostPolicy{host: runtimeHost, honored: true})
	recovery := &stubRecovery{}
	newUnsupportedHostFixture(t, `"`+otherSystem()+`"`).collect(t, recovery)
	if len(recovery.asked) != 0 {
		t.Errorf("recovery was asked %v for a requirement the host exemption sets apart", recovery.asked)
	}
}

func TestTheFailureCountsUnsupportedHostApart(t *testing.T) {
	t.Parallel()
	elsewhere := features.SpecCheckVerdict{Check: "a", State: features.CheckMissing,
		Reason: features.ReasonCheckUnsupportedHost, Hosts: []string{"linux"}}
	unproven := features.SpecCheckVerdict{Check: "b", State: features.CheckMissing, Reason: features.ReasonCheckNotObserved}
	requirements := []features.SpecRequirementVerdict{
		{Requirement: "elsewhere", State: features.RequirementUnsupportedHost, Checks: []features.SpecCheckVerdict{elsewhere}},
		{Requirement: "unproven", State: features.RequirementMissing, Checks: []features.SpecCheckVerdict{unproven}},
	}
	record := &features.SpecVerificationRecord{Groups: []features.SpecVerificationGroup{{
		Project: "/a", Feature: "go/x", Mode: features.VerificationModeEnforce, Blocked: true,
		Requirements: requirements, Counts: features.CountSpecVerdicts(requirements),
	}}}
	message := Sanctions(record)["/a"].Message
	for _, want := range []string{"1 of 2", "missing 1", "a further 1 have checks only other hosts run"} {
		if !strings.Contains(message, want) {
			t.Errorf("sanction %q does not carry %q", message, want)
		}
	}
}
