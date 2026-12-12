package cloudcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// TestValidateDependsOnTheBuildStepsItsKeyReads pins validate's prerequisites.
// The Config member's key reads schema/config.json, which a language build's
// describe step commits, and .gen/config-schema.json and the merged values,
// which its generate and config-merge steps write. Without the dependency the
// planner runs the member, a reader of gen that derives from no writer, before
// those writers: a cold run keys it on files the same run then writes, and the
// next unchanged run executes it again. Naming the two steps, as publish does,
// orders it after them and after the other build steps.
func TestValidateDependsOnTheBuildStepsItsKeyReads(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "validation-follows-the-build-it-reads",
		"validate-depends-on-build-generate")
	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Commands map[string]struct {
			DependsOn []string `json:"dependsOn"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if got, want := manifest.Commands["validate"].DependsOn, []string{"build~generate", "build~describe"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("validate dependsOn = %v, want %v", got, want)
	}
}
