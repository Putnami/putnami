package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/sdd/extension/internal/sdd"
)

// versionPinsGitRoot writes the files into a fresh Git work tree, which ignores
// scratch/, and returns its root.
func versionPinsGitRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files[".gitignore"] = "scratch/\n"
	for rel, contents := range files {
		writeFixture(t, filepath.Join(root, filepath.FromSlash(rel)), contents)
	}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return root
}

// In a Git work tree the step reads the candidate cut: an ignored manifest is
// never read, and a candidate one that disagrees fails the job with a usage
// exit, a finding on the file, and the way pins move.
func TestVersionPinsValidateReadsTheCandidateCut(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "version-pins-agree", "an-npm-package-pinned-twice-fails")
	files := map[string]string{
		"putnami.workspace.json":   `{"name":"w"}`,
		"package.json":             `{"catalog":{"@putnami/web":"1.0.0"}}`,
		"scratch/app/package.json": `{"dependencies":{"@putnami/web":"0.9.0"}}`,
	}
	root := versionPinsGitRoot(t, files)
	outcome := runJob(t, runVersionPinsValidate, workspaceJobContext(root, nil))
	if outcome.err != nil || outcome.status != "OK" {
		t.Fatalf("status = %q err = %v, want an ignored manifest to be skipped", outcome.status, outcome.err)
	}
	if want := "version pins: 1 pin(s) in 2 file(s) agree"; !strings.Contains(outcome.summaryLine(), want) {
		t.Errorf("summary line = %q, want one containing %q", outcome.summaryLine(), want)
	}

	writeFixture(t, filepath.Join(root, "app", "package.json"), `{"dependencies":{"@putnami/web":"0.9.0"}}`)
	outcome = runJob(t, runVersionPinsValidate, workspaceJobContext(root, nil))
	if outcome.err == nil || outcome.exitCode() != protocolcli.ExitUsage {
		t.Fatalf("error = %v (exit %d), want disagreeing pins to fail with %d", outcome.err, outcome.exitCode(), protocolcli.ExitUsage)
	}
	if !strings.Contains(outcome.err.Error(), "putnami upgrade") {
		t.Errorf("failure %q does not name putnami upgrade", outcome.err)
	}
	event := findDiagnosticEvent(outcome.diagnostics(), sdd.ErrorCodeVersionPinsDisagree)
	if event == nil || event.Location == nil || event.Location.File != "app/package.json" {
		t.Fatalf("diagnostic events = %+v, want %s naming app/package.json", outcome.diagnostics(), sdd.ErrorCodeVersionPinsDisagree)
	}
}
