package toolchain

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	model "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
	"go.putnami.dev/tooling/cli/internal/store"
)

// racyMargin is Git's racy rule, the file index's Margin the engine passes.
const racyMargin = 2 * time.Second

// witnessFixture is a compiler whose settings command declares a witness and
// counts its runs, a configuration file the answer reads, and a program "cc"
// the toolchain looks up on PATH: a symbolic link in tools to ccA. PATH is
// the compiler's directory, then early, an empty directory, then tools.
type witnessFixture struct {
	t           *testing.T
	root        string
	record      string
	requirement extensionproto.RuntimeToolchain
	base        []string
	config      string
	absent      string
	early       string
	tools       string
	ccA, ccB    string
	answer      string
	margin      time.Duration
	asks        int
	witness     SettingsWitness
	askErr      error
}

// settingsWitnessCheck binds a test to a check of the requirement this file
// proves.
func settingsWitnessCheck(t *testing.T, check string) {
	t.Helper()
	spectest.Proves(t, "cli/runtime-toolchain-pinning", "a-settings-answer-is-held-under-its-witness", check)
}

// newWitnessFixture places the fixture, with every part older than the margin
// when the test runs it unless the test moves a part, and a witness that
// names the configuration file, the absent file and "cc", holdable, with the
// answer the command gives.
func newWitnessFixture(t *testing.T) *witnessFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a file has no identity on Windows: no settings answer is recorded there")
	}
	f := &witnessFixture{t: t, root: t.TempDir(), answer: "-tags=a linux"}
	writeRuntimeToolchainLock(t, f.root, "compiler", "1.2.3", "integrity-a")
	bin := t.TempDir()
	f.record = filepath.Join(t.TempDir(), "runs.jsonl")
	fixtureproc.Write(t, filepath.Join(bin, "compiler"), fixtureproc.Program{
		Record: f.record,
		Stdout: "1.2.3\n",
		On:     map[string]fixtureproc.Outcome{"env SETTING_A": {Stdout: f.answer + "\n"}},
	})
	f.requirement = runtimeToolchainFixture("compiler")
	f.requirement.Settings = &extensionproto.RuntimeToolchainSettings{Args: []string{"env", "SETTING_A"}, Witness: true}

	etc := filepath.Join(t.TempDir(), "etc")
	f.config = filepath.Join(etc, "env")
	f.absent = filepath.Join(etc, "missing")
	writeFile(t, f.config, "SETTING_A=-tags=a\n")
	f.early, f.tools = t.TempDir(), t.TempDir()
	f.ccA, f.ccB = filepath.Join(f.tools, "cc-a"), filepath.Join(f.tools, "cc-b")
	writeExecutable(t, f.ccA, "#!/bin/sh\n")
	writeExecutable(t, f.ccB, "#!/bin/sh\n")
	if err := os.Symlink(f.ccA, filepath.Join(f.tools, "cc")); err != nil {
		t.Fatal(err)
	}
	f.base = []string{
		"PATH=" + strings.Join([]string{bin, f.early, f.tools}, string(os.PathListSeparator)),
		"SETTING_A=-tags=a",
	}
	f.witness = SettingsWitness{
		Answer:   f.answer,
		Holdable: true,
		Files:    []string{f.config, f.absent},
		Lookups:  []string{"cc"},
	}
	f.margin = 10 * time.Millisecond
	f.settle()
	return f
}

// settle waits until every part placed so far is older than the margin.
func (f *witnessFixture) settle() {
	time.Sleep(f.margin + 50*time.Millisecond)
}

// ask is the witness the extension names: it checks the request and answers
// f.witness, or fails with f.askErr.
func (f *witnessFixture) ask(_ context.Context, ext *model.ExtensionDescription, env []string, request SettingsWitnessQuestion) (SettingsWitness, error) {
	f.asks++
	resolution := ext.RuntimeToolchains["compiler"]
	if request.Toolchain != "compiler" || request.Executable != resolution.Executable || !slices.Equal(request.Args, f.requirement.Settings.Args) {
		f.t.Errorf("witness request = %+v, want the compiler's settings command on %s", request, resolution.Executable)
	}
	if want := runtimeToolchainJobEnv(f.requirement, resolution, probeEnvironment(ext.Environment, f.base)); !slices.Equal(env, want) {
		f.t.Errorf("witness environment = %q, want the settings command's %q", env, want)
	}
	return f.witness, f.askErr
}

// run is one run: it resolves the compiler, then asks the witness of the
// settings commands that ran, and returns the extension and what it recorded.
func (f *witnessFixture) run() (*model.ExtensionDescription, int) {
	f.t.Helper()
	ext := runtimeToolchainExtension(f.requirement)
	ext.Environment = machineCatalog("SETTING_A")
	ctx := WithSettingsCalls(context.Background())
	if err := resolveRuntimeToolchainsContext(ctx, f.root, ext, []string{"compiler"}, f.base); err != nil {
		f.t.Fatal(err)
	}
	return ext, RecordRuntimeToolchainSettings(ctx, f.margin, f.ask)
}

// settingsRuns is how many times the settings command ran.
func (f *witnessFixture) settingsRuns() int {
	f.t.Helper()
	count := 0
	for _, run := range fixtureproc.Runs(f.t, f.record) {
		if slices.Equal(run.Args, f.requirement.Settings.Args) {
			count++
		}
	}
	return count
}

// cold runs once and requires the settings command ran and its answer was
// recorded.
func (f *witnessFixture) cold() *model.ExtensionDescription {
	f.t.Helper()
	ext, recorded := f.run()
	if runs := f.settingsRuns(); runs != 1 || recorded != 1 {
		f.t.Fatalf("cold run: settings ran %d times and %d answers were recorded, want 1 and 1", runs, recorded)
	}
	return ext
}

// requireRuns requires the settings command ran want times in all.
func (f *witnessFixture) requireRuns(want int, what string) {
	f.t.Helper()
	if runs := f.settingsRuns(); runs != want {
		f.t.Fatalf("%s: the settings command ran %d times in all, want %d", what, runs, want)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsWitnessUnchangedRunRunsNoSettingsCommand(t *testing.T) {
	settingsWitnessCheck(t, "an-unchanged-run-after-a-cold-run-runs-no-settings-command")
	f := newWitnessFixture(t)
	cold := f.cold()

	warm, recorded := f.run()
	f.requireRuns(1, "a run after the cold run")
	if recorded != 0 || f.asks != 1 {
		t.Fatalf("the warm run recorded %d answers after %d witness calls in all, want 0 and 1", recorded, f.asks)
	}
	if settingsKey(warm) != settingsKey(cold) {
		t.Fatalf("the recorded answer keys %q, the command's answer %q", settingsKey(warm), settingsKey(cold))
	}

	// A run the machine worker answers from memory refreshes the settings
	// under the same record.
	RefreshRuntimeToolchainSettings(WithSettingsCalls(context.Background()), f.root, []*model.ExtensionDescription{warm}, []*jobs.ScheduledJob{{Extension: warm}}, f.base)
	f.requireRuns(1, "a held run after the cold run")
	if settingsKey(warm) != settingsKey(cold) {
		t.Fatalf("the held run keys %q, the cold run %q", settingsKey(warm), settingsKey(cold))
	}

	// The record answers this command alone: another environment runs it.
	f.base = []string{f.base[0], "SETTING_A=-tags=b"}
	f.run()
	f.requireRuns(2, "a run under another environment")
}

func TestSettingsWitnessMovedFileRunsTheCommandAgain(t *testing.T) {
	settingsWitnessCheck(t, "a-moved-witnessed-file-runs-the-settings-command-again")
	for name, move := range map[string]func(f *witnessFixture){
		"edited":  func(f *witnessFixture) { writeFile(f.t, f.config, "SETTING_A=-tags=a\n") },
		"removed": func(f *witnessFixture) { mustRemove(f.t, f.config) },
		"created": func(f *witnessFixture) { writeFile(f.t, f.absent, "") },
		"chmod":   func(f *witnessFixture) { mustChmod(f.t, f.config, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newWitnessFixture(t)
			f.cold()
			move(f)
			f.run()
			f.requireRuns(2, "a run after the witnessed file moved")
		})
	}
}

func TestSettingsWitnessMovedProgramRunsTheCommandAgain(t *testing.T) {
	settingsWitnessCheck(t, "a-moved-looked-up-program-runs-the-settings-command-again")
	for name, move := range map[string]func(f *witnessFixture){
		"removed": func(f *witnessFixture) { mustRemove(f.t, filepath.Join(f.tools, "cc")) },
		"added earlier on PATH": func(f *witnessFixture) {
			writeExecutable(f.t, filepath.Join(f.early, "cc"), "#!/bin/sh\n")
		},
		"symbolic link retargeted": func(f *witnessFixture) {
			link := filepath.Join(f.tools, "cc")
			mustRemove(f.t, link)
			if err := os.Symlink(f.ccB, link); err != nil {
				f.t.Fatal(err)
			}
		},
		"target no longer executable": func(f *witnessFixture) { mustChmod(f.t, f.ccA, 0o644) },
		"target rewritten":            func(f *witnessFixture) { writeExecutable(f.t, f.ccA, "#!/bin/sh\necho 2\n") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newWitnessFixture(t)
			f.cold()
			move(f)
			f.run()
			f.requireRuns(2, "a run after the looked-up program moved")
		})
	}

	// A PATH entry relative to the command's empty directory resolves
	// nothing there and is skipped; one that climbs out of it is never held.
	t.Run("relative PATH entries", func(t *testing.T) {
		f := newWitnessFixture(t)
		f.base[0] = "PATH=relative/bin" + string(os.PathListSeparator) + strings.TrimPrefix(f.base[0], "PATH=")
		f.cold()
		f.run()
		f.requireRuns(1, "a run whose PATH holds a relative entry")

		f = newWitnessFixture(t)
		f.base[0] = "PATH=../bin" + string(os.PathListSeparator) + strings.TrimPrefix(f.base[0], "PATH=")
		if _, recorded := f.run(); recorded != 0 {
			t.Fatalf("a lookup on a PATH that climbs out of the command's directory recorded %d answers", recorded)
		}
		f.run()
		f.requireRuns(2, "a run whose PATH climbs out of the command's directory")
	})
}

func TestSettingsWitnessYoungPartIsNotRecorded(t *testing.T) {
	settingsWitnessCheck(t, "a-part-younger-than-the-margin-is-not-recorded")
	// Each case moves one part alone, a moment before the run.
	for name, c := range map[string]struct {
		prepare, move func(f *witnessFixture)
	}{
		"witnessed file": {move: func(f *witnessFixture) { writeFile(f.t, f.config, "SETTING_A=-tags=a\n") }},
		"directory of an absent file": {move: func(f *witnessFixture) {
			writeFile(f.t, filepath.Join(filepath.Dir(f.absent), "other"), "")
		}},
		"looked-up program": {move: func(f *witnessFixture) { mustChmod(f.t, f.ccA, 0o700) }},
		"directory on PATH": {move: func(f *witnessFixture) { writeFile(f.t, filepath.Join(f.early, "other"), "") }},
		"earlier candidate": {
			prepare: func(f *witnessFixture) { writeFile(f.t, filepath.Join(f.early, "cc"), "") },
			move:    func(f *witnessFixture) { mustChmod(f.t, filepath.Join(f.early, "cc"), 0o600) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWitnessFixture(t)
			if c.prepare != nil {
				c.prepare(f)
			}
			f.margin = 300 * time.Millisecond
			f.settle()
			c.move(f)
			if _, recorded := f.run(); recorded != 0 {
				t.Fatalf("an answer whose %s is younger than the margin was recorded", name)
			}
			f.run()
			f.requireRuns(2, "a run after an answer that was not recorded")

			// Once the part is older than the margin, the answer is held. The
			// second run may already have recorded it, when the part was older
			// than the margin by then; the run after settling records it
			// otherwise, and the next run starts no settings command.
			f.settle()
			f.run()
			held := f.settingsRuns()
			if held != 2 && held != 3 {
				t.Fatalf("the settings command ran %d times in all after the parts settled, want 2 or 3", held)
			}
			f.run()
			f.requireRuns(held, "a run after the parts settled")
		})
	}

	t.Run("the real margin", func(t *testing.T) {
		f := newWitnessFixture(t)
		f.margin = racyMargin
		writeFile(t, f.config, "SETTING_A=-tags=a\n")
		if _, recorded := f.run(); recorded != 0 {
			t.Fatal("an answer whose witnessed file is a moment old was recorded")
		}
	})
}

func TestSettingsWitnessUnholdableAnswerIsNotRecorded(t *testing.T) {
	settingsWitnessCheck(t, "an-unholdable-or-different-witness-answer-is-not-recorded")
	for name, c := range map[string]struct {
		witness func(f *witnessFixture)
		asked   int
	}{
		"not holdable": {witness: func(f *witnessFixture) {
			f.witness = SettingsWitness{Answer: f.answer}
		}, asked: 2},
		"another answer": {witness: func(f *witnessFixture) { f.witness.Answer = "-tags=b linux" }, asked: 2},
		"a failed call":  {witness: func(f *witnessFixture) { f.askErr = errors.New("exit status 2") }, asked: 2},
		"a symbolic link to nothing": {witness: func(f *witnessFixture) {
			dangling := filepath.Join(filepath.Dir(f.config), "dangling")
			if err := os.Symlink(filepath.Join(f.tools, "nothing"), dangling); err != nil {
				f.t.Fatal(err)
			}
			f.settle()
			f.witness.Files = append(f.witness.Files, dangling)
		}, asked: 2},
		"settings without a witness": {witness: func(f *witnessFixture) {
			f.requirement.Settings = &extensionproto.RuntimeToolchainSettings{Args: f.requirement.Settings.Args}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWitnessFixture(t)
			c.witness(f)
			if _, recorded := f.run(); recorded != 0 {
				t.Fatalf("recorded %d answers, want none", recorded)
			}
			f.run()
			f.requireRuns(2, "a run after an answer that was not recorded")
			if f.asks != c.asked {
				t.Fatalf("the witness was asked %d times, want %d", f.asks, c.asked)
			}
		})
	}

	t.Run("a script executable", func(t *testing.T) {
		requirement := runtimeToolchainFixture("compiler")
		requirement.Settings = &extensionproto.RuntimeToolchainSettings{Args: []string{"env"}, Witness: true}
		script := filepath.Join(t.TempDir(), "compiler")
		writeExecutable(t, script, "#!/bin/sh\necho linux\n")
		if witnessed := witnessedSettingsCommand(t.TempDir(), runtimeToolchainExtension(requirement), requirement, script, nil); witnessed != nil {
			t.Fatal("a script executable has a record: its interpreter is no part of the key")
		}
	})
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func mustChmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// TestALocalExtensionSettingsRecordFollowsItsRuntimeSources: a local
// extension's version does not follow its code, so its record key holds the
// digest of its runtime sources, and without that digest nothing is recorded.
func TestALocalExtensionSettingsRecordFollowsItsRuntimeSources(t *testing.T) {
	settingsWitnessCheck(t, "an-unholdable-or-different-witness-answer-is-not-recorded")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.StatFileIdentity(executable); !ok {
		t.Skip("no file identity on this platform")
	}
	saved := LocalRuntimeDigest
	t.Cleanup(func() { LocalRuntimeDigest = saved })
	ext := &model.ExtensionDescription{Name: "@acme/x", Version: "1.0.0", LocalSource: true}
	args, env := []string{"env", "A"}, []string{"PATH=/usr/bin"}

	LocalRuntimeDigest = nil
	if _, _, ok := settingsRecordKey(ext, executable, args, env); ok {
		t.Fatal("a local extension without a runtime digest has a record key")
	}
	digest := "a"
	LocalRuntimeDigest = func(*model.ExtensionDescription) (string, error) { return digest, nil }
	first, _, ok := settingsRecordKey(ext, executable, args, env)
	if !ok {
		t.Fatal("a local extension with a runtime digest has no record key")
	}
	digest = "b"
	second, _, _ := settingsRecordKey(ext, executable, args, env)
	if first == second {
		t.Fatal("the record key does not follow the runtime sources")
	}
	LocalRuntimeDigest = func(*model.ExtensionDescription) (string, error) { return "", errors.New("unreadable") }
	if _, _, ok := settingsRecordKey(ext, executable, args, env); ok {
		t.Fatal("an unreadable runtime digest gives a record key")
	}
}
