package extension

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/features/spectest"
)

// supervisorManifest declares a verb that names a supervisor command of the
// same manifest, the way @putnami/dev's serve verb names serve-up.
const supervisorManifest = `{
  "name": "@acme/dev",
  "cliContract": %d,
  "verbs": [
    {"name": "serve", "description": "Serve the system.", "traits": {"workload": "serve", "requiresRunnable": true}, "supervisor": "serve-up"}
  ],
  "commands": {
    "serve-up": {
      "description": "Serve the selected projects and their upstream.",
      "traits": {"workload": "serve"},
      "run": [{"id": "up", "task": "serve-up"}]
    }
  },
  "tasks": {
    "serve-up": {"kind": "command", "command": "acme-dev", "args": ["serve", "up"], "cache": false, "timeoutMs": -1}
  }
}`

func TestVerbSupervisor_RequiresContract33(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-verb-names-its-supervisor", "a-supervisor-names-a-command-of-the-manifest")
	spectest.Proves(t, "extension/manifest-contract", "later-rungs-raise-the-contract-floor", "a-verb-supervisor-requires-contract-33")
	t.Parallel()
	m, diags := ParseManifest(fmt.Appendf(nil, supervisorManifest, protocolcli.VerbSupervisorContract))
	if diag.HasErrors(diags) {
		t.Fatal(diags)
	}
	if diags := FullValidateManifest(m); diag.HasErrors(diags) {
		t.Fatalf("a verb whose supervisor is a command of the manifest must validate: %v", diags)
	}
	if !DeclaresVerbSupervisor(m) {
		t.Fatal("DeclaresVerbSupervisor = false for a verb that names serve-up")
	}
	if got := RequiredLoadContract(m); got != protocolcli.VerbSupervisorContract {
		t.Fatalf("RequiredLoadContract = %d, want %d", got, protocolcli.VerbSupervisorContract)
	}
	if got := RequiredCLIContract(m); got != protocolcli.VerbSupervisorContract {
		t.Fatalf("RequiredCLIContract = %d, want %d", got, protocolcli.VerbSupervisorContract)
	}
	if _, err := NegotiateManifest("putnami.extension.json", fmt.Appendf(nil, supervisorManifest, protocolcli.VerbSupervisorContract)); err != nil {
		t.Fatalf("a supervisor stamped 33 must load: %v", err)
	}
}

func TestVerbSupervisor_BelowContract33DoesNotLoad(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-verb-names-its-supervisor", "a-supervisor-below-contract-33-does-not-load")
	spectest.Proves(t, "extension/manifest-contract", "later-rungs-raise-the-contract-floor", "a-verb-supervisor-below-contract-33-does-not-load")
	t.Parallel()
	m, err := NegotiateManifest("putnami.extension.json", fmt.Appendf(nil, supervisorManifest, protocolcli.ArtifactInputsContract))
	if err == nil || m != nil {
		t.Fatalf("a supervisor stamped %d loaded", protocolcli.ArtifactInputsContract)
	}
	for _, fragment := range []string{"requires 33 for a verb that names its supervisor", "re-package the extension"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("error %q misses %q", err, fragment)
		}
	}
}

// A vocabulary that names no supervisor keeps the stamp it had: the rung is
// additive.
func TestVerbSupervisor_AVocabularyWithoutOneKeepsItsStamp(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-verb-names-its-supervisor", "no-supervisor-keeps-the-stamp")
	t.Parallel()
	m, diags := ParseManifest(fmt.Appendf(nil, vocabularyManifest, protocolcli.VerbVocabularyContract))
	if diag.HasErrors(diags) {
		t.Fatal(diags)
	}
	if DeclaresVerbSupervisor(m) {
		t.Fatal("DeclaresVerbSupervisor = true for a vocabulary that names none")
	}
	if got := RequiredCLIContract(m); got != protocolcli.VerbVocabularyContract {
		t.Fatalf("RequiredCLIContract = %d, want %d", got, protocolcli.VerbVocabularyContract)
	}
}

func TestVerbSupervisor_ValidationCodes(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-verb-names-its-supervisor", "supervisor-rules-report-their-codes")
	t.Parallel()
	for _, tc := range []struct {
		name       string
		supervisor string
		want       []string
	}{
		{"a command of the manifest", "serve-up", nil},
		{"not a command name", "Serve Up", []string{"invalid-verb-supervisor"}},
		{"the verb itself", "serve", []string{"unknown-verb-supervisor"}},
		{"no command of the manifest", "compose-up", []string{"unknown-verb-supervisor"}},
	} {
		m := &Manifest{
			Commands: map[string]CommandDefinition{"serve-up": {}},
			Verbs:    []VerbDefinition{{Name: "serve", Description: "Serve.", Supervisor: tc.supervisor}},
		}
		diags := ValidateVerbs(m)
		if got := diagCodes(diags); len(got)+len(tc.want) > 0 && !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: codes = %v, want %v", tc.name, got, tc.want)
		}
		for _, d := range diags {
			if d.Field != "verbs[0].supervisor" {
				t.Errorf("%s: field = %q, want verbs[0].supervisor", tc.name, d.Field)
			}
		}
	}
}
