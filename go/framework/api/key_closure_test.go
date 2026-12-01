package api

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestTheKeyHoldsTheClientClosureTheCompileTestsBuild keeps the test key whole
// (tooling/cli-repository ADR 0004): the client generation tests compile a
// module that replaces go.putnami.dev/client with this repository's source,
// and the provider contract test one that replaces go.putnami.dev/openapi,
// with GOWORK=off, outside the binaries this module links. keyclosure lists
// that closure and fails on any file options.test.filePatterns does not hold,
// except those of the packages these test binaries link, which their identity
// keys (go/extension ADR 0017).
func TestTheKeyHoldsTheClientClosureTheCompileTestsBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("listing a module's closure is not a short test")
	}
	project, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("go", "run", "./keyclosure/cmd/keyclosure", "-project", project, "-linked",
		"-roots", `[{"Dir":"go/framework/client","Packages":["./..."],"Env":["GOWORK=off"]},`+
			`{"Dir":"go/framework/openapi","Packages":["./..."],"Env":["GOWORK=off"]}]`)
	command.Dir = filepath.Join(repoRoot(t), "tooling", "cli-repository")
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("keyclosure: %v\n%s", err, output)
	}
}
