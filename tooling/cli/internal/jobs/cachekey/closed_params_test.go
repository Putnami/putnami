package cachekey

import (
	"encoding/json"
	"path/filepath"
	"testing"

	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/store"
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
		t.Error("a task of an extension without a catalog lost the registries")
	}
	if _, ok := open["infra"]; !ok {
		t.Error("a task of an extension without a catalog lost a CI-default flag")
	}
}

// A closed task of an extension without a catalog receives the registries and
// its ciDefault flags; its key reads what it receives, so a different
// ciDefault value or registry entry moves it, and a task that receives
// neither keeps its key.
func TestADeliveredRegistryOrCIDefaultKeysATaskWithoutACatalog(t *testing.T) {
	spectest.Proves(t, environmentSpec, "a-key-reads-the-environment-its-catalog-names", "a-delivered-registry-or-ci-default-keys-a-task-without-a-catalog")
	f := newEnvironmentFixture(t)
	f.extension.Environment = nil
	_, plain := f.readerAndOther()
	if got := DeliveredParamsIdentity(f.ws, plain, nil); got != "" {
		t.Fatalf("a task that receives no registry and no ciDefault flag keys %q", got)
	}

	ci := "require"
	f.extension.Jobs = map[string]*extension.JobDefinition{"build": {
		Flags: map[string]extension.FlagDefinition{"infra": {Type: "string", Default: "auto", CIDefault: ci}},
	}}
	_, other := f.readerAndOther()
	key := func(params extension.ParamMap) string {
		t.Helper()
		cm := store.NewCacheManager(store.NewLocalStore(filepath.Join(f.ws.Root, ".putnami", "store")))
		h, err := ComputeJobCacheHash(f.ws, other, params, nil, cm, nil)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	local, onCI := key(extension.ParamMap{"infra": "auto"}), key(extension.ParamMap{"infra": "require"})
	if local == onCI {
		t.Error("a different ciDefault flag value kept the key of a task without a catalog")
	}
	if key(extension.ParamMap{"infra": "auto"}) != local {
		t.Error("the same ciDefault flag value moved the key")
	}

	f.project.Registries = map[string]json.RawMessage{"go": json.RawMessage(`{"url":"https://proxy"}`)}
	before := key(extension.ParamMap{"infra": "auto"})
	f.project.Registries = map[string]json.RawMessage{"go": json.RawMessage(`{"url":"https://mirror"}`)}
	if key(extension.ParamMap{"infra": "auto"}) == before {
		t.Error("a different registry entry kept the key of a task without a catalog")
	}
}
