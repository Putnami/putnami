// Package clitest holds the test-only helpers the end-to-end packages under
// internal/cli/e2e share: driving one real CLI invocation (cli.NewApp →
// App.Run) inside a fixture workspace while both process streams are
// captured, and the gate fixture those invocations run against.
//
// Those tests swap os.Stdout/os.Stderr, change the working directory and set
// the environment, all process-wide, so Go runs them one after another within
// their test binary. Each e2e package is its own binary, which is what keeps
// their 5-11 s sessions from holding internal/cli's 300 other tests serial.
// A test that needs any of the three lives in an e2e package, never
// in internal/cli; internal/cli's serial-test ratchet counts what is left.
//
// Nothing here may be imported by a production (non-_test.go) file, for the
// reason internal/commands/sharedtest gives: it keeps "testing" out of the
// shipped binary's dependency graph. It imports internal/cli, so package cli's
// own tests cannot import it back (that would be an import cycle); they keep
// their unexported copies of the small helpers instead.
package clitest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/protocol/evidence"
	"go.putnami.dev/protocol/features"
	"go.putnami.dev/tooling/cli/internal/repotest"

	protocolcli "go.putnami.dev/protocol/cli"
	extensionproto "go.putnami.dev/protocol/extension"
	registryproto "go.putnami.dev/protocol/registry"
	"go.putnami.dev/sdk/extension/gittest"
	"go.putnami.dev/tooling/cli/internal/cli"
	"go.putnami.dev/tooling/cli/internal/commands/lifecycle"
	"go.putnami.dev/tooling/cli/internal/commands/sharedtest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/machineproc"
	"go.putnami.dev/tooling/cli/internal/template"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// ChangePlanTaskDeadlineMs is the budget of a fixture task that `ci
// change-plan` plans. Every other fixture task declares
// "timeoutMs": -1, the manifest's unbounded sentinel, because a wall-clock
// budget fires on a loaded host and reads as the regression a test guards.
// The ChangePlan projection refuses a task with no hard deadline, so these
// tasks take the engine's default instead: five minutes, far above any host
// load, for a shell that exits at once.
const ChangePlanTaskDeadlineMs = scheduler.DefaultTimeoutMs

// telemetryOffEnv is the variable Main sets so that no CLI a test runs, in
// process or as a child, records or sends usage telemetry.
const telemetryOffEnv = "DO_NOT_TRACK"

// TelemetryEndpointEnv and RefusingEndpoint point the telemetry a test turns
// on at an address that refuses every connection.
const (
	TelemetryEndpointEnv = "PUTNAMI_TELEMETRY_ENDPOINT"
	RefusingEndpoint     = "http://127.0.0.1:1"
)

// Main is the TestMain body of an e2e package. It drops a hosted run's
// invocation broker before any test runs: the broker wins over every
// authored route while answering 401 to a test archive, so a test that
// exercises it sets it with t.Setenv. internal/cli's own TestMain does the
// same for the package the e2e tests were carved out of.
func Main(m *testing.M) int {
	AnswerRegistryTokenSeam()
	repotest.UnsetInjectedGoSettings()
	// No test run reaches the user's machine process.
	_ = os.Setenv(machineproc.Env, "off")
	// No test run records or sends usage telemetry, nor prints its notice,
	// unless the test turns telemetry on itself; the endpoint refuses, so
	// none reaches a receiver.
	_ = os.Setenv(telemetryOffEnv, "1")
	_ = os.Setenv(TelemetryEndpointEnv, RefusingEndpoint)
	_ = os.Unsetenv(extension.PrivatePutRegistryURLEnv)
	return m.Run()
}

// AnswerRegistryTokenSeam answers `cloud registry-token` when the test binary
// was started as the CLI of a run: an engine the test runs in process, or a
// job it starts, calls its own executable for a native registry credential. It answers as a CLI signed in to no cloud, exit 3 and no
// token, and exits, so the start is counted and nothing leaves the host. A
// TestMain that dispatches on other roles calls it first.
func AnswerRegistryTokenSeam() {
	if len(os.Args) > 2 && os.Args[1] == registryproto.SeamParentCommand && os.Args[2] == registryproto.SeamSubcommand {
		fmt.Fprintln(os.Stderr, "putnami: not signed in; run putnami cloud login")
		os.Exit(protocolcli.ExitAuth)
	}
}

// RequireShell skips the test where /bin/sh, which every fixture task is
// written for, is unavailable.
func RequireShell(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable on this platform")
	}
}

// WriteFile writes content at path, creating the parent directories.
func WriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// CaptureStdoutStderr captures both standard streams produced by fn, stdout
// first. It swaps the real *os.File descriptors, so output a spawned engine or
// provider child inherits is captured too, not only writes routed through an
// io.Writer the code under test was handed.
func CaptureStdoutStderr(t *testing.T, fn func()) string {
	t.Helper()
	stdout, stderr := CaptureStreams(t, fn)
	return stdout + stderr
}

// CaptureStreams is CaptureStdoutStderr with the two streams kept apart, for a
// test that pins what reaches each one.
func CaptureStreams(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()

	origOut, origErr := os.Stdout, os.Stderr
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe stdout: %v", err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		_ = wOut.Close()
		_ = rOut.Close()
		t.Fatalf("os.Pipe stderr: %v", err)
	}
	os.Stdout = wOut
	os.Stderr = wErr
	defer func() {
		os.Stdout = origOut
		os.Stderr = origErr
		_ = wOut.Close()
		_ = wErr.Close()
		_ = rOut.Close()
		_ = rErr.Close()
	}()

	outDone := sharedtest.DrainCapturedStream(rOut)
	errDone := sharedtest.DrainCapturedStream(rErr)
	fn()

	os.Stdout = origOut
	os.Stderr = origErr
	if err := wOut.Close(); err != nil {
		t.Fatalf("close stdout writer: %v", err)
	}
	if err := wErr.Close(); err != nil {
		t.Fatalf("close stderr writer: %v", err)
	}
	out := <-outDone
	if out.Err != nil {
		t.Fatalf("read stdout: %v", out.Err)
	}
	errBuf := <-errDone
	if errBuf.Err != nil {
		t.Fatalf("read stderr: %v", errBuf.Err)
	}
	return string(out.Data), string(errBuf.Data)
}

// RunGateArgs drives one arbitrary invocation of the real CLI in the fixture
// workspace, so a scenario can narrow the selection the way a CI run does. It
// returns the exit code and both captured streams.
func RunGateArgs(t *testing.T, wsRoot string, args ...string) (int, string) {
	t.Helper()
	return RunGateArgsContext(t, context.Background(), wsRoot, args...)
}

// RunGateArgsContext is RunGateArgs with a caller-owned context, so a test can
// interrupt the run the way the shipped binary's signal handler does.
//
// Each invocation starts from no process memo (ForgetProcessMemos), as the
// shipped binary's run in its own process or in a machine worker does: what
// an earlier invocation of the test process memoized, such as the directories
// Git ignored before a run created them, is read from disk again.
func RunGateArgsContext(t *testing.T, ctx context.Context, wsRoot string, args ...string) (int, string) {
	t.Helper()
	var code int
	output := CaptureStdoutStderr(t, func() {
		ForgetProcessMemos()
		app, err := cli.NewApp()
		if err != nil {
			t.Fatalf("NewApp: %v", err)
		}
		t.Chdir(wsRoot)
		code = app.Run(ctx, args)
	})
	return code, output
}

// ForgetProcessMemos drops what a CLI process memoizes for its life, as a
// machine worker does before each run it serves (cmd/putnami): the test
// process runs many invocations, and each must read what is on disk now, as
// a new process does. RunGateArgs calls it; a test that calls App.Run itself
// calls it before each invocation.
func ForgetProcessMemos() {
	workspace.ForgetProcessMemos()
	extension.ForgetProcessMemos()
	lifecycle.ForgetProcessMemos()
	template.ForgetProcessMemos()
}

// InitGitRepo turns dir into a repository with one commit on main, so the
// CLI can bind a tree and capture a source from it.
func InitGitRepo(t *testing.T, dir string) {
	t.Helper()
	RunGit(t, dir, "init")
	RunGit(t, dir, "config", "user.email", "test@test.com")
	RunGit(t, dir, "config", "user.name", "Test")
	RunGit(t, dir, "config", "commit.gpgsign", "false")
	RunGit(t, dir, "add", "-A")
	RunGit(t, dir, "commit", "-m", "initial")
	RunGit(t, dir, "branch", "-M", "main")
}

// RunGit runs git in dir with a fixed identity and fails the test on error.
func RunGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := gittest.Command(dir, args...)
	cmd.Env = append(cmd.Env,
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// GitOutput runs git in dir and returns its stdout.
func GitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := gittest.Command(dir, args...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

// GateFixture writes the gate fixture: a workspace whose one project runs a
// shell gate task under every gate command, recording each execution in
// app/calls. With fail the task exits 7.
func GateFixture(t *testing.T, fail bool) string {
	t.Helper()
	root := t.TempDir()
	WriteFile(t, filepath.Join(root, "putnami.workspace.json"), `{"name":"gate-fixture","includes":["extension","app"]}`)
	WriteFile(t, filepath.Join(root, "app", "putnami.json"), `{"name":"app","extensions":["@fixture/gate"]}`)
	WriteFile(t, filepath.Join(root, "app", "gate.project"), "")
	WriteFile(t, filepath.Join(root, "extension", "putnami.json"), `{"name":"@fixture/gate"}`)
	WriteFile(t, filepath.Join(root, "extension", "gate.sh"), `echo ran >> "$PUTNAMI_PROJECT_ROOT/calls"
if [ -f "$PUTNAMI_PROJECT_ROOT/fail" ]; then
  echo "intentional gate fixture failure" >&2
  exit 7
fi
`)
	commands := map[string]extensionproto.CommandDefinition{}
	for _, command := range []string{"lint", "test", "build", "validate", "validate-workspace", "format"} {
		commands[command] = extensionproto.CommandDefinition{ActivationFiles: []string{"gate.project"}, Run: []extensionproto.PipelineStep{{ID: "check", Task: "check"}}}
	}
	// format rewrites sources.
	format := commands["format"]
	format.Traits = &extensionproto.CommandTraits{RewritesSources: true}
	commands["format"] = format
	disabled := false
	manifest := extensionproto.Manifest{
		Name: "@fixture/gate", Version: "1.0.0", CLIContract: protocolcli.CommandKindContract, Commands: commands,
		// The task declares resources, which a change plan carries.
		Tasks: map[string]extensionproto.TaskDefinition{"check": {
			Kind: "command", Command: "/bin/sh", Args: []string{"{extensionRoot}/gate.sh"}, Cache: &extensionproto.TaskCachePolicy{Enabled: &disabled}, TimeoutMs: ChangePlanTaskDeadlineMs,
			Reads:  []extensionproto.ResourceRef{{ID: extensionproto.ResourceIDSources}},
			Writes: []extensionproto.ResourceRef{{ID: "calls", Scope: extensionproto.ResourceScopeWorkspace}},
		}},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	WriteFile(t, filepath.Join(root, "extension", "putnami.extension.json"), string(data))
	if fail {
		WriteFile(t, filepath.Join(root, "app", "fail"), "")
	}
	return root
}

// ProjectPaths runs `putnami projects list --output=json` in the workspace and
// returns the path of each project it lists, sorted.
func ProjectPaths(t *testing.T, wsRoot string) []string {
	t.Helper()
	code, out := RunGateArgs(t, wsRoot, "projects", "list", "--output=json")
	if code != 0 {
		t.Fatalf("projects list exit %d:\n%s", code, out)
	}
	start := strings.Index(out, "{")
	if start < 0 {
		t.Fatalf("projects list printed no JSON document:\n%s", out)
	}
	var document struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(strings.NewReader(out[start:])).Decode(&document); err != nil {
		t.Fatalf("projects list printed no JSON document (%v):\n%s", err, out)
	}
	type row struct {
		Path string `json:"path"`
	}
	var rows []row
	if err := json.Unmarshal(document.Data, &rows); err != nil {
		var one row
		if err := json.Unmarshal(document.Data, &one); err != nil {
			t.Fatalf("projects list data is no project row (%v):\n%s", err, out)
		}
		rows = []row{one}
	}
	paths := make([]string, 0, len(rows))
	for _, r := range rows {
		paths = append(paths, r.Path)
	}
	sort.Strings(paths)
	return paths
}

// ProofLines states the observations of a report-shaped fixture, a JSON
// object with an "observations" array, as the proof lines of an evidence
// fragment file, one per observation.
func ProofLines(t testing.TB, report string) string {
	t.Helper()
	var parsed struct {
		Observations []features.VerificationObservation `json:"observations"`
	}
	if err := json.Unmarshal([]byte(report), &parsed); err != nil {
		t.Fatalf("fixture %q is not report-shaped: %v", report, err)
	}
	var lines strings.Builder
	for _, observation := range parsed.Observations {
		line, err := json.Marshal(evidence.ProofOf(evidence.FragmentSource{Format: "putnami-spectest"}, observation))
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(line)
		lines.WriteByte('\n')
	}
	return lines.String()
}
