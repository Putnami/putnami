// Package cliusage pins the closed vocabulary of Putnami CLI usage telemetry:
// the event names, the per-event attribute allow/require sets, the expected OTLP
// value kind per attribute, the error-category enum, and the CI providers and
// coding agents a run reports. No attribute identifies a machine, a user or a
// workspace. It is the single
// importable source of that contract so the producer (the Putnami CLI's
// data-minimization guard) and the consumer (the anonymous telemetry receiver's
// sanitizer) enforce identical rules and cannot drift.
//
// Command names are part of this shared contract too: names that Putnami's own
// CLI and extensions declare, never a name a user or another extension chose.
// Keeping the receiver's aggregate-key vocabulary closed prevents syntactically
// valid, attacker-chosen command names from consuming its bounded cardinality
// budget.
package cliusage

import (
	"regexp"
	"strings"
)

// Event names. Every CLI usage record's event.name attribute is one of these.
// EventFirstRunOutcome is the one event outside a session: it reports whether
// the first run of a command in FirstRunCommands succeeded on a machine.
const (
	EventSessionStart    = "session:start"
	EventSessionEnd      = "session:end"
	EventFirstRunOutcome = "first-run:outcome"
)

// Business attribute keys — the closed-vocabulary dimensions of a session event.
const (
	AttrCommands      = "commands"
	AttrProjects      = "projects"
	AttrJobs          = "jobs"
	AttrSuccess       = "success"
	AttrDuration      = "duration"
	AttrErrorCategory = "errorCategory"
	AttrInteractive   = "interactive"
	AttrCommand       = "command"

	// AttrCI and AttrAgent name the CI provider and the coding agent a run
	// detected: a value of CIProviders and of Agents. Session events and
	// first-run outcomes allow them.
	AttrCI    = "ci"
	AttrAgent = "agent"

	// AttrFirstOfWeek and AttrFirstOfMonth say whether a session end is the
	// machine's first of the UTC ISO week and of the UTC month. Counting the
	// session ends that say so counts active machines without an identifier.
	AttrFirstOfWeek  = "firstOfWeek"
	AttrFirstOfMonth = "firstOfMonth"

	AttrFlagImpacted = "flag.impacted"
	AttrFlagCoverage = "flag.coverage"
	AttrFlagOutput   = "flag.output"
	AttrFlagNoCache  = "flag.no-cache"
	AttrFlagProjects = "flag.projects"
	AttrFlagWatch    = "flag.watch"
)

// Envelope attribute keys — stamped on every record at encode time from stable
// process metadata, so they are valid (and required) on every wire record
// regardless of event. None identifies a machine.
const (
	AttrEventName  = "event.name"
	AttrCLIVersion = "cli.version"
	AttrOS         = "os"
	AttrArch       = "arch"
)

// Error categories — the fixed enum a failed session reports instead of any free
// text. Derived CLI-side from the process exit code.
const (
	ErrorCategoryUsage   = "usage"
	ErrorCategoryAuth    = "auth"
	ErrorCategoryAPI     = "api"
	ErrorCategoryFailure = "failure"
)

// The values every run-context vocabulary ends with: Other for a run whose
// environment names a provider or an agent outside the list, None for a run
// whose environment names none.
const (
	Other = "other"
	None  = "none"
)

// CI provider values of AttrCI.
const (
	CIGitHubActions  = "github-actions"
	CIGitLab         = "gitlab"
	CICircleCI       = "circleci"
	CIBuildkite      = "buildkite"
	CIJenkins        = "jenkins"
	CIAzurePipelines = "azure-pipelines"
	CITeamCity       = "teamcity"
	CICodeBuild      = "codebuild"
	CIBitbucket      = "bitbucket"
)

// CIProviders is the ordered vocabulary of AttrCI. A value a released CLI
// sends never leaves it.
var CIProviders = []string{
	CIGitHubActions, CIGitLab, CICircleCI, CIBuildkite, CIJenkins,
	CIAzurePipelines, CITeamCity, CICodeBuild, CIBitbucket, Other, None,
}

// Coding agent values of AttrAgent.
const (
	AgentClaudeCode = "claude-code"
	AgentGeminiCLI  = "gemini-cli"
	AgentCursor     = "cursor"
)

// Agents is the ordered vocabulary of AttrAgent. A value a released CLI
// sends never leaves it.
var Agents = []string{AgentClaudeCode, AgentGeminiCLI, AgentCursor, Other, None}

var (
	ciProviderSet = stringSet(CIProviders...)
	agentSet      = stringSet(Agents...)
)

// IsCIProvider reports whether value is in CIProviders.
func IsCIProvider(value string) bool {
	_, ok := ciProviderSet[value]
	return ok
}

// IsAgent reports whether value is in Agents.
func IsAgent(value string) bool {
	_, ok := agentSet[value]
	return ok
}

// ServiceName is the service.name resource attribute every CLI usage record
// carries; the receiver pins it so unrelated OTLP traffic cannot masquerade as
// CLI usage telemetry.
const ServiceName = "putnami-cli"

// Framework and ScopeName are fixed receiver-owned metadata. Callers cannot
// use resource or instrumentation-scope strings as anonymous free-text fields.
const (
	Framework = "go"
	ScopeName = "putnami-cli"
)

// MaxCommands bounds how many aggregate command buckets one record can create.
const MaxCommands = 16

var (
	cliVersionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z][0-9A-Za-z.-]{0,63})?(?:\+[0-9A-Za-z][0-9A-Za-z.-]{0,63})?$`)
)

// Commands is the ordered receiver-known command vocabulary: the eleven job
// commands the CLI catalog listed when the vocabulary first shipped, in catalog
// order, then every public command that an extension of the @putnami scope
// declares, sorted. A conformance test in the CLI fails while such a command is
// missing, so adding one requires an explicit wire-contract update. A name that
// a released CLI sends never leaves: the receiver would drop that CLI's records,
// and a protocol test fails. A name that no released CLI sends may leave.
var Commands = []string{
	"build",
	"test",
	"lint",
	"serve",
	"run",
	"format",
	"package",
	"publish",
	"deploy",
	"generate",
	"validate",
	"agency-audit-attest",
	"agency-build",
	"agency-model-key",
	"agency-trigger",
	"agent-ask",
	"agent-attach",
	"agent-hook",
	"agent-reply",
	"agent-stage",
	"cache-provider",
	"change-estimate",
	"change-finalize",
	"change-language",
	"change-screenshots",
	"change-verify",
	"client-generate",
	"clientgen-check",
	"cloud-cache",
	"cloud-channels",
	"cloud-ci",
	"cloud-config",
	"cloud-db",
	"cloud-deploy",
	"cloud-env",
	"cloud-image-layers",
	"cloud-infra",
	"cloud-login",
	"cloud-logout",
	"cloud-logs",
	"cloud-metrics",
	"cloud-packages",
	"cloud-registries",
	"cloud-registry-token",
	"cloud-release-set",
	"cloud-secrets",
	"cloud-setup",
	"cloud-source",
	"cloud-status",
	"cloud-telemetry",
	"cloud-token",
	"cloud-traces",
	"cloud-whoami",
	"compose",
	"compose-up",
	"config-extract",
	"config-merge",
	"credential-provider",
	"epic-plan",
	"epic-status",
	"log-reporter",
	"qualify",
	"qualify-run",
	"serve-up",
	"session-reporter",
	"validate-workspace",
	"version",
	"version-get",
	"version-notes",
	"version-tag",
	"workspace-fetch",
	"workspace-install",
}

var commandSet = stringSet(Commands...)

// FirstRunCommands is the ordered vocabulary of the command attribute of a
// first-run:outcome record. A name a released CLI sends never leaves it.
var FirstRunCommands = []string{"init", "serve"}

var firstRunCommandSet = stringSet(FirstRunCommands...)

var operatingSystems = stringSet(
	"aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios",
	"js", "linux", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows",
)

var architectures = stringSet(
	"386", "amd64", "arm", "arm64", "loong64", "mips", "mips64", "mips64le",
	"mipsle", "ppc64", "ppc64le", "riscv64", "s390x", "wasm",
)

// ValueKind is the OTLP scalar kind an attribute value must carry on the wire.
// Booleans encode as boolValue, integers as intValue (decimal string), and both
// strings and the comma-joined command list as stringValue.
type ValueKind int

// The scalar kinds CLI usage telemetry emits. No doubles are used.
const (
	KindString ValueKind = iota
	KindInt
	KindBool
)

// AllowedAttributes maps each event name to its business attribute keys and the
// wire value kind each must carry. Envelope attributes (EnvelopeAttributes) are
// additionally valid on every record. Producer and consumer both read the key
// set from here; the consumer additionally enforces the value kind.
//
// AttrCommands is KindString because it is comma-joined on the wire; the CLI
// producer holds it as []string before encoding and validates it against the
// command registry there.
var AllowedAttributes = map[string]map[string]ValueKind{
	EventSessionStart: {
		AttrCommands:     KindString,
		AttrProjects:     KindInt,
		AttrJobs:         KindInt,
		AttrInteractive:  KindBool,
		AttrFlagImpacted: KindBool,
		AttrFlagCoverage: KindBool,
		AttrFlagOutput:   KindBool,
		AttrFlagNoCache:  KindBool,
		AttrFlagProjects: KindBool,
		AttrFlagWatch:    KindBool,
		AttrCI:           KindString,
		AttrAgent:        KindString,
	},
	EventSessionEnd: {
		AttrSuccess:       KindBool,
		AttrDuration:      KindInt,
		AttrErrorCategory: KindString,
		AttrInteractive:   KindBool,
		AttrCI:            KindString,
		AttrAgent:         KindString,
		AttrFirstOfWeek:   KindBool,
		AttrFirstOfMonth:  KindBool,
	},
	EventFirstRunOutcome: {
		AttrCommand: KindString,
		AttrSuccess: KindBool,
		AttrCI:      KindString,
		AttrAgent:   KindString,
	},
}

// RequiredAttributes maps each event name to the business attribute keys that
// must always be present. errorCategory is intentionally absent: it is required
// exactly when success is false (enforced in ValidateRecord), so it is optional
// at the key level. AttrCI, AttrAgent, AttrFirstOfWeek and AttrFirstOfMonth
// are allowed but not required, so a record of a released CLI that sends none
// of them still conforms.
var RequiredAttributes = map[string]map[string]struct{}{
	EventSessionStart: {
		AttrCommands:     {},
		AttrProjects:     {},
		AttrJobs:         {},
		AttrInteractive:  {},
		AttrFlagImpacted: {},
		AttrFlagCoverage: {},
		AttrFlagOutput:   {},
		AttrFlagNoCache:  {},
		AttrFlagProjects: {},
		AttrFlagWatch:    {},
	},
	EventSessionEnd: {
		AttrSuccess:     {},
		AttrDuration:    {},
		AttrInteractive: {},
	},
	EventFirstRunOutcome: {
		AttrCommand: {},
		AttrSuccess: {},
	},
}

// EnvelopeAttributes are the process-metadata attributes stamped on every record
// at encode time, with the wire value kind each carries. They are valid and
// required on every CLI usage record regardless of event.
var EnvelopeAttributes = map[string]ValueKind{
	AttrEventName:  KindString,
	AttrCLIVersion: KindString,
	AttrOS:         KindString,
	AttrArch:       KindString,
}

// ErrorCategories is the ordered enum of failure categories a session may
// report. Ordered so docs and fixtures render deterministically.
var ErrorCategories = []string{
	ErrorCategoryUsage,
	ErrorCategoryAuth,
	ErrorCategoryAPI,
	ErrorCategoryFailure,
}

var errorCategorySet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(ErrorCategories))
	for _, category := range ErrorCategories {
		set[category] = struct{}{}
	}
	return set
}()

// IsErrorCategory reports whether s is one of the fixed error categories.
func IsErrorCategory(s string) bool {
	_, ok := errorCategorySet[s]
	return ok
}

// IsEvent reports whether name is a known CLI usage event.
func IsEvent(name string) bool {
	_, ok := AllowedAttributes[name]
	return ok
}

// IsCLIVersion accepts released semver (with the optional Go-style v prefix),
// bounded prerelease/build metadata, and the CLI's source-build sentinel.
func IsCLIVersion(value string) bool {
	return value == "dev" || cliVersionPattern.MatchString(value)
}

// IsOS and IsArch close the runtime dimensions to Go's supported target
// vocabulary, preventing attacker-created aggregate keys.
func IsOS(value string) bool {
	_, ok := operatingSystems[value]
	return ok
}

// IsArch reports whether value is a supported Go target architecture.
func IsArch(value string) bool {
	_, ok := architectures[value]
	return ok
}

// IsCommand reports whether a command is in the receiver-known command
// vocabulary.
func IsCommand(command string) bool {
	_, ok := commandSet[command]
	return ok
}

// IsFirstRunCommand reports whether command is in FirstRunCommands.
func IsFirstRunCommand(command string) bool {
	_, ok := firstRunCommandSet[command]
	return ok
}

// IsCommands validates a comma-joined list against the receiver-known command
// vocabulary. The empty string is the empty list: a session whose commands are
// all outside the vocabulary. A record can create at most MaxCommands
// aggregate buckets.
func IsCommands(value string) bool {
	if value == "" {
		return true
	}
	commands := strings.Split(value, ",")
	if len(commands) > MaxCommands {
		return false
	}
	seen := make(map[string]struct{}, len(commands))
	for _, command := range commands {
		if !IsCommand(command) {
			return false
		}
		if _, duplicate := seen[command]; duplicate {
			return false
		}
		seen[command] = struct{}{}
	}
	return true
}

func stringSet(values ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}
