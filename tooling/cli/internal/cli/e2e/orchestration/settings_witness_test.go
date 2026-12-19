package orchestration

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// TestTheGoSettingsAnswerIsHeldUntilItsWitnessMoves holds, end to end, the
// settings witness of the Go toolchain (extension protocol ADR
// the-extension-names-what-a-settings-answer-read). The go case's workspace
// runs build through a fake go command that records each call
// (writeFakeGoRoot), with gcc, the C compiler cgo looks up, first on PATH in
// a directory of the test's own.
//
//   - The cold run executes every task, so it prepares putnami-go and asks it
//     what the settings answer read: the CLI records the answer, CGO_ENABLED
//     1, with gcc found in the test's directory.
//   - The unchanged run after it starts no go process: no settings command
//     and no witness.
//   - $GOROOT/go.env, a file the witness names, sets CGO_ENABLED=0: the next
//     run runs the settings command again and executes the tasks again, since
//     the answer keys them, and records the answer CGO_ENABLED 0. The
//     unchanged run after it starts no go process. The extension fixes
//     GOENV=off for the settings command, so no GOENV file is read, and
//     $GOROOT/go.env is the file a Go setting moves in.
//   - gcc leaves the test's directory, so the lookup resolves to the next
//     gcc on PATH: the next run runs the settings command again and executes
//     no task, since go.env still sets CGO_ENABLED=0 and the answer keys
//     every task as before. It prepares putnami-go all the same, so it asks
//     the witness, and records the answer under the gcc it found. The
//     unchanged run after it starts no go process.
//
// Each step starts a margin (fileindex.Margin) after the files it moved, so
// the witness may hold them. The default C compiler of a Linux go binary is
// gcc, and the fake go command reads the process tree from /proc, so the test
// runs on Linux only.
func TestTheGoSettingsAnswerIsHeldUntilItsWitnessMoves(t *testing.T) {
	repotest.Require(t)
	proves := keepFragmentDir(t)
	clitest.RequireShell(t)
	if runtime.GOOS != "linux" {
		t.Skip("the test moves gcc, the default C compiler of a Linux go binary, and its fake go reads /proc")
	}
	tc := extensionCaseNamed(t, "go")
	tc.provisioned = nil
	tc.command = []string{"build", "--all", "--max-parallel", "1"}
	// No Go setting of the host: no go env -w file, no inherited GOFLAGS,
	// no packages driver in place of go list, and no CC, so go env looks up
	// the default C compiler, gcc, and the witness names that lookup.
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPACKAGESDRIVER", "off")
	if inherited, set := os.LookupEnv("CC"); set {
		t.Setenv("CC", inherited) // restores the host's CC after the test
		if err := os.Unsetenv("CC"); err != nil {
			t.Fatal(err)
		}
	}
	root := prepareExtensionCase(t, t.TempDir(), tc)
	hostCC, err := exec.LookPath("gcc")
	if err != nil {
		t.Skipf("the test moves gcc, the C compiler cgo looks up, which is not on PATH: %v", err)
	}
	settingsArgs := goSettingsArgs(t)
	logPath := filepath.Join(t.TempDir(), "go-calls.jsonl")
	fakeRoot := writeFakeGoRoot(t, goRoot(t), logPath, false)
	ccDir := t.TempDir()
	cc := filepath.Join(ccDir, "gcc")
	if err := os.Symlink(hostCC, cc); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOROOT", fakeRoot)
	t.Setenv("PATH", strings.Join([]string{filepath.Join(fakeRoot, "bin"), ccDir, os.Getenv("PATH")}, string(os.PathListSeparator)))
	records := filepath.Join(store.ResolveArtifactStoreRoot(root), store.ToolchainSettingsDir)
	settle := func() { time.Sleep(fileindex.Margin + 100*time.Millisecond) }
	run := func(step string) settingsWitnessRun {
		t.Helper()
		if err := os.WriteFile(logPath, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		r := runSettingsWitnessed(t, root, tc.command, logPath, settingsArgs)
		t.Logf("%s: %s", step, r)
		return r
	}
	unchanged := func(step string) {
		t.Helper()
		r := run(step)
		if len(r.calls) != 0 || r.engine["other"] != 0 || r.executed != 0 {
			t.Errorf("%s started %d go processes (%s) and %d settings commands, and executed %d tasks; want none",
				step, len(r.calls), strings.Join(r.args(), " · "), r.engine["other"], r.executed)
		}
	}
	// A run that runs the settings command prepares putnami-go, executed
	// tasks or not, so it asks the witness, which starts one go env -json.
	reran := func(step string, executes bool) {
		t.Helper()
		r := run(step)
		if r.settings != 1 || r.witness != 1 || r.engine["other"] == 0 {
			t.Errorf("%s ran the settings command %d times and the witness's go env -json %d times, and the engine started %d processes of kind other; "+
				"want 1, 1, and the settings command among them", step, r.settings, r.witness, r.engine["other"])
		}
		if executes != (r.executed > 0) {
			t.Errorf("%s executed %d tasks; want tasks executed: %v", step, r.executed, executes)
		}
	}
	recorded := func(step, cgo, compiler string) {
		t.Helper()
		record := heldSettingsRecord(t, records, fakeRoot)
		if got := cgoEnabled(record.Answer); got != cgo {
			t.Errorf("%s: the recorded settings answer is %q, CGO_ENABLED %q; want %q", step, record.Answer, got, cgo)
		}
		if got := record.resolved("gcc"); got != compiler {
			t.Errorf("%s: the record's witness resolves gcc to %q; want %q", step, got, compiler)
		}
	}

	// The fixture's files, the fake go and the PATH directories are older
	// than the margin when the settings command starts.
	settle()
	// The cold run is the workspace's first: it may prepare putnami-go before
	// it plans, and resolve the toolchain each time.
	if cold := run("the cold run"); cold.executed == 0 || cold.settings < 1 || cold.witness != 1 {
		t.Fatalf("the cold run executed %d tasks, ran the settings command %d times and the witness's go env -json %d times; "+
			"want tasks executed, the settings command run and the witness asked", cold.executed, cold.settings, cold.witness)
	}
	recorded("after the cold run", "1", cc)
	settle()
	unchanged("the unchanged run after the cold run")

	goEnv := filepath.Join(fakeRoot, "go.env")
	content, err := os.ReadFile(goEnv)
	if err != nil {
		t.Fatal(err)
	}
	if len(content) > 0 && content[len(content)-1] != '\n' {
		content = append(content, '\n')
	}
	if err := os.Remove(goEnv); err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, goEnv, string(content)+"CGO_ENABLED=0\n")
	settle()
	reran("the run after go.env set CGO_ENABLED=0", true)
	recorded("after go.env set CGO_ENABLED=0", "0", cc)
	settle()
	unchanged("the unchanged run after the go.env change")

	if err := os.Remove(cc); err != nil {
		t.Fatal(err)
	}
	settle()
	reran("the run after gcc left the test's directory", false)
	recorded("after gcc left the test's directory", "0", hostCC)
	settle()
	unchanged("the unchanged run after gcc moved")

	if !t.Failed() {
		proves("cli/runtime-toolchain-pinning", "a-settings-answer-is-held-under-its-witness",
			"an-unchanged-go-workspace-run-after-a-cold-run-starts-no-go")
	}
}

// settingsWitnessRun is what one run of the settings witness test did: the go
// calls of the fake go command, the engine's processes by kind, how many go
// calls outside any task ran the settings command, how many ran go env
// -json, as the witness does to name what the answer read, and how many tasks
// it executed.
type settingsWitnessRun struct {
	calls    []goCallRecord
	engine   map[string]int64
	settings int
	witness  int
	executed int
}

func (r settingsWitnessRun) String() string {
	return fmt.Sprintf("executed %d · settings commands %d · witness go env -json %d · engine other %d · go calls: %s",
		r.executed, r.settings, r.witness, r.engine["other"], strings.Join(r.args(), " · "))
}

// args is each go call's arguments, joined.
func (r settingsWitnessRun) args() []string {
	out := make([]string, len(r.calls))
	for i, call := range r.calls {
		out[i] = strings.Join(call.Args, " ")
	}
	return out
}

// runSettingsWitnessed runs command with --output=json in the workspace at
// root, fails the test unless it exits 0, and returns what it did: the calls
// the fake go command recorded in logPath, the engine's processes from
// run.orchestration, the go calls outside any task whose arguments are
// settingsArgs, and the tasks that neither reused a result nor were skipped.
// The witness starts one go env -json, from the control process the engine
// starts once the run ended; it does not run the settings command again. That
// process ends after the run's orchestration report, which does not count it.
func runSettingsWitnessed(t *testing.T, root string, command []string, logPath string, settingsArgs []string) settingsWitnessRun {
	t.Helper()
	code, out := clitest.RunGateArgs(t, root, append(slices.Clone(command), "--output=json")...)
	if code != 0 {
		t.Fatalf("putnami %s exit %d:\n%s", strings.Join(command, " "), code, out)
	}
	counts := clitest.ParseCounts(t, out)
	var document protocolcli.Result
	start := strings.Index(out, "{")
	if start < 0 {
		t.Fatalf("putnami %s printed no JSON:\n%s", strings.Join(command, " "), out)
	}
	if err := json.NewDecoder(strings.NewReader(out[start:])).Decode(&document); err != nil || document.Run == nil {
		t.Fatalf("putnami %s printed no run summary (%v):\n%s", strings.Join(command, " "), err, out)
	}
	run := document.Run
	r := settingsWitnessRun{
		calls:    readGoCalls(t, logPath),
		engine:   counts.Engine,
		executed: run.Counts.Total - run.Counts.Skipped - run.Reuse.Sum(),
	}
	for _, call := range r.calls {
		if len(call.Runtime) != 0 || call.Detached {
			continue
		}
		switch {
		case slices.Equal(call.Args, settingsArgs):
			r.settings++
		case len(call.Args) > 1 && call.Args[0] == "env" && call.Args[1] == "-json":
			r.witness++
		}
	}
	return r
}

// goSettingsArgs are the arguments of the settings command the Go
// extension's manifest declares for the go command, with a witness.
func goSettingsArgs(t *testing.T) []string {
	t.Helper()
	var manifest struct {
		Runtime struct {
			Toolchains map[string]struct {
				Settings *struct {
					Args    []string `json:"args"`
					Witness bool     `json:"witness"`
				} `json:"settings"`
			} `json:"toolchains"`
		} `json:"runtime"`
	}
	readJSON(t, "go/extension/putnami.extension.json", &manifest)
	settings := manifest.Runtime.Toolchains["runtimeCompiler"].Settings
	if settings == nil || !settings.Witness || len(settings.Args) == 0 {
		t.Fatalf("go/extension/putnami.extension.json declares no witnessed settings command for runtimeCompiler: %+v", settings)
	}
	return settings.Args
}

// settingsRecordRead is what the test reads of a settings record: the
// answer, the files its witness names and the programs it looked up.
type settingsRecordRead struct {
	Answer string `json:"answer"`
	Files  []struct {
		Path string `json:"path"`
	} `json:"files"`
	Lookups []struct {
		Name     string `json:"name"`
		Resolved string `json:"resolved"`
	} `json:"lookups"`
}

// resolved is the file the record's lookup of name resolved to, empty when
// it names no such lookup or the lookup found nothing.
func (r settingsRecordRead) resolved(name string) string {
	for _, lookup := range r.Lookups {
		if lookup.Name == name {
			return lookup.Resolved
		}
	}
	return ""
}

// heldSettingsRecord is the settings record in dir whose witness names a file
// under goRoot: the record of the test's runs, which share one command, one
// executable and one environment, so one key. It fails the test when there is
// none, or more than one.
func heldSettingsRecord(t *testing.T, dir, goRoot string) settingsRecordRead {
	t.Helper()
	found := settingsRecordsUnder(t, dir, goRoot)
	if len(found) != 1 {
		t.Fatalf("%s holds %d settings records whose witness names a file under %s, want 1: %+v", dir, len(found), goRoot, found)
	}
	for _, record := range found {
		return record
	}
	return settingsRecordRead{}
}

// forgetSettingsRecords removes the settings records of the artifact store of
// the workspace at root whose witness names a file under goRoot, and no other:
// the marked tests share one artifact store.
func forgetSettingsRecords(t *testing.T, root, goRoot string) {
	t.Helper()
	for path := range settingsRecordsUnder(t, filepath.Join(store.ResolveArtifactStoreRoot(root), store.ToolchainSettingsDir), goRoot) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// settingsRecordsUnder reads, by path, the settings records in dir whose
// witness names a file under goRoot.
func settingsRecordsUnder(t *testing.T, dir, goRoot string) map[string]settingsRecordRead {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	found := map[string]settingsRecordRead{}
	for _, entry := range entries {
		// A record is written to a temporary file named with a dot first,
		// then renamed.
		if strings.HasPrefix(entry.Name(), ".") || entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var record settingsRecordRead
		if json.Unmarshal(data, &record) != nil {
			continue
		}
		for _, file := range record.Files {
			if strings.HasPrefix(file.Path, goRoot+string(filepath.Separator)) {
				found[path] = record
				break
			}
		}
	}
	return found
}

// cgoEnabled is the last line of an answer of go env GOOS GOARCH
// CGO_ENABLED.
func cgoEnabled(answer string) string {
	lines := strings.Split(strings.TrimSpace(answer), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
