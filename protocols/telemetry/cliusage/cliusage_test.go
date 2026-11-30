package cliusage

import (
	"regexp"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
	telemetry "go.putnami.dev/protocol/telemetry"
)

func recordFromAttrs(attrs map[string]telemetry.AnyValue) telemetry.LogRecord {
	kvs := make([]telemetry.KeyValue, 0, len(attrs))
	for key, value := range attrs {
		kvs = append(kvs, telemetry.Attr(key, value))
	}
	return telemetry.LogRecord{Attributes: telemetry.SortAttrs(kvs)}
}

func startAttrs() map[string]telemetry.AnyValue {
	return map[string]telemetry.AnyValue{
		AttrEventName:    telemetry.StringVal(EventSessionStart),
		AttrCLIVersion:   telemetry.StringVal("v1.2.3"),
		AttrOS:           telemetry.StringVal("darwin"),
		AttrArch:         telemetry.StringVal("arm64"),
		AttrCommands:     telemetry.StringVal("build,test"),
		AttrProjects:     telemetry.IntVal(2),
		AttrJobs:         telemetry.IntVal(1),
		AttrInteractive:  telemetry.BoolVal(true),
		AttrFlagImpacted: telemetry.BoolVal(false),
		AttrFlagCoverage: telemetry.BoolVal(false),
		AttrFlagOutput:   telemetry.BoolVal(false),
		AttrFlagNoCache:  telemetry.BoolVal(false),
		AttrFlagProjects: telemetry.BoolVal(false),
		AttrFlagWatch:    telemetry.BoolVal(false),
		AttrCI:           telemetry.StringVal(CIGitHubActions),
		AttrAgent:        telemetry.StringVal(None),
	}
}

func endAttrs() map[string]telemetry.AnyValue {
	return map[string]telemetry.AnyValue{
		AttrEventName:    telemetry.StringVal(EventSessionEnd),
		AttrCLIVersion:   telemetry.StringVal("v1.2.3"),
		AttrOS:           telemetry.StringVal("darwin"),
		AttrArch:         telemetry.StringVal("arm64"),
		AttrSuccess:      telemetry.BoolVal(true),
		AttrDuration:     telemetry.IntVal(42),
		AttrInteractive:  telemetry.BoolVal(false),
		AttrCI:           telemetry.StringVal(None),
		AttrAgent:        telemetry.StringVal(AgentClaudeCode),
		AttrFirstOfWeek:  telemetry.BoolVal(true),
		AttrFirstOfMonth: telemetry.BoolVal(false),
	}
}

// withoutRunContext returns attrs without the attributes a released CLI that
// predates them does not send.
func withoutRunContext(attrs map[string]telemetry.AnyValue) map[string]telemetry.AnyValue {
	for _, key := range []string{AttrCI, AttrAgent, AttrFirstOfWeek, AttrFirstOfMonth} {
		delete(attrs, key)
	}
	return attrs
}

func TestValidateRecordAcceptsConformingEvents(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-vocabulary-is-closed", "a-conforming-record-validates")
	failure := endAttrs()
	failure[AttrSuccess] = telemetry.BoolVal(false)
	failure[AttrErrorCategory] = telemetry.StringVal(ErrorCategoryFailure)
	noRecordableCommand := startAttrs()
	noRecordableCommand[AttrCommands] = telemetry.StringVal("")

	for name, attrs := range map[string]map[string]telemetry.AnyValue{
		"session:start":                   startAttrs(),
		"session:start no commands":       noRecordableCommand,
		"session:end success":             endAttrs(),
		"session:end failure":             failure,
		"session:start of a released CLI": withoutRunContext(startAttrs()),
		"session:end of a released CLI":   withoutRunContext(endAttrs()),
	} {
		t.Run(name, func(t *testing.T) {
			if diags := ValidateRecord(recordFromAttrs(attrs)); diag.HasErrors(diags) {
				t.Fatalf("conforming %s rejected: %v", name, diags)
			}
		})
	}
}

func TestValidateRecordRejectsViolations(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-vocabulary-is-closed", "a-record-outside-the-vocabulary-is-refused")
	tests := []struct {
		name string
		want string // expected error code
		mut  func(map[string]telemetry.AnyValue)
	}{
		{
			name: "unknown event",
			want: ErrorCodeUnknownEvent,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrEventName] = telemetry.StringVal("session:middle") },
		},
		{
			name: "missing event name",
			want: ErrorCodeUnknownEvent,
			mut:  func(a map[string]telemetry.AnyValue) { delete(a, AttrEventName) },
		},
		{
			name: "unknown attribute",
			want: ErrorCodeUnknownAttribute,
			mut:  func(a map[string]telemetry.AnyValue) { a["path"] = telemetry.StringVal("/private/workspace") },
		},
		{
			name: "wrong value kind",
			want: ErrorCodeAttributeKind,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrProjects] = telemetry.StringVal("two") },
		},
		{
			name: "missing required attribute",
			want: ErrorCodeMissingAttribute,
			mut:  func(a map[string]telemetry.AnyValue) { delete(a, AttrJobs) },
		},
		{
			name: "missing envelope attribute",
			want: ErrorCodeMissingAttribute,
			mut:  func(a map[string]telemetry.AnyValue) { delete(a, AttrCLIVersion) },
		},
		{
			name: "unknown ci provider",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCI] = telemetry.StringVal("my-runner") },
		},
		{
			name: "unknown agent",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrAgent] = telemetry.StringVal("my-agent") },
		},
		{
			name: "first of week on a session start",
			want: ErrorCodeUnknownAttribute,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrFirstOfWeek] = telemetry.BoolVal(true) },
		},
		{
			name: "free-text cli version",
			want: ErrorCodeInvalidValue,
			mut: func(a map[string]telemetry.AnyValue) {
				a[AttrCLIVersion] = telemetry.StringVal("local build from /tmp")
			},
		},
		{
			name: "unknown os",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrOS] = telemetry.StringVal("my-laptop") },
		},
		{
			name: "unknown architecture",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrArch] = telemetry.StringVal("fast-cpu") },
		},
		{
			name: "command path injection",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCommands] = telemetry.StringVal("build,/private/repo") },
		},
		{
			name: "syntactically valid unknown command",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCommands] = telemetry.StringVal("attacker-command") },
		},
		{
			name: "empty command between commas",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCommands] = telemetry.StringVal("build,,test") },
		},
		{
			name: "too many commands",
			want: ErrorCodeInvalidValue,
			mut: func(a map[string]telemetry.AnyValue) {
				a[AttrCommands] = telemetry.StringVal("a,b,c,d,e,f,g,h,i,j,k,l,m,n,o,p,q")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attrs := startAttrs()
			tt.mut(attrs)
			assertHasCode(t, ValidateRecord(recordFromAttrs(attrs)), tt.want)
		})
	}
}

func TestValidateRecordRejectsSessionEndViolations(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-vocabulary-is-closed", "a-record-outside-the-vocabulary-is-refused")
	tests := []struct {
		name string
		want string
		mut  func(map[string]telemetry.AnyValue)
	}{
		{
			name: "unknown error category",
			want: ErrorCodeUnknownErrorCategory,
			mut: func(a map[string]telemetry.AnyValue) {
				a[AttrSuccess] = telemetry.BoolVal(false)
				a[AttrErrorCategory] = telemetry.StringVal("network timeout")
			},
		},
		{
			name: "successful session with error category",
			want: ErrorCodeSuccessConsistency,
			mut: func(a map[string]telemetry.AnyValue) {
				a[AttrErrorCategory] = telemetry.StringVal(ErrorCategoryFailure)
			},
		},
		{
			name: "failed session without error category",
			want: ErrorCodeSuccessConsistency,
			mut: func(a map[string]telemetry.AnyValue) {
				a[AttrSuccess] = telemetry.BoolVal(false)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attrs := endAttrs()
			tt.mut(attrs)
			assertHasCode(t, ValidateRecord(recordFromAttrs(attrs)), tt.want)
		})
	}
}

func TestValidateLogsRejectsForeignService(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-vocabulary-is-closed", "a-foreign-service-is-refused")
	req := telemetry.LogsRequest{ResourceLogs: []telemetry.ResourceLogs{{
		Resource: telemetry.ResourceFromStrings(map[string]string{telemetry.AttrServiceName: "other-service"}),
		ScopeLogs: []telemetry.ScopeLogs{{
			LogRecords: []telemetry.LogRecord{recordFromAttrs(startAttrs())},
		}},
	}}}
	assertHasCode(t, ValidateLogs(req), ErrorCodeInvalidService)
}

func TestValidateRecordAcceptsExtensionCommands(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-vocabulary-is-closed", "a-conforming-record-validates")
	t.Parallel()
	attrs := startAttrs()
	attrs[AttrCommands] = telemetry.StringVal("client-generate,validate-workspace,cloud-deploy")
	if diags := ValidateRecord(recordFromAttrs(attrs)); diag.HasErrors(diags) {
		t.Fatalf("session:start naming extension commands rejected: %v", diags)
	}
}

// TestValidateRecordAcceptsTheDevWorkloadCommands holds the vocabulary to the
// compose and qualify groups of @putnami/dev, the commands they run, and
// serve-up, the supervisor of the serve verb.
func TestValidateRecordAcceptsTheDevWorkloadCommands(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "released-command-names-stay", "released-names-stay-in-the-vocabulary")
	t.Parallel()
	for _, command := range []string{"compose", "compose-up", "qualify", "qualify-run", "serve-up"} {
		if !IsCommand(command) {
			t.Errorf("%q is not in the command vocabulary", command)
		}
	}
	attrs := startAttrs()
	attrs[AttrCommands] = telemetry.StringVal("compose-up,qualify-run")
	if diags := ValidateRecord(recordFromAttrs(attrs)); diag.HasErrors(diags) {
		t.Fatalf("session:start naming compose-up and qualify-run rejected: %v", diags)
	}
}

// releasedCommands are the names a released CLI sends. The receiver accepts
// each of them, or it drops every record of that CLI that names one. A name
// that no released CLI sends is absent: it may leave Commands. Add a name here
// in the pull request that releases the first CLI sending it. A released name
// never leaves.
var releasedCommands = []string{
	"build", "test", "lint", "serve", "run", "format",
	"package", "publish", "deploy", "generate", "validate",
}

func TestCommandVocabularyKeepsEveryReleasedName(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "released-command-names-stay", "released-names-stay-in-the-vocabulary")
	t.Parallel()
	for _, command := range releasedCommands {
		if !IsCommand(command) {
			t.Errorf("released command %q left the vocabulary: the receiver drops the records of CLIs that send it", command)
		}
	}
}

// Every name is one comma-free, lowercase token: the wire joins the list with
// commas, and the receiver publishes each name as an aggregate key.
func TestCommandVocabularyNamesAreUniqueTokens(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "released-command-names-stay", "names-are-unique-tokens")
	t.Parallel()
	token := regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	seen := make(map[string]bool, len(Commands))
	for _, command := range Commands {
		if !token.MatchString(command) {
			t.Errorf("command %q is not a lowercase token of at most 64 bytes", command)
		}
		if seen[command] {
			t.Errorf("command %q is listed twice", command)
		}
		seen[command] = true
	}
}

func firstRunAttrs(command string, success bool) map[string]telemetry.AnyValue {
	return map[string]telemetry.AnyValue{
		AttrEventName:  telemetry.StringVal(EventFirstRunOutcome),
		AttrCLIVersion: telemetry.StringVal("v1.2.3"),
		AttrOS:         telemetry.StringVal("linux"),
		AttrArch:       telemetry.StringVal("amd64"),
		AttrCommand:    telemetry.StringVal(command),
		AttrSuccess:    telemetry.BoolVal(success),
	}
}

func TestValidateRecordAcceptsAFirstRunOutcomeWithItsRunContext(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "first-run-outcomes-are-closed", "a-first-run-outcome-validates")
	attrs := firstRunAttrs("serve", true)
	attrs[AttrCI] = telemetry.StringVal(CIGitLab)
	attrs[AttrAgent] = telemetry.StringVal(AgentGeminiCLI)
	if diags := ValidateRecord(recordFromAttrs(attrs)); diag.HasErrors(diags) {
		t.Fatalf("first-run:outcome with its run context rejected: %v", diags)
	}
	attrs[AttrAgent] = telemetry.StringVal("my-agent")
	assertHasCode(t, ValidateRecord(recordFromAttrs(attrs)), ErrorCodeInvalidValue)
}

func TestValidateRecordAcceptsFirstRunOutcomes(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "first-run-outcomes-are-closed", "a-first-run-outcome-validates")
	t.Parallel()
	if got := FirstRunCommands; len(got) != 2 || got[0] != "init" || got[1] != "serve" {
		t.Fatalf("FirstRunCommands = %v, want [init serve]", got)
	}
	for _, command := range FirstRunCommands {
		for _, success := range []bool{true, false} {
			if diags := ValidateRecord(recordFromAttrs(firstRunAttrs(command, success))); diag.HasErrors(diags) {
				t.Errorf("first-run:outcome %s success=%t rejected: %v", command, success, diags)
			}
		}
	}
}

func TestValidateRecordRejectsFirstRunViolations(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "first-run-outcomes-are-closed", "a-first-run-outside-its-commands-is-refused")
	t.Parallel()
	tests := []struct {
		name string
		want string
		mut  func(map[string]telemetry.AnyValue)
	}{
		{
			name: "a session command",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCommand] = telemetry.StringVal("build") },
		},
		{
			name: "a list of commands",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCommand] = telemetry.StringVal("init,serve") },
		},
		{
			name: "an empty command",
			want: ErrorCodeInvalidValue,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCommand] = telemetry.StringVal("") },
		},
		{
			name: "a boolean command",
			want: ErrorCodeAttributeKind,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrCommand] = telemetry.BoolVal(true) },
		},
		{
			name: "no command",
			want: ErrorCodeMissingAttribute,
			mut:  func(a map[string]telemetry.AnyValue) { delete(a, AttrCommand) },
		},
		{
			name: "no success",
			want: ErrorCodeMissingAttribute,
			mut:  func(a map[string]telemetry.AnyValue) { delete(a, AttrSuccess) },
		},
		{
			name: "an error category",
			want: ErrorCodeUnknownAttribute,
			mut: func(a map[string]telemetry.AnyValue) {
				a[AttrSuccess] = telemetry.BoolVal(false)
				a[AttrErrorCategory] = telemetry.StringVal(ErrorCategoryFailure)
			},
		},
		{
			name: "a session attribute",
			want: ErrorCodeUnknownAttribute,
			mut:  func(a map[string]telemetry.AnyValue) { a[AttrDuration] = telemetry.IntVal(3) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attrs := firstRunAttrs("init", true)
			tt.mut(attrs)
			assertHasCode(t, ValidateRecord(recordFromAttrs(attrs)), tt.want)
		})
	}
	attrs := startAttrs()
	attrs[AttrCommand] = telemetry.StringVal("init")
	assertHasCode(t, ValidateRecord(recordFromAttrs(attrs)), ErrorCodeUnknownAttribute)
}

// TestNoAttributeIdentifiesAMachine pins that the vocabulary carries no
// identifier: device.id, which a released CLI sent, is refused on every event,
// and every string attribute is a closed value.
func TestNoAttributeIdentifiesAMachine(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-carries-no-identifier", "the-vocabulary-allows-no-identifier")
	for name, attrs := range map[string]map[string]telemetry.AnyValue{
		"session:start":     startAttrs(),
		"session:end":       endAttrs(),
		"first-run:outcome": firstRunAttrs("init", true),
	} {
		t.Run(name, func(t *testing.T) {
			attrs["device.id"] = telemetry.StringVal("0123456789abcdef0123456789abcdef")
			assertHasCode(t, ValidateRecord(recordFromAttrs(attrs)), ErrorCodeUnknownAttribute)
		})
	}
	if _, ok := EnvelopeAttributes["device.id"]; ok {
		t.Fatal("device.id is an envelope attribute")
	}
	for event, allowed := range AllowedAttributes {
		for key, kind := range allowed {
			if kind == KindString && IsStringAttributeValue(key, "0123456789abcdef0123456789abcdef") {
				t.Errorf("%s accepts a free identifier in %q", event, key)
			}
		}
	}
	for key, kind := range EnvelopeAttributes {
		if kind == KindString && IsStringAttributeValue(key, "0123456789abcdef0123456789abcdef") {
			t.Errorf("the envelope accepts a free identifier in %q", key)
		}
	}
}

// TestRunContextVocabulariesEndWithOtherAndNone pins the closed CI and agent
// vocabularies: unique tokens, each ending with other and none.
func TestRunContextVocabulariesEndWithOtherAndNone(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-vocabulary-is-closed", "a-conforming-record-validates")
	token := regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	for name, vocabulary := range map[string][]string{AttrCI: CIProviders, AttrAgent: Agents} {
		n := len(vocabulary)
		if n < 3 || vocabulary[n-2] != Other || vocabulary[n-1] != None {
			t.Errorf("%s vocabulary %v does not end with %q and %q", name, vocabulary, Other, None)
		}
		seen := map[string]bool{}
		for _, value := range vocabulary {
			if !token.MatchString(value) || seen[value] {
				t.Errorf("%s value %q is not a unique token", name, value)
			}
			seen[value] = true
			if !IsStringAttributeValue(name, value) {
				t.Errorf("%s value %q is refused", name, value)
			}
		}
	}
}

func TestRequiredAttributesAreAllowed(t *testing.T) {
	spectest.Proves(t, "telemetry/otlp-push-contract", "cli-usage-vocabulary-is-closed", "every-required-attribute-is-allowed")
	for event, required := range RequiredAttributes {
		allowed := AllowedAttributes[event]
		if allowed == nil {
			t.Fatalf("event %q has required attributes but no AllowedAttributes entry", event)
		}
		for key := range required {
			if _, ok := allowed[key]; !ok {
				t.Errorf("%s requires %q but it is absent from AllowedAttributes", event, key)
			}
		}
	}
}

func assertHasCode(t *testing.T, diags []diag.Diagnostic, code string) {
	t.Helper()
	if !diag.HasErrors(diags) {
		t.Fatalf("expected an error diagnostic with code %q, got none", code)
	}
	for _, d := range diags {
		if d.Code == code {
			return
		}
	}
	t.Fatalf("diagnostics %v do not include expected code %q", diags, code)
}
