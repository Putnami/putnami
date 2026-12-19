package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"go.putnami.dev/cli/model/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

func settingsWitnessTestRequest() toolchain.SettingsWitnessQuestion {
	return toolchain.SettingsWitnessQuestion{Toolchain: "go", Executable: "/usr/local/go/bin/go", Args: []string{"env", "GOOS"}}
}

// The end of a run prepares no runtime: an extension whose runtime the run
// did not prepare is not asked.
func TestSettingsWitnessAskerAsksNoUnpreparedRuntime(t *testing.T) {
	ask := settingsWitnessAsker(t.TempDir())
	_, err := ask(context.Background(), &extension.ExtensionDescription{Name: "@acme/go"}, nil, settingsWitnessTestRequest())
	if !errors.Is(err, errSettingsWitnessUnasked) {
		t.Fatalf("error = %v, want the unprepared runtime unasked", err)
	}
}

// A hosted run keeps the custody of its credential: a runtime that is
// repository code is not asked, and no repository code is recorded.
func TestSettingsWitnessAskerKeepsTheCustodyOfAHostedRun(t *testing.T) {
	restore := runcredential.SetForTest("run-bearer")
	defer restore()
	ext := &extension.ExtensionDescription{Name: "@acme/go", LocalSource: true, RuntimeExecutable: filepath.Join(t.TempDir(), "runtime")}
	_, err := settingsWitnessAsker(t.TempDir())(context.Background(), ext, nil, settingsWitnessTestRequest())
	if !errors.Is(err, errSettingsWitnessUnasked) {
		t.Fatalf("error = %v, want the repository-code runtime unasked in a hosted run", err)
	}
	if err := runcredential.RequireCustody("the cache provider of @acme/cache"); err != nil {
		t.Fatalf("the witness recorded repository code: %v", err)
	}
}

// Outside a hosted run, the prepared runtime is started with the witness
// call; a missing executable fails the call, which records nothing.
func TestSettingsWitnessAskerStartsThePreparedRuntime(t *testing.T) {
	ext := &extension.ExtensionDescription{Name: "@acme/go", LocalSource: true, RuntimeExecutable: filepath.Join(t.TempDir(), "runtime")}
	_, err := settingsWitnessAsker(t.TempDir())(context.Background(), ext, nil, settingsWitnessTestRequest())
	var failure *wsproto.ProbeFailure
	if !errors.As(err, &failure) || failure.Kind != wsproto.ProbeFailureUnavailable {
		t.Fatalf("error = %v, want the prepared runtime started and found missing", err)
	}
}
