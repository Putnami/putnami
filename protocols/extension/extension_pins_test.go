package extension

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
)

// A reader before rung 35 decodes the manifest without the member and keys
// every byte of the two pinned files, the wider key. The member therefore
// raises no floor: a manifest that declares it loads at the stamp its other
// vocabulary requires, and an older reader loads it too.
func TestATaskThatReadsNoExtensionPinRaisesNoContractFloor(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "a-task-may-read-no-extension-pin", "extension-pins-none-raises-no-contract-floor")
	manifest := []byte(`{"name":"@test/sdd","cliContract":30,"commands":{"validate-workspace":{"activation":"workspace-once","run":[{"id":"links","task":"links"}]}},"tasks":{"links":{"kind":"command","command":"echo","selection":"none","extensionPins":"none"}}}`)
	m, err := NegotiateManifest("sdd.json", manifest)
	if err != nil {
		t.Fatalf("a contract-30 stamp with extensionPins none was refused: %v", err)
	}
	if !m.Tasks["links"].ReadsNoExtensionPin() {
		t.Fatal("extensionPins none did not parse")
	}
	if got := RequiredLoadContract(m); got != protocolcli.SelectionFreeTaskContract {
		t.Fatalf("RequiredLoadContract = %d, want %d: the member raises no floor", got, protocolcli.SelectionFreeTaskContract)
	}
	if got := RequiredCLIContract(m); got == protocolcli.ExtensionPinsContract {
		t.Fatalf("RequiredCLIContract = %d: the member must not raise the stamp", got)
	}
}

// The member has one value.
func TestTheExtensionPinsMemberIsValidated(t *testing.T) {
	m := loadFixtureManifest(t, filepath.Join("fixtures/invalid", "task-extension-pins-unknown.json"))
	var got []string
	for _, d := range ValidateManifest(m) {
		if strings.HasSuffix(d.Field, ".extensionPins") {
			got = append(got, d.Code+" "+d.Field)
		}
	}
	if want := []string{"invalid-enum tasks.check-exec.extensionPins"}; !reflect.DeepEqual(got, want) {
		t.Errorf("extensionPins diagnostics = %v, want %v", got, want)
	}
	valid, diags := ParseManifest([]byte(`{"name":"@test/extension","commands":{"check":{"activation":"workspace-once","run":[{"id":"check","task":"check-exec"}]}},"tasks":{"check-exec":{"kind":"command","command":"echo","extensionPins":"none"}}}`))
	if len(diags) != 0 {
		t.Fatalf("parse: %v", diags)
	}
	if diags := FullValidateManifest(valid); len(diags) != 0 {
		t.Fatalf("a task that reads no extension pin is refused: %v", diags)
	}
}
