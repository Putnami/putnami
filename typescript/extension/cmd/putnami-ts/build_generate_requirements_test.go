package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/sdk/extension/jsonl"
)

// A hand-written infra/requirements.json that no declaration of the build
// produces is removed: the file is generated. The build says so, so the
// writer learns why their test still gets no database instead of seeing the
// file vanish.
func TestSyncGeneratedInfraRequirementsWarnsWhenItRemovesAHandWrittenFile(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "infra", "requirements.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"protocolVersion":2,"databases":[{"name":"iam","engine":"postgres"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var warnings []string
	emit := jsonl.New()
	emit.Observe(func(message string) { warnings = append(warnings, message) })
	syncGeneratedInfraRequirements(project, emit)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("infra/requirements.json stat = %v, want it removed", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "removed infra/requirements.json") ||
		!strings.Contains(warnings[0], "not in the file") {
		t.Fatalf("warnings = %q, want the removal and the declaration that produces the file", warnings)
	}
}

// A project that declares nothing and has no file is told nothing.
func TestSyncGeneratedInfraRequirementsIsSilentWithoutAFile(t *testing.T) {
	var warnings []string
	emit := jsonl.New()
	emit.Observe(func(message string) { warnings = append(warnings, message) })
	syncGeneratedInfraRequirements(t.TempDir(), emit)
	if len(warnings) != 0 {
		t.Fatalf("warnings = %q, want none", warnings)
	}
}
