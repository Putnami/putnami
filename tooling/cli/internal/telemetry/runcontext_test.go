package telemetry

import (
	"slices"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/protocol/telemetry/cliusage"
	"go.putnami.dev/tooling/cli/internal/machineproc"
)

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestEachCIProviderIsDetectedFromItsVariable(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "ci-and-agent-are-closed-values", "each-ci-provider-is-detected-from-its-variable")
	for _, m := range ciMarkers {
		t.Run(m.value, func(t *testing.T) {
			got := detectRunContext(environment(map[string]string{m.variable: "true", "CI": "true"}))
			if got.CI != m.value || got.Agent != cliusage.None {
				t.Fatalf("%s=true detected %+v, want ci %q and agent none", m.variable, got, m.value)
			}
			if !cliusage.IsCIProvider(got.CI) {
				t.Fatalf("detected ci %q is outside the vocabulary", got.CI)
			}
			if !got.Unattended() {
				t.Fatal("a CI run is not unattended")
			}
		})
	}
	if got := detectRunContext(environment(nil)); got.CI != cliusage.None || got.Agent != cliusage.None || got.Unattended() {
		t.Fatalf("an empty environment detected %+v, want none and none", got)
	}
}

func TestEachAgentIsDetectedFromItsVariable(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "ci-and-agent-are-closed-values", "each-agent-is-detected-from-its-variable")
	for _, m := range agentMarkers {
		t.Run(m.value, func(t *testing.T) {
			got := detectRunContext(environment(map[string]string{m.variable: "1", "AGENT": "something"}))
			if got.Agent != m.value || got.CI != cliusage.None {
				t.Fatalf("%s=1 detected %+v, want agent %q and ci none", m.variable, got, m.value)
			}
			if !cliusage.IsAgent(got.Agent) {
				t.Fatalf("detected agent %q is outside the vocabulary", got.Agent)
			}
			if !got.Unattended() {
				t.Fatal("an agent run is not unattended")
			}
		})
	}
	both := detectRunContext(environment(map[string]string{"GITHUB_ACTIONS": "true", "CLAUDECODE": "1"}))
	if both.CI != cliusage.CIGitHubActions || both.Agent != cliusage.AgentClaudeCode {
		t.Fatalf("an agent in CI detected %+v, want github-actions and claude-code", both)
	}
}

func TestAGenericVariableIsOther(t *testing.T) {
	spectest.Proves(t, "cli/usage-telemetry", "ci-and-agent-are-closed-values", "a-generic-variable-is-other")
	for _, variable := range genericCIVariables {
		if got := detectRunContext(environment(map[string]string{variable: "true"})); got.CI != cliusage.Other {
			t.Errorf("%s=true detected ci %q, want other", variable, got.CI)
		}
	}
	for _, variable := range genericAgentVariables {
		if got := detectRunContext(environment(map[string]string{variable: "amp"})); got.Agent != cliusage.Other {
			t.Errorf("%s=amp detected agent %q, want other", variable, got.Agent)
		}
	}
	for _, unset := range []string{"", " ", "0", "false", "FALSE", "no", "off"} {
		got := detectRunContext(environment(map[string]string{"CI": unset, "GITHUB_ACTIONS": unset, "AGENT": unset, "CLAUDECODE": unset}))
		if got.CI != cliusage.None || got.Agent != cliusage.None {
			t.Errorf("variables set to %q detected %+v, want none and none", unset, got)
		}
	}
}

// TestRunContextReadsEveryCIVariableOfTheMachineProcess keeps the two CI
// lists of the CLI in step: a variable that turns the machine process off in
// CI names a provider or other here.
func TestRunContextReadsEveryCIVariableOfTheMachineProcess(t *testing.T) {
	read := slices.Clone(genericCIVariables)
	for _, m := range ciMarkers {
		read = append(read, m.variable)
	}
	for _, variable := range machineproc.CIVariables {
		if !slices.Contains(read, variable) {
			t.Errorf("%s turns the machine process off in CI but names no ci value", variable)
		}
	}
}

func TestEveryRunContextValueIsInTheVocabulary(t *testing.T) {
	for _, m := range ciMarkers {
		if !cliusage.IsCIProvider(m.value) {
			t.Errorf("ci value %q of %s is outside the vocabulary", m.value, m.variable)
		}
	}
	for _, m := range agentMarkers {
		if !cliusage.IsAgent(m.value) {
			t.Errorf("agent value %q of %s is outside the vocabulary", m.value, m.variable)
		}
	}
	if (RunContext{}).Unattended() {
		t.Error("an unset run context is unattended")
	}
}
