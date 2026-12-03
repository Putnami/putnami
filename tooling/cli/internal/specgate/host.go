package specgate

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/tooling/cli/internal/machineproc"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// The host half of the gate.
//
// A check whose proving test only some hosts compile (a Linux job-control
// test, say) is reported by a stand-in test on every other host, with the
// status unsupported-host and the hosts that can run it. The pure evaluator
// keeps such a check missing, because it does not know where it runs. The
// gate does: on a host the observation does not name, a requirement whose
// only unresolved checks are these is set apart as unsupported-host, warned
// and never sanctioned, so a contributor's local gate on that host can finish.
// On a host the observation names, the check stays missing and blocks: there
// the proving test should have run, and a run on such a host is still what
// proves the requirement.
//
// A CI run or a hosted run sets nothing apart. The required gate runs there,
// so it has to run on a host that proves the check; otherwise a stand-in
// naming hosts no CI runner has would excuse its requirement forever, with no
// run ever proving it.

// runtimeHost is the GOOS/GOARCH pair the gate compares an observation's hosts
// with. It is the host the session's own tests ran on, since the CLI runs them
// here.
var runtimeHost = runtime.GOOS + "/" + runtime.GOARCH

// hostPolicy is what the exemption decides from: the run's host, and whether
// the run may set a requirement apart at all.
type hostPolicy struct {
	host    string
	honored bool
}

// currentHostPolicy reads the policy of this process: the exemption is
// honored only outside CI and outside a hosted run. Any non-blank variable a CI
// service sets counts as CI, CI=false included, so a doubtful run fails closed.
// Tests replace it, from tests that do not run in parallel.
var currentHostPolicy = func() hostPolicy {
	return hostPolicy{host: runtimeHost, honored: !inCIOrHosted(os.Getenv, runcredential.Hosted())}
}

// inCIOrHosted reports whether getenv shows any CI service variable, or the
// process holds a hosted run's credential.
func inCIOrHosted(getenv func(string) string, hosted bool) bool {
	if hosted {
		return true
	}
	for _, name := range machineproc.CIVariables {
		if strings.TrimSpace(getenv(name)) != "" {
			return true
		}
	}
	return false
}

// setsApart reports whether the policy sets verdict apart.
func (policy hostPolicy) setsApart(verdict features.SpecRequirementVerdict) bool {
	return policy.honored && features.UnsupportedOnHost(verdict, policy.host)
}

// reclassifyUnsupportedHost sets apart the requirements the policy admits and
// returns their indexes.
func reclassifyUnsupportedHost(verdicts []features.SpecRequirementVerdict, policy hostPolicy) []int {
	var moved []int
	for i := range verdicts {
		if policy.setsApart(verdicts[i]) {
			verdicts[i].State = features.RequirementUnsupportedHost
			moved = append(moved, i)
		}
	}
	return moved
}

// unsupportedHostDiagnostic names, for the requirements set apart, each check
// with the hosts that can run it, and the host of this run, so the reader knows
// the requirement is proved elsewhere rather than unproven.
func unsupportedHostDiagnostic(feature, spec, host string, verdicts []features.SpecRequirementVerdict, moved []int) diag.Diagnostic {
	var checks []string
	for _, index := range moved {
		for _, check := range verdicts[index].Checks {
			if check.Reason != features.ReasonCheckUnsupportedHost {
				continue
			}
			hosts := append([]string(nil), check.Hosts...)
			sort.Strings(hosts)
			checks = append(checks, fmt.Sprintf("%s#%s (%s)", verdicts[index].Requirement, check.Check, strings.Join(hosts, ", ")))
		}
	}
	sort.Strings(checks)
	return diag.Warningf(features.WarningCodeUnsupportedHostRequirement, spec,
		"%d requirement(s) of feature %q have checks that only other hosts run: %s. "+
			"This run's host is %s, so they are reported as unsupported-host and did not fail the run; "+
			"a run on one of those hosts proves them.",
		len(moved), feature, joinBounded(checks), host)
}

func unsupportedHostClause(count int) string {
	if count == 0 {
		return ""
	}
	return fmt.Sprintf(
		"; a further %d have checks only other hosts run and were warned, not sanctioned", count)
}
