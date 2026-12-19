package toolchain

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	model "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
)

// settingsFixture resolves a compiler that answers its version and whose
// settings command answers settings, or fails with settingsErr when it is set,
// and returns the extension that holds the resolution and the record of the
// compiler's runs.
func settingsFixture(t *testing.T, workspaceRoot, bin, settings, settingsErr string, base []string) (*model.ExtensionDescription, string) {
	t.Helper()
	record := filepath.Join(t.TempDir(), "runs.jsonl")
	outcome := fixtureproc.Outcome{Stdout: settings}
	if settingsErr != "" {
		outcome = fixtureproc.Outcome{Stderr: settingsErr, Exit: 1}
	}
	fixtureproc.Write(t, filepath.Join(bin, "compiler"), fixtureproc.Program{
		Record: record,
		Stdout: "1.2.3\n",
		On:     map[string]fixtureproc.Outcome{"env SETTING_A SETTING_B": outcome},
	})
	requirement := runtimeToolchainFixture("compiler")
	requirement.Settings = &extensionproto.RuntimeToolchainSettings{Args: []string{"env", "SETTING_A", "SETTING_B"}}
	ext := runtimeToolchainExtension(requirement)
	ext.Environment = machineCatalog("SETTING_A", "SETTING_B")
	if err := resolveRuntimeToolchainsContext(context.Background(), workspaceRoot, ext, []string{"compiler"}, base); err != nil {
		t.Fatal(err)
	}
	return ext, record
}

// machineCatalog classes names machine, so the settings probe receives them.
func machineCatalog(names ...string) *extensionproto.EnvironmentCatalog {
	catalog := &extensionproto.EnvironmentCatalog{Variables: map[string]extensionproto.EnvironmentVariable{}}
	for _, name := range names {
		catalog.Variables[name] = extensionproto.EnvironmentVariable{Class: extensionproto.EnvironmentClassMachine}
	}
	return catalog
}

// settingsIn resolves a compiler of its own directory, alone on PATH, with
// settingsFixture. The identity hashes no path, so each directory resolves to
// the same identity.
func settingsIn(t *testing.T, workspaceRoot, settings, settingsErr string) *model.ExtensionDescription {
	t.Helper()
	bin := t.TempDir()
	ext, _ := settingsFixture(t, workspaceRoot, bin, settings, settingsErr, []string{"PATH=" + bin})
	return ext
}

// settingsKey is the cache key a task bound to the compiler of ext reads.
func settingsKey(ext *model.ExtensionDescription) string {
	return CacheToolchainVersion(&jobs.ScheduledJob{Extension: ext, JobDef: &model.JobDefinition{Toolchains: []string{"compiler"}}})
}

func TestRuntimeToolchainSettingsKeyTheTasksAndNotTheIdentity(t *testing.T) {
	workspaceRoot := t.TempDir()
	writeRuntimeToolchainLock(t, workspaceRoot, "compiler", "1.2.3", "integrity-a")
	first := settingsIn(t, workspaceRoot, "-tags=a\nlinux\n", "")
	changed := settingsIn(t, workspaceRoot, "-tags=b\nlinux\n", "")
	same := settingsIn(t, workspaceRoot, "-tags=a\nlinux\n", "")

	if settingsKey(first) == settingsKey(changed) {
		t.Fatalf("a changed settings answer kept the task key %q", settingsKey(first))
	}
	if settingsKey(first) != settingsKey(same) {
		t.Fatalf("an unchanged settings answer moved the task key: %q, then %q", settingsKey(first), settingsKey(same))
	}
	if !strings.Contains(settingsKey(first), ";runtime-settings=compiler=") {
		t.Fatalf("task key %q names no settings of the compiler", settingsKey(first))
	}
	spectest.Proves(t, "cli/runtime-toolchain-pinning", "settings-key-results", "a-task-cache-key-follows-the-settings-answer")

	identity := first.RuntimeToolchains["compiler"].Identity
	if changed.RuntimeToolchains["compiler"].Identity != identity {
		t.Fatal("the toolchain identity read the settings answer")
	}
	if got := RuntimeToolchainIdentityForRefs(first, []string{"compiler"}); strings.Contains(got, first.RuntimeToolchains["compiler"].Settings) {
		t.Fatalf("the identity of the refs %q holds the settings digest", got)
	}
	locked, err := LockedRuntimeToolchainIdentityForRefs(workspaceRoot, first, []string{"compiler"})
	if err != nil {
		t.Fatal(err)
	}
	if locked != RuntimeToolchainIdentityForRefs(changed, []string{"compiler"}) {
		t.Fatalf("the identity computed from the lock %q differs from the resolved one under other settings", locked)
	}
	spectest.Proves(t, "cli/runtime-toolchain-pinning", "settings-key-results", "the-toolchain-identity-does-not-read-the-settings")
}

func TestRuntimeToolchainSettingsRunWithTheJobEnvironment(t *testing.T) {
	workspaceRoot := t.TempDir()
	writeRuntimeToolchainLock(t, workspaceRoot, "compiler", "1.2.3", "integrity-a")
	bin := filepath.Join(t.TempDir(), "root", "bin")
	base := []string{"PATH=/usr/bin" + string(os.PathListSeparator) + bin, "SETTING_A=-tags=from-the-run"}

	ext, record := settingsFixture(t, workspaceRoot, bin, "-tags=from-the-run\n", "", base)
	var settingsRuns []fixtureproc.Run
	for _, run := range fixtureproc.Runs(t, record) {
		if slices.Equal(run.Args, []string{"env", "SETTING_A", "SETTING_B"}) {
			settingsRuns = append(settingsRuns, run)
		}
	}
	if len(settingsRuns) != 1 {
		t.Fatalf("the settings command ran %d times, want once", len(settingsRuns))
	}
	run := settingsRuns[0]
	want := ApplyRuntimeToolchains(base, ext, []string{"compiler"})
	for _, name := range []string{"SETTING_A", "COMPILER_ROOT", "PATH"} {
		got, _ := run.LookupEnv(name)
		wantValue := ""
		for _, entry := range want {
			if key, value, ok := strings.Cut(entry, "="); ok && key == name {
				wantValue = value
			}
		}
		if got != wantValue {
			t.Errorf("settings ran with %s=%q, want the job's %q", name, got, wantValue)
		}
	}
	if run.Dir == "" || strings.HasPrefix(run.Dir, workspaceRoot) {
		t.Errorf("settings ran in %q, want an empty directory of their own", run.Dir)
	} else if _, err := os.Stat(run.Dir); !os.IsNotExist(err) {
		t.Errorf("the settings directory %q outlived the run: %v", run.Dir, err)
	}
	spectest.Proves(t, "cli/runtime-toolchain-pinning", "settings-key-results", "the-settings-run-with-the-job-environment")
}

func TestRuntimeToolchainSettingsFailureKeysItsFailure(t *testing.T) {
	workspaceRoot := t.TempDir()
	writeRuntimeToolchainLock(t, workspaceRoot, "compiler", "1.2.3", "integrity-a")
	answered := settingsIn(t, workspaceRoot, "-tags=a\n", "")
	failed := settingsIn(t, workspaceRoot, "", "parsing SETTING_A: non-flag \"x\"")
	other := settingsIn(t, workspaceRoot, "", "parsing SETTING_A: non-flag \"y\"")

	if !failed.RuntimeToolchains["compiler"].Available || failed.RuntimeToolchains["compiler"].Settings == "" {
		t.Fatalf("a failed settings command left resolution %+v, want an available toolchain keyed on the failure", failed.RuntimeToolchains["compiler"])
	}
	if settingsKey(failed) == settingsKey(answered) || settingsKey(failed) == settingsKey(other) {
		t.Fatal("a failed settings command shares its key with an answer or another failure")
	}
	if again := settingsIn(t, workspaceRoot, "", "parsing SETTING_A: non-flag \"x\""); settingsKey(again) != settingsKey(failed) {
		t.Fatal("the same refusal moved the task key: it describes the same configuration")
	}
	spectest.Proves(t, "cli/runtime-toolchain-pinning", "settings-key-results", "a-failed-settings-command-keys-its-failure")
}

func TestRuntimeToolchainWithoutSettingsKeepsItsKey(t *testing.T) {
	workspaceRoot := t.TempDir()
	writeRuntimeToolchainLock(t, workspaceRoot, "compiler", "1.2.3", "integrity-a")
	bin := t.TempDir()
	writeRuntimeTool(t, filepath.Join(bin, "compiler"), "1.2.3")
	ext := runtimeToolchainExtension(runtimeToolchainFixture("compiler"))
	if err := resolveRuntimeToolchainsContext(context.Background(), workspaceRoot, ext, []string{"compiler"}, []string{"PATH=" + bin}); err != nil {
		t.Fatal(err)
	}
	if got := ext.RuntimeToolchains["compiler"].Settings; got != "" {
		t.Fatalf("a toolchain that declares no settings resolved settings %q", got)
	}
	if got := settingsKey(ext); strings.Contains(got, "runtime-settings") {
		t.Fatalf("task key %q names settings for a toolchain that declares none", got)
	}
}

// TestRefreshRuntimeToolchainSettingsAsksAgain stands for a run the machine
// worker answers from memory after the toolchain's configuration file
// changed: the refresh asks the settings again, so the held plan keys on the
// new answer, and a planned job's extension is refreshed too.
func TestRefreshRuntimeToolchainSettingsAsksAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture compiler is a shell script")
	}
	workspaceRoot := t.TempDir()
	writeRuntimeToolchainLock(t, workspaceRoot, "compiler", "1.2.3", "integrity-a")
	bin := t.TempDir()
	config := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(config, []byte("FLAGS=-tags=a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, filepath.Join(bin, "compiler"), "#!/bin/sh\nif [ \"$1\" = env ]; then cat \"$COMPILER_CONFIG\"; else echo 1.2.3; fi\n")
	requirement := runtimeToolchainFixture("compiler")
	requirement.Settings = &extensionproto.RuntimeToolchainSettings{Args: []string{"env", "FLAGS"}}
	ext := runtimeToolchainExtension(requirement)
	ext.Environment = machineCatalog("COMPILER_CONFIG")
	base := []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin" + string(os.PathListSeparator) + "/bin", "COMPILER_CONFIG=" + config}
	if err := resolveRuntimeToolchainsContext(context.Background(), workspaceRoot, ext, []string{"compiler"}, base); err != nil {
		t.Fatal(err)
	}
	before := settingsKey(ext)

	RefreshRuntimeToolchainSettings(context.Background(), workspaceRoot, nil, []*jobs.ScheduledJob{{Extension: ext}}, base)
	if settingsKey(ext) != before {
		t.Fatalf("a refresh under an unchanged configuration moved the key: %q, then %q", before, settingsKey(ext))
	}
	if err := os.WriteFile(config, []byte("FLAGS=-tags=b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	RefreshRuntimeToolchainSettings(context.Background(), workspaceRoot, []*model.ExtensionDescription{ext}, nil, base)
	if settingsKey(ext) == before {
		t.Fatal("a refresh after the configuration file changed kept the key of the earlier answer")
	}
	if identity := ext.RuntimeToolchains["compiler"].Identity; identity == "" || !ext.RuntimeToolchains["compiler"].Available {
		t.Fatalf("the refresh changed the resolution %+v", ext.RuntimeToolchains["compiler"])
	}
	spectest.Proves(t, "cli/runtime-toolchain-pinning", "settings-key-results", "a-task-cache-key-follows-the-settings-answer")
}

// TestASignalKilledSettingsCommandKeysItsRunApart pins that a command a signal
// killed gives no answer: two runs under the same configuration share no key.
func TestASignalKilledSettingsCommandKeysItsRunApart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture compiler is a shell script")
	}
	workspaceRoot := t.TempDir()
	writeRuntimeToolchainLock(t, workspaceRoot, "compiler", "1.2.3", "integrity-a")
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "compiler"), "#!/bin/sh\nif [ \"$1\" = env ]; then kill -9 $$; fi\necho 1.2.3\n")
	requirement := runtimeToolchainFixture("compiler")
	requirement.Settings = &extensionproto.RuntimeToolchainSettings{Args: []string{"env", "FLAGS"}}
	base := []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin" + string(os.PathListSeparator) + "/bin"}
	keys := map[string]bool{}
	for range 2 {
		ext := runtimeToolchainExtension(requirement)
		if err := resolveRuntimeToolchainsContext(context.Background(), workspaceRoot, ext, []string{"compiler"}, base); err != nil {
			t.Fatal(err)
		}
		keys[settingsKey(ext)] = true
	}
	if len(keys) != 2 {
		t.Fatal("two runs whose settings command a signal killed share a key")
	}
	spectest.Proves(t, "cli/runtime-toolchain-pinning", "settings-key-results", "a-failed-settings-command-keys-its-failure")
}
