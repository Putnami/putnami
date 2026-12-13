package cachekey

import (
	"encoding/json"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// A closed task receives the project's registry entries only when its key
// reads them or it reaches the network, and no flag whose value follows the
// CI variable unless its key reads it; an open task receives both as before.
func TestAClosedTaskReceivesNoUnkeyedRegistryOrCIDefault(t *testing.T) {
	spectest.Proves(t, environmentSpec, "a-closed-task-receives-only-what-its-key-reads", "a-closed-task-receives-no-unkeyed-registry-or-ci-default")
	f := newEnvironmentFixture(t)
	f.project.Registries = map[string]json.RawMessage{"go": json.RawMessage(`{"url":"https://proxy"}`)}
	ci := "require"
	f.extension.Jobs = map[string]*extension.JobDefinition{"build": {
		Flags: map[string]extension.FlagDefinition{
			"infra":   {Type: "string", Default: "auto", CIDefault: ci},
			"verbose": {Type: "boolean", Default: false},
		},
	}}
	params := extension.ParamMap{"infra": "require", "verbose": true}

	reader, other := f.readerAndOther()
	keyed := f.job("test", map[string]extension.TaskInputPort{"infra": {From: "params"}})
	network := f.job("fetch", nil)
	network.Extension.Tasks["fetch"] = extension.TaskDefinition{Declares: &extension.TaskDeclaration{Effects: []string{extensionproto.EffectNetwork}}}

	for name, tc := range map[string]struct {
		got        extension.ParamMap
		registries bool
		infra      bool
	}{
		"a task that reads the registries": {DeliveredJobParams(reader, params, nil), true, false},
		"a task that reads neither":        {DeliveredJobParams(other, params, nil), false, false},
		"a task whose key reads the flag":  {DeliveredJobParams(keyed, params, nil), false, true},
		"a network task":                   {DeliveredJobParams(network, params, nil), true, false},
	} {
		if _, ok := tc.got["registries"]; ok != tc.registries {
			t.Errorf("%s: registries delivered = %v, want %v", name, ok, tc.registries)
		}
		if _, ok := tc.got["infra"]; ok != tc.infra {
			t.Errorf("%s: infra delivered = %v, want %v", name, ok, tc.infra)
		}
		if tc.got["verbose"] != true {
			t.Errorf("%s: a flag without a CI default was withheld", name)
		}
	}

	f.extension.Environment = nil
	open := DeliveredJobParams(other, params, nil)
	if _, ok := open["registries"]; !ok {
		t.Error("an open task lost the registries")
	}
	if _, ok := open["infra"]; !ok {
		t.Error("an open task lost a CI-default flag")
	}
}
