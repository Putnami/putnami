package telemetry

import (
	"os"
	"strings"

	"go.putnami.dev/protocol/telemetry/cliusage"
)

// RunContext is where a run happens, as closed values of the cliusage
// vocabulary: the CI provider and the coding agent its environment names.
type RunContext struct {
	CI    string
	Agent string
}

// Unattended reports whether the run is in CI or under a coding agent, whose
// machine may be reclaimed once the run exits.
func (r RunContext) Unattended() bool {
	r = r.orNone()
	return r.CI != cliusage.None || r.Agent != cliusage.None
}

// orNone returns r with an unset value read as none.
func (r RunContext) orNone() RunContext {
	if r.CI == "" {
		r.CI = cliusage.None
	}
	if r.Agent == "" {
		r.Agent = cliusage.None
	}
	return r
}

// marker is an environment variable a CI provider or a coding agent documents
// for the processes it runs, and the vocabulary value it stands for.
type marker struct {
	variable string
	value    string
}

// ciMarkers are the variables CI providers document, in detection order. The
// first one set names the provider.
var ciMarkers = []marker{
	{"GITHUB_ACTIONS", cliusage.CIGitHubActions},
	{"GITLAB_CI", cliusage.CIGitLab},
	{"CIRCLECI", cliusage.CICircleCI},
	{"BUILDKITE", cliusage.CIBuildkite},
	{"JENKINS_URL", cliusage.CIJenkins},
	{"TF_BUILD", cliusage.CIAzurePipelines},
	{"TEAMCITY_VERSION", cliusage.CITeamCity},
	{"CODEBUILD_BUILD_ID", cliusage.CICodeBuild},
	{"BITBUCKET_BUILD_NUMBER", cliusage.CIBitbucket},
}

// genericCIVariables are set by CI services outside ciMarkers: CI, which most
// set, and BUILD_ID. One set, with no marker, makes the provider other.
var genericCIVariables = []string{"CI", "BUILD_ID"}

// agentMarkers are the variables coding agents document for the commands they
// run, in detection order. The first one set names the agent.
var agentMarkers = []marker{
	{"CLAUDECODE", cliusage.AgentClaudeCode},
	{"GEMINI_CLI", cliusage.AgentGeminiCLI},
	{"CURSOR_AGENT", cliusage.AgentCursor},
}

// genericAgentVariables are the cross-tool variables an agent outside
// agentMarkers sets. One set, with no marker, makes the agent other.
var genericAgentVariables = []string{"AGENT"}

// DetectRunContext reads the run context from the process environment.
func DetectRunContext() RunContext {
	return detectRunContext(os.Getenv)
}

func detectRunContext(getenv func(string) string) RunContext {
	return RunContext{
		CI:    detect(getenv, ciMarkers, genericCIVariables),
		Agent: detect(getenv, agentMarkers, genericAgentVariables),
	}
}

func detect(getenv func(string) string, markers []marker, generic []string) string {
	for _, m := range markers {
		if isSet(getenv(m.variable)) {
			return m.value
		}
	}
	for _, variable := range generic {
		if isSet(getenv(variable)) {
			return cliusage.Other
		}
	}
	return cliusage.None
}

// isSet reports whether a marker variable is set: an empty, 0, false, no or
// off value counts as unset.
func isSet(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// RunContextVariables returns every environment variable DetectRunContext
// reads, markers first.
func RunContextVariables() []string {
	variables := make([]string, 0, len(ciMarkers)+len(agentMarkers)+len(genericCIVariables)+len(genericAgentVariables))
	for _, m := range ciMarkers {
		variables = append(variables, m.variable)
	}
	for _, m := range agentMarkers {
		variables = append(variables, m.variable)
	}
	variables = append(variables, genericCIVariables...)
	return append(variables, genericAgentVariables...)
}
