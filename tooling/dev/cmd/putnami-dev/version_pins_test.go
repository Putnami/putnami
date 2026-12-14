package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	runtimeproto "go.putnami.dev/protocol/runtime"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"

	"go.putnami.dev/tooling/dev/internal/versionpins"
)

// pinJobOutcome is what one run of the version pin job returned and wrote.
type pinJobOutcome struct {
	status string
	err    error
	events []runtimeproto.Event
}

// runPinJob runs the version pin job over the job context and reads the
// events it wrote on stdout.
func runPinJob(t *testing.T, ctx *pctx.Context) pinJobOutcome {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = write
	done := make(chan string, 1)
	go func() {
		out, _ := io.ReadAll(read)
		done <- string(out)
	}()
	outcome := pinJobOutcome{}
	outcome.status, _, outcome.err = runVersionPinsValidate(ctx, jsonl.New(), nil)
	os.Stdout = saved
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	stream := <-done
	_ = read.Close()
	for _, line := range strings.Split(strings.TrimSpace(stream), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event runtimeproto.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("the job wrote a line the CLI cannot parse: %v\n%s", err, line)
		}
		outcome.events = append(outcome.events, event)
	}
	return outcome
}

func (o pinJobOutcome) summaryLine() string {
	for _, event := range o.events {
		if event.Type == runtimeproto.EventSummary {
			return event.Message
		}
	}
	return ""
}

func (o pinJobOutcome) diagnostic(code string) *runtimeproto.Event {
	for i, event := range o.events {
		if event.Type == runtimeproto.EventDiagnostic && event.Code == code {
			return &o.events[i]
		}
	}
	return nil
}

// versionPinsGitRoot writes the files into a fresh Git work tree, which ignores
// scratch/, and returns its root.
func versionPinsGitRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files[".gitignore"] = "scratch/\n"
	for rel, contents := range files {
		writePinFixture(t, filepath.Join(root, filepath.FromSlash(rel)), contents)
	}
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return root
}

func writePinFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

// In a Git work tree the step reads the candidate cut: an ignored manifest is
// never read, and a candidate one that disagrees fails the job with a usage
// exit, a finding on the file, and the way pins move.
func TestVersionPinsValidateReadsTheCandidateCut(t *testing.T) {
	spectest.Proves(t, feature, "version-pins-agree", "an-npm-package-pinned-twice-fails")
	root := versionPinsGitRoot(t, map[string]string{
		"putnami.workspace.json":   `{"name":"w"}`,
		"package.json":             `{"catalog":{"@putnami/web":"1.0.0"}}`,
		"scratch/app/package.json": `{"dependencies":{"@putnami/web":"0.9.0"}}`,
	})
	ctx := &pctx.Context{ProtocolVersion: 2, WorkspaceRoot: root}
	outcome := runPinJob(t, ctx)
	if outcome.err != nil || outcome.status != "OK" {
		t.Fatalf("status = %q err = %v, want an ignored manifest to be skipped", outcome.status, outcome.err)
	}
	if want := "version pins: 1 pin(s) in 2 file(s) agree"; !strings.Contains(outcome.summaryLine(), want) {
		t.Errorf("summary line = %q, want one containing %q", outcome.summaryLine(), want)
	}

	writePinFixture(t, filepath.Join(root, "app", "package.json"), `{"dependencies":{"@putnami/web":"0.9.0"}}`)
	outcome = runPinJob(t, ctx)
	if outcome.err == nil || protocolcli.ExitCodeForError(outcome.err) != protocolcli.ExitUsage {
		t.Fatalf("error = %v, want disagreeing pins to fail with exit %d", outcome.err, protocolcli.ExitUsage)
	}
	if !strings.Contains(outcome.err.Error(), "putnami upgrade") {
		t.Errorf("failure %q does not name putnami upgrade", outcome.err)
	}
	event := outcome.diagnostic(versionpins.ErrorCodeVersionPinsDisagree)
	if event == nil || event.Location == nil || event.Location.File != "app/package.json" {
		t.Fatalf("events = %+v, want %s naming app/package.json", outcome.events, versionpins.ErrorCodeVersionPinsDisagree)
	}
}

// A job context that names no workspace root is refused before anything is read.
func TestVersionPinsValidateRefusesAContextWithoutRoot(t *testing.T) {
	_, _, err := runVersionPinsValidate(&pctx.Context{}, jsonl.New(), nil)
	if err == nil || protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
		t.Fatalf("error = %v, want an invalid-config refusal", err)
	}
}
