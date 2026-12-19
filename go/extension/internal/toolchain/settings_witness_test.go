package toolchain

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

const (
	goEnvironmentFeature = "go/go-environment"
	witnessRequirement   = "the-settings-witness-names-what-go-env-reads"
)

// witnessSettingsArgs are the settings arguments of the shipped manifest.
var witnessSettingsArgs = []string{"env", "GOOS", "GOARCH", "CGO_ENABLED"}

// witnessCase is a fake go and the environment of one settings command.
type witnessCase struct {
	args []string
	// values are what the fake go prints for the variables the witness asks,
	// "" for one the case does not set, as go env -json prints a variable it
	// does not know. The fake leaves omit out of its object; exit fails it.
	values map[string]string
	omit   string
	exit   int
	goroot string
	env    []string
	// calls are the arguments of each go command the last run of the witness
	// started.
	calls [][]string
}

// newWitnessCase returns a case on the host platform whose GOROOT holds a
// go.env without CC, whose GOENV file is absolute and sets GOFLAGS but no CC,
// and whose environment sets no CC: go env looks up the default C compiler of
// the go binary, clang.
func newWitnessCase(t *testing.T) *witnessCase {
	t.Helper()
	dir := t.TempDir()
	goroot := filepath.Join(dir, "goroot")
	writeWitnessFile(t, filepath.Join(goroot, "go.env"), "# defaults\nGOPROXY=https://proxy.golang.org,direct\nGOTOOLCHAIN=auto\n")
	envFile := filepath.Join(dir, "config", "go", "env")
	writeWitnessFile(t, envFile, "GOFLAGS=-tags=x\n")
	env := os.Environ()
	for _, name := range []string{"GOENV", "CC", "GOOS", "GOARCH", "GOROOT", "GOTOOLCHAIN", "GOFLAGS", "GOFIPS140"} {
		env = removeEnv(env, name)
	}
	env = append(env, "GOTOOLCHAIN=local", "GOROOT="+goroot, "GOENV="+envFile)
	return &witnessCase{
		args: slices.Clone(witnessSettingsArgs),
		values: map[string]string{
			"GOOS": "linux", "GOARCH": "riscv64", "CGO_ENABLED": "0",
			"GOROOT": goroot, "GOENV": envFile, "GOFIPS140": "off", "GOFLAGS": "-tags=x",
			"GOHOSTOS": "linux", "GOHOSTARCH": "riscv64", "GOVERSION": "go1.26.9", "CC": "clang",
		},
		goroot: goroot,
		env:    env,
	}
}

func writeWitnessFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *witnessCase) setEnv(name, value string) { c.env = setEnvValue(c.env, name, value) }

// goEnvFile returns the path of the case's GOENV file.
func (c *witnessCase) goEnvFile() string { return envValue(c.env, "GOENV") }

// run writes the fake go, which answers the one go env -json of the witness
// alone, under the case's environment unchanged, asks the witness for the
// case's settings, and records in c.calls the go commands it started.
func (c *witnessCase) run(t *testing.T) wsproto.ToolchainSettingsWitnessResult {
	t.Helper()
	names := settingsWitnessNames(c.args)
	printed := map[string]string{}
	for _, name := range names {
		if name != c.omit {
			printed[name] = c.values[name]
		}
	}
	stdout, err := json.MarshalIndent(printed, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "calls.jsonl")
	program := writeFakeProgram(t, filepath.Join(t.TempDir(), goBinaryName()), fakeProgram{
		Record: record,
		Answers: []fakeAnswer{{
			Args: append(slices.Clone(settingsWitnessJSONArgs), names...), Exact: true,
			When: map[string]string{
				"CC": envValue(c.env, "CC"), "GOENV": envValue(c.env, "GOENV"), "GOROOT": envValue(c.env, "GOROOT"),
				"GOOS": envValue(c.env, "GOOS"), "GOARCH": envValue(c.env, "GOARCH"),
			},
			Stdout: string(stdout) + "\n", Exit: c.exit,
		}},
		Otherwise: fakeAnswer{Stderr: "unexpected question\n", Exit: 41},
	})
	result := witnessSettings(wsproto.ToolchainSettingsWitnessRequest{
		Version:    wsproto.ToolchainSettingsWitnessProtocolVersion,
		Toolchain:  SettingsWitnessToolchain,
		Executable: program,
		Args:       c.args,
	}, c.env, runSettingsWitnessGo)
	if err := wsproto.ValidateToolchainSettingsWitnessResult(result); err != nil {
		t.Fatalf("the witness answered %+v, which the protocol rejects: %v", result, err)
	}
	c.calls = fakeCalls(t, record)
	return result
}

// held runs the case and fails unless the witness started one go command,
// the go env -json of the case's arguments, and held answer under files and
// lookups.
func (c *witnessCase) held(t *testing.T, answer string, files, lookups []string) {
	t.Helper()
	result := c.run(t)
	requireOneGoEnv(t, c.calls, c.args)
	requireHeld(t, result, answer, files, lookups)
}

// requireOneGoEnv fails unless calls are exactly one go command: the go env
// -json the witness asks for args.
func requireOneGoEnv(t *testing.T, calls [][]string, args []string) {
	t.Helper()
	want := append(slices.Clone(settingsWitnessJSONArgs), settingsWitnessNames(args)...)
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Errorf("the witness started go %q, want exactly one go %q", calls, want)
	}
}

func requireHeld(t *testing.T, result wsproto.ToolchainSettingsWitnessResult, answer string, files, lookups []string) {
	t.Helper()
	if !result.Holdable {
		t.Fatalf("the answer is not holdable: %s", result.Reason)
	}
	if result.Answer != answer {
		t.Errorf("answer %q, want %q", result.Answer, answer)
	}
	if !slices.Equal(result.Files, files) {
		t.Errorf("files %q, want %q", result.Files, files)
	}
	if !slices.Equal(result.Lookups, lookups) {
		t.Errorf("lookups %q, want %q", result.Lookups, lookups)
	}
}

// realGo returns the go binary on PATH, as an absolute path, and its GOROOT,
// with an environment that holds no Go setting of the host but
// GOTOOLCHAIN=local and that GOROOT. It skips the test without a go binary.
func realGo(t *testing.T) (string, string, []string) {
	t.Helper()
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go binary unavailable: %v", err)
	}
	if goBinary, err = filepath.Abs(goBinary); err != nil {
		t.Fatal(err)
	}
	env := os.Environ()
	for _, name := range []string{"GOENV", "CC", "GOOS", "GOARCH", "GOFLAGS", "GOFIPS140", "GOTOOLCHAIN"} {
		env = removeEnv(env, name)
	}
	env = append(env, "GOTOOLCHAIN=local")
	goroot := goSettingsAnswer(t, goBinary, []string{"env", "GOROOT"}, env)
	return goBinary, goroot, setEnvValue(env, "GOROOT", goroot)
}

// witnessRealGo asks the witness about the go binary for args under env, and
// fails unless it started exactly one go command, the go env -json of args.
func witnessRealGo(t *testing.T, goBinary string, args, env []string) wsproto.ToolchainSettingsWitnessResult {
	t.Helper()
	var calls [][]string
	result := witnessSettings(wsproto.ToolchainSettingsWitnessRequest{
		Version: wsproto.ToolchainSettingsWitnessProtocolVersion, Toolchain: SettingsWitnessToolchain,
		Executable: goBinary, Args: args,
	}, env, func(executable string, goArgs, goEnv []string, dir string) ([]byte, error) {
		calls = append(calls, slices.Clone(goArgs))
		return runSettingsWitnessGo(executable, goArgs, goEnv, dir)
	})
	if err := wsproto.ValidateToolchainSettingsWitnessResult(result); err != nil {
		t.Fatalf("the witness answered %+v, which the protocol rejects: %v", result, err)
	}
	requireOneGoEnv(t, calls, args)
	return result
}

// The witness starts one go command, go env -json of the settings variables,
// its facts and CC, and builds the answer from it as go env prints it. It
// names the GOENV file and $GOROOT/go.env, present or not, and the C
// compilers go may look up: the default of the go binary when go env looks it
// up, on the host platform with no CC in the environment, and the CC of the
// environment and of the GOENV file, by their program.
func TestTheWitnessNamesTheEnvFilesAndTheCCompilers(t *testing.T) {
	t.Run("the default C compiler, which go env looks up", func(t *testing.T) {
		c := newWitnessCase(t)
		c.held(t, "linux\nriscv64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), []string{"clang"})
		// The one go command of the shipped settings.
		want := []string{
			"env", "-json", "-changed=false", "-u=false", "-w=false",
			"GOOS", "GOARCH", "CGO_ENABLED", "GOROOT", "GOENV", "GOFIPS140", "GOFLAGS", "GOHOSTOS", "GOHOSTARCH", "GOVERSION", "CC",
		}
		if len(c.calls) != 1 || !slices.Equal(c.calls[0], want) {
			t.Errorf("the witness started go %q, want go %q alone", c.calls, want)
		}
	})
	t.Run("a CC in the environment and in the GOENV file", func(t *testing.T) {
		c := newWitnessCase(t)
		fileCC := filepath.Join(t.TempDir(), "opt", "cc", "bin", "cc")
		writeWitnessFile(t, c.goEnvFile(), "GOFLAGS=-tags=x\nCC='"+fileCC+"' -m64\n")
		c.setEnv("CC", "ccache gcc")
		c.values["CC"] = "ccache gcc"
		c.held(t, "linux\nriscv64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), sortedStrings(fileCC, "ccache"))
	})
	t.Run("another target platform, with a CC in the GOENV file", func(t *testing.T) {
		c := newWitnessCase(t)
		writeWitnessFile(t, c.goEnvFile(), "GOOS=darwin\nCC=o64-clang\n")
		c.values["GOOS"], c.values["CC"] = "darwin", "o64-clang"
		c.held(t, "darwin\nriscv64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), []string{"o64-clang"})
	})
	t.Run("another target platform and no CC", func(t *testing.T) {
		c := newWitnessCase(t)
		c.setEnv("GOARCH", "amd64")
		c.values["GOARCH"], c.values["CC"] = "amd64", "gcc"
		c.held(t, "linux\namd64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), []string{})
	})
	t.Run("a GOENV file that sets CC to nothing", func(t *testing.T) {
		c := newWitnessCase(t)
		writeWitnessFile(t, c.goEnvFile(), "CC=\n")
		c.held(t, "linux\nriscv64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), []string{"clang"})
	})
	t.Run("the default GOENV file, which does not exist", func(t *testing.T) {
		c := newWitnessCase(t)
		missing := filepath.Join(t.TempDir(), "absent", "go", "env")
		c.env = removeEnv(c.env, "GOENV")
		c.values["GOENV"] = missing
		c.held(t, "linux\nriscv64\n0",
			sortedStrings(missing, filepath.Join(c.goroot, "go.env")), []string{"clang"})
	})
	t.Run("GOENV off", func(t *testing.T) {
		c := newWitnessCase(t)
		c.setEnv("GOENV", "off")
		c.values["GOENV"] = ""
		c.held(t, "linux\nriscv64\n0", []string{filepath.Join(c.goroot, "go.env")}, []string{"clang"})
	})
	t.Run("a go.env that does not exist", func(t *testing.T) {
		c := newWitnessCase(t)
		if err := os.Remove(filepath.Join(c.goroot, "go.env")); err != nil {
			t.Fatal(err)
		}
		c.held(t, "linux\nriscv64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), []string{"clang"})
	})
	t.Run("a GOENV file that names GOROOT", func(t *testing.T) {
		c := newWitnessCase(t)
		other := filepath.Join(t.TempDir(), "other-goroot")
		writeWitnessFile(t, filepath.Join(other, "go.env"), "GOTOOLCHAIN=auto\n")
		writeWitnessFile(t, c.goEnvFile(), "GOROOT="+other+"\n")
		c.held(t, "linux\nriscv64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(other, "go.env")), []string{"clang"})
	})
	t.Run("a default C compiler with arguments", func(t *testing.T) {
		c := newWitnessCase(t)
		c.values["CC"] = "gcc -m64"
		c.held(t, "linux\nriscv64\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), sortedStrings("gcc", "gcc -m64"))
	})
	t.Run("several variables, as go env prints them", func(t *testing.T) {
		c := newWitnessCase(t)
		// A variable asked twice prints twice, and an empty one an empty
		// line; the CLI trims the first and the last line ends. GOFIPS140
		// and GOOS are facts too: the call asks each once.
		c.args = []string{"env", "GOEXPERIMENT", "GOOS", "GOFLAGS", "GOOS", "GOFIPS140", "CGO_ENABLED", "GOAMD64"}
		c.values["GOFLAGS"] = "-tags=a,b -trimpath"
		c.held(t, "linux\n-tags=a,b -trimpath\nlinux\noff\n0",
			sortedStrings(c.goEnvFile(), filepath.Join(c.goroot, "go.env")), []string{"clang"})
		want := []string{
			"env", "-json", "-changed=false", "-u=false", "-w=false",
			"GOEXPERIMENT", "GOOS", "GOFLAGS", "GOFIPS140", "CGO_ENABLED", "GOAMD64", "GOROOT", "GOENV", "GOHOSTOS", "GOHOSTARCH", "GOARCH", "GOVERSION", "CC",
		}
		if len(c.calls) != 1 || !slices.Equal(c.calls[0], want) {
			t.Errorf("the witness started go %q, want go %q alone", c.calls, want)
		}
	})
	t.Run("the real go's default C compiler", func(t *testing.T) {
		goBinary, goroot, env := realGo(t)
		envFile := filepath.Join(t.TempDir(), "go", "env")
		writeWitnessFile(t, envFile, "GOFLAGS=-tags=putnami_witness\n")
		env = append(env, "GOENV="+envFile)
		args := shippedGoSettings(t)
		defaultCC := goSettingsAnswer(t, goBinary, []string{"env", "CC"}, setEnvValue(env, "GOENV", "off"))
		program, err := splitQuoted(defaultCC)
		if err != nil || len(program) == 0 {
			t.Fatalf("the real go's default C compiler %q does not split: %v", defaultCC, err)
		}
		requireHeld(t, witnessRealGo(t, goBinary, args, env), goSettingsAnswer(t, goBinary, args, env),
			sortedStrings(envFile, filepath.Join(goroot, "go.env")), sortedStrings(defaultCC, program[0]))
	})
	t.Run("the real go with a CC in the environment", func(t *testing.T) {
		goBinary, goroot, env := realGo(t)
		envFile := filepath.Join(t.TempDir(), "go", "env")
		writeWitnessFile(t, envFile, "GOFLAGS=-tags=putnami_witness\n")
		env = append(env, "GOENV="+envFile, "CC=putnami-witness-cc --flag")
		args := shippedGoSettings(t)
		requireHeld(t, witnessRealGo(t, goBinary, args, env), goSettingsAnswer(t, goBinary, args, env),
			sortedStrings(envFile, filepath.Join(goroot, "go.env")), []string{"putnami-witness-cc"})
	})
	t.Run("the real go prints several variables as go env does", func(t *testing.T) {
		goBinary, goroot, env := realGo(t)
		env = append(env, "GOENV=off", "GOFLAGS=-tags=a,b -trimpath")
		args := []string{"env", "GOEXPERIMENT", "GOOS", "GOFLAGS", "GOOS", "GOFIPS140", "CGO_ENABLED", "GO386", "GOARM64", "GOAMD64"}
		result := witnessRealGo(t, goBinary, args, env)
		if !result.Holdable {
			t.Fatalf("the answer is not holdable: %s", result.Reason)
		}
		if want := goSettingsAnswer(t, goBinary, args, env); result.Answer != want {
			t.Errorf("answer %q, want what go env prints, %q", result.Answer, want)
		}
		if want := []string{filepath.Join(goroot, "go.env")}; !slices.Equal(result.Files, want) {
			t.Errorf("files %q, want %q", result.Files, want)
		}
	})
	spectest.Proves(t, goEnvironmentFeature, witnessRequirement, "the-witness-names-the-env-files-and-the-c-compilers")
}

// The shipped manifest declares the witness on the toolchain it witnesses,
// and its settings arguments are ones the witness can hold.
func TestTheShippedSettingsAreWitnessed(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}
	m, diags := proto.ParseManifest(data)
	if m == nil || diag.HasErrors(diags) {
		t.Fatalf("parse extension manifest: %v", diags)
	}
	compiler, declared := m.Runtime.Toolchains[SettingsWitnessToolchain]
	if !declared || compiler.Settings == nil || !compiler.Settings.Witness {
		t.Fatalf("toolchain %s declares no settings witness: every run starts go env", SettingsWitnessToolchain)
	}
	if reason := settingsWitnessArgsReason(compiler.Settings.Args); reason != "" {
		t.Fatalf("the shipped settings cannot be witnessed: %s", reason)
	}
	spectest.Proves(t, goEnvironmentFeature, witnessRequirement, "the-witness-names-the-env-files-and-the-c-compilers")
}

// An answer whose inputs the witness cannot name is not holdable, and says
// why. A refusal that needs no go answer starts no go command; any other
// starts the one go env -json of the witness.
func TestAnAnswerTheWitnessCannotExpressIsNotHoldable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, c *witnessCase)
		reason string
		calls  int
	}{
		{"go.env sets CC", func(t *testing.T, c *witnessCase) {
			writeWitnessFile(t, filepath.Join(c.goroot, "go.env"), "GOTOOLCHAIN=auto\nCC=clang-18\n")
		}, "sets CC", 1},
		{"a go release whose inputs were not read", func(t *testing.T, c *witnessCase) {
			c.values["GOVERSION"] = "go1.28.0"
		}, "the witness names the inputs of go1.26, go1.27 only", 1},
		{"a development go", func(t *testing.T, c *witnessCase) {
			c.values["GOVERSION"] = "devel go1.27-abc"
		}, "the witness names the inputs", 1},
		{"a release that only shares a prefix", func(t *testing.T, c *witnessCase) {
			c.values["GOVERSION"] = "go1.260"
		}, "the witness names the inputs", 1},
		{"a relative GOENV", func(t *testing.T, c *witnessCase) {
			c.setEnv("GOENV", filepath.Join("config", "go", "env"))
			c.values["GOENV"] = filepath.Join("config", "go", "env")
		}, "is not an absolute path", 1},
		{"no user configuration directory", func(t *testing.T, c *witnessCase) {
			c.env = removeEnv(c.env, "GOENV")
			c.values["GOENV"] = ""
		}, "no GOENV file", 1},
		{"a GOENV the go command does not name", func(t *testing.T, c *witnessCase) {
			c.values["GOENV"] = filepath.Join(t.TempDir(), "elsewhere")
		}, "named the GOENV file", 1},
		{"a GOENV file that is a directory", func(t *testing.T, c *witnessCase) {
			dir := t.TempDir()
			c.setEnv("GOENV", dir)
			c.values["GOENV"] = dir
		}, "read the GOENV file", 1},
		{"a relative GOROOT in the GOENV file", func(t *testing.T, c *witnessCase) {
			writeWitnessFile(t, c.goEnvFile(), "GOROOT=goroot\n")
		}, "GOROOT \"goroot\" is not an absolute path", 1},
		{"a flag in the arguments", func(t *testing.T, c *witnessCase) {
			c.args = []string{"env", "-json", "GOOS"}
		}, "flag", 0},
		{"a variable that reads more", func(t *testing.T, c *witnessCase) {
			c.args = []string{"env", "GOOS", "GOMOD"}
		}, "GOMOD", 0},
		{"the C compiler as a variable", func(t *testing.T, c *witnessCase) {
			c.args = []string{"env", "CC"}
		}, "CC", 0},
		{"no variable", func(t *testing.T, c *witnessCase) {
			c.args = []string{"env"}
		}, "not go env", 0},
		{"another command", func(t *testing.T, c *witnessCase) {
			c.args = []string{"version"}
		}, "not go env", 0},
		{"a non-zero exit", func(t *testing.T, c *witnessCase) {
			c.exit = 2
		}, "gave no answer", 1},
		{"a go command that leaves a variable out", func(t *testing.T, c *witnessCase) {
			c.omit = "GOROOT"
		}, "named no GOROOT", 1},
		{"a GOTOOLCHAIN other than local", func(t *testing.T, c *witnessCase) {
			c.setEnv("GOTOOLCHAIN", "auto")
		}, "GOTOOLCHAIN", 0},
		{"a GOFLAGS that sets a flag of go env", func(t *testing.T, c *witnessCase) {
			c.values["GOFLAGS"] = "-tags=x -json"
		}, "GOFLAGS", 1},
		{"a value go env -json may not print as go env does", func(t *testing.T, c *witnessCase) {
			c.values["GOFLAGS"] = "-tags=\uFFFD"
		}, "U+FFFD", 1},
		{"a FIPS 140 snapshot", func(t *testing.T, c *witnessCase) {
			c.values["GOFIPS140"] = "v1.0.0"
		}, "GOFIPS140", 1},
		{"an incomplete host platform", func(t *testing.T, c *witnessCase) {
			c.values["GOHOSTARCH"] = ""
		}, "host platform", 1},
		{"no default C compiler", func(t *testing.T, c *witnessCase) {
			c.values["CC"] = ""
		}, "default C compiler", 1},
		{"a relative default C compiler", func(t *testing.T, c *witnessCase) {
			c.values["CC"] = "./bin/cc -O2"
		}, "relative path", 1},
		{"a default C compiler that does not parse", func(t *testing.T, c *witnessCase) {
			c.values["CC"] = "'unterminated"
		}, "does not parse", 1},
		{"a CC of the GOENV file and none in the environment, on the host platform", func(t *testing.T, c *witnessCase) {
			writeWitnessFile(t, c.goEnvFile(), "CC=gcc-14\n")
			c.values["CC"] = "gcc-14"
		}, "the GOENV file sets CC", 1},
		{"a relative CC in the environment", func(t *testing.T, c *witnessCase) {
			c.setEnv("CC", "./bin/cc -O2")
			c.values["CC"] = "./bin/cc -O2"
		}, "relative path", 1},
		{"a CC of the GOENV file that does not parse", func(t *testing.T, c *witnessCase) {
			writeWitnessFile(t, c.goEnvFile(), "CC='unterminated\n")
			c.setEnv("CC", "gcc")
			c.values["CC"] = "gcc"
		}, "does not parse", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newWitnessCase(t)
			tc.change(t, c)
			result := c.run(t)
			if result.Holdable || !strings.Contains(result.Reason, tc.reason) {
				t.Fatalf("result %+v, want not holdable, the reason naming %q", result, tc.reason)
			}
			if len(result.Files) != 0 || len(result.Lookups) != 0 {
				t.Errorf("a refused answer names files %q and lookups %q", result.Files, result.Lookups)
			}
			if len(c.calls) != tc.calls {
				t.Errorf("the witness started go %q, want %d go command", c.calls, tc.calls)
			}
		})
	}
	t.Run("another toolchain", func(t *testing.T) {
		c := newWitnessCase(t)
		result := witnessSettings(wsproto.ToolchainSettingsWitnessRequest{
			Version: wsproto.ToolchainSettingsWitnessProtocolVersion, Toolchain: "lintTool",
			Executable: filepath.Join(t.TempDir(), "go"), Args: c.args,
		}, c.env, func(string, []string, []string, string) ([]byte, error) {
			t.Fatal("the witness ran a program for a toolchain it does not witness")
			return nil, nil
		})
		if result.Holdable || result.Reason == "" {
			t.Fatalf("result %+v, want not holdable with a reason", result)
		}
	})
	spectest.Proves(t, goEnvironmentFeature, witnessRequirement, "an-answer-the-witness-cannot-express-is-not-holdable")
}

// GOFLAGS sets a flag on go env as SetFromGOFLAGS of cmd/go/internal/base
// does: the name before "=", one dash of "--" dropped, then without its
// first byte. A -changed, -json, -u or -w there, or a GOFLAGS that does not
// parse, is a reason not to hold the answer.
func TestSettingsWitnessGoFlagsReasonFollowsGo(t *testing.T) {
	for _, tc := range []struct {
		goflags string
		refused bool
	}{
		{"", false},
		{"-tags=x -trimpath", false},
		{"-mod=mod -modcacherw", false},
		{"-x -n", false},
		{"-jsonx", false},
		{"---json", false},
		{"=json", false},
		{"-json", true},
		{"--changed", true},
		{"-u=false", true},
		{"-tags=x -w=1", true},
		{"'-json'", true},
		{"xjson", true},
		{"'-json", true},
	} {
		if reason := settingsWitnessGoFlagsReason(tc.goflags); (reason != "") != tc.refused {
			t.Errorf("GOFLAGS %q: reason %q, want refused %v", tc.goflags, reason, tc.refused)
		}
	}
}

// splitQuoted splits as cmd/internal/quoted.Split does.
func TestSplitQuotedSplitsAsGoDoes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
		err  bool
	}{
		{"", nil, false},
		{"  ", nil, false},
		{"gcc", []string{"gcc"}, false},
		{" ccache\tgcc -m64 ", []string{"ccache", "gcc", "-m64"}, false},
		{`"/opt/my cc/bin/cc" -O2`, []string{"/opt/my cc/bin/cc", "-O2"}, false},
		{`'a"b' c`, []string{`a"b`, "c"}, false},
		{`x"y z"`, []string{`x"y`, `z"`}, false},
		{`'open`, nil, true},
	} {
		got, err := splitQuoted(tc.in)
		if (err != nil) != tc.err || !slices.Equal(got, tc.want) {
			t.Errorf("splitQuoted(%q) = %q, %v; want %q, error %v", tc.in, got, err, tc.want, tc.err)
		}
	}
}

// readGoEnvFile reads a file as cmd/go/internal/cfg does.
func TestReadGoEnvFileReadsAsGoDoes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env")
	writeWitnessFile(t, path, "# comment\n\nCC=gcc\nlower=x\nNOEQUALS\nCC=clang -m64\nGOROOT=\nCRLF=v\r\nLAST=no newline")
	got, err := readGoEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"CC": "clang -m64", "GOROOT": "", "CRLF": "v\r", "LAST": "no newline"}
	if len(got) != len(want) {
		t.Fatalf("read %q, want %q", got, want)
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
	if values, err := readGoEnvFile(filepath.Join(t.TempDir(), "absent")); err != nil || len(values) != 0 {
		t.Errorf("a missing file reads %q, %v; want nothing", values, err)
	}
}

func sortedStrings(values ...string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}
