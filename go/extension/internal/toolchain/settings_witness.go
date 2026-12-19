package toolchain

import (
	"bytes"
	"context"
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
	"time"
	"unicode/utf8"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/procstat"
)

// SettingsWitnessToolchain is the runtime toolchain of the manifest whose
// settings answer putnami-go witnesses: the go command.
const SettingsWitnessToolchain = "runtimeCompiler"

// settingsWitnessVariables are the variables whose `go env` value reads only
// the environment, the GOENV file, $GOROOT/go.env and the defaults built into
// the go binary, and, for CGO_ENABLED, the default C compiler on PATH. Checked
// against cmd/go/internal/cfg and cmd/go/internal/envcmd of Go 1.26:
//
//   - GOOS, GOARCH: cfg.Goos and cfg.Goarch, cfg.Getenv or the default of
//     go/build, which reads the environment or the built-in default.
//   - CGO_ENABLED: cfg.BuildContext.CgoEnabled, from cfg.Getenv, the built-in
//     default, the built-in table of cgo platforms and, on the host platform
//     with an empty CC in the environment, a PATH lookup of cfg.DefaultCC.
//   - GOFLAGS, GO111MODULE: cfg.Getenv.
//   - GOEXPERIMENT, GOFIPS140: cfg.Getenv or the built-in default.
//   - GOAMD64, GOARM, GOARM64, GO386, GOMIPS, GOMIPS64, GOPPC64, GORISCV64,
//     GOWASM: cfg.Getenv or the built-in default for the target
//     architecture, cfg.Getenv for any other.
//   - GO_EXTLINK_ENABLED: cfg.Getenv, with no default.
var settingsWitnessVariables = []string{
	"CGO_ENABLED", "GO111MODULE", "GO386", "GOAMD64", "GOARCH", "GOARM", "GOARM64",
	"GOEXPERIMENT", "GOFIPS140", "GOFLAGS", "GOMIPS", "GOMIPS64", "GOOS", "GOPPC64",
	"GORISCV64", "GOWASM", "GO_EXTLINK_ENABLED",
}

// settingsWitnessFacts are the values the witness asks the go binary beside
// the answer, as it resolves them: where GOROOT and the GOENV file are, the
// FIPS 140 module it selects, the GOFLAGS it applies to go env, its host
// platform and its target platform, whose match decides whether cgo looks up
// the default C compiler, and its release.
var settingsWitnessFacts = []string{"GOROOT", "GOENV", "GOFIPS140", "GOFLAGS", "GOHOSTOS", "GOHOSTARCH", "GOOS", "GOARCH", "GOVERSION"}

// settingsWitnessGoEnvFlags are the flags of go env that change what it
// prints: without them, go env of variables prints each value on its own line.
var settingsWitnessGoEnvFlags = []string{"changed", "json", "u", "w"}

// settingsWitnessGoReleases are the Go releases whose cmd/go/internal/cfg and
// cmd/go/internal/envcmd were read for the inputs above. A newer release may
// read an input the witness does not name, so its answer is not holdable until
// its sources are read and the release is added here.
var settingsWitnessGoReleases = []string{"go1.26", "go1.27"}

// settingsWitnessJSONArgs ask `go env` for the values of the variables that
// follow as one JSON object, whatever GOFLAGS sets: the command line overrides
// a -changed, -u or -w that GOFLAGS carries.
var settingsWitnessJSONArgs = []string{"env", "-json", "-changed=false", "-u=false", "-w=false"}

// settingsWitnessOutputLimit caps what the go command of the witness writes,
// as the CLI caps the settings answer.
const settingsWitnessOutputLimit = 64 << 10

// settingsWitnessTimeout bounds the go command of the witness. The CLI stops
// the whole answer after 15 s, so the one command stays below it.
const settingsWitnessTimeout = 4 * time.Second

// settingsWitnessRunner runs executable with args in dir under env and returns
// its standard output.
type settingsWitnessRunner func(executable string, args, env []string, dir string) ([]byte, error)

// settingsWitnessReadRelease reports whether version, the GOVERSION of a go
// command, is a release of settingsWitnessGoReleases: "go1.26" and "go1.26.9"
// are, "go1.260", "go1.28.0" and "devel go1.27-abc" are not.
func settingsWitnessReadRelease(version string) bool {
	for _, release := range settingsWitnessGoReleases {
		if version == release || strings.HasPrefix(version, release+".") {
			return true
		}
	}
	return false
}

// WitnessSettings answers the toolchain-settings-witness call of the CLI for
// request, under env, the environment the settings command ran with. It starts
// one go command, go env -json of the settings variables, settingsWitnessFacts
// and CC, builds the answer from it, and names the files and the PATH lookups
// that answer read: the GOENV file, $GOROOT/go.env and the C compilers. It
// marks the answer not holdable, with the reason, when it cannot name all that
// the answer read, so a stale answer is never held: arguments other than
// `env` and settingsWitnessVariables, a failed go command, a GOTOOLCHAIN other
// than local, a GOFLAGS that sets a flag of go env, a value go env -json may
// not print as go env does, a go release whose inputs were not read, a FIPS
// 140 snapshot, a GOENV that is not an absolute path, a $GOROOT/go.env that
// sets CC, a GOENV file that sets CC while the environment sets none on the
// host platform, or a CC that is a relative path or does not parse.
func WitnessSettings(request wsproto.ToolchainSettingsWitnessRequest, env []string) wsproto.ToolchainSettingsWitnessResult {
	return witnessSettings(request, env, runSettingsWitnessGo)
}

// settingsWitnessNames are the variables the one go env -json of the witness
// asks, each once, in this order: the variables the settings arguments args
// name after env, then settingsWitnessFacts, then CC.
func settingsWitnessNames(args []string) []string {
	var names []string
	for _, group := range [][]string{args[min(1, len(args)):], settingsWitnessFacts, {"CC"}} {
		for _, name := range group {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// settingsWitnessAnswer is the answer of go env with the variables names, as
// the CLI reads it, built from values, what go env -json printed for them:
// each value and a line end, in the order of names, a name asked twice
// printed twice, the whole trimmed as the CLI trims the settings answer.
// runEnv of cmd/go/internal/envcmd, Go 1.26 and 1.27: with variables and
// neither -json nor -changed, go env prints findEnv of each with
// fmt.Printf("%s\n"), unquoted, an empty line for a variable it does not
// know; with -json and -changed=false, it prints findEnv of each, of the same
// environment, as one JSON object.
func settingsWitnessAnswer(names []string, values map[string]string) string {
	var printed strings.Builder
	for _, name := range names {
		printed.WriteString(values[name])
		printed.WriteByte('\n')
	}
	return strings.TrimSpace(printed.String())
}

// settingsWitnessGoFlagsReason says why go env may not print the settings
// variables one value per line under goflags, the GOFLAGS the go command
// applies, or "" when it does. SetFromGOFLAGS of cmd/go/internal/base, Go 1.26
// and 1.27, sets on go env each field of GOFLAGS that names one of its flags:
// the name is what precedes "=", one dash of a leading "--" dropped, then
// without its first byte, whatever that byte is. The settings command takes a
// -changed, -json, -u or -w from GOFLAGS, true or false, but the witness's
// command line overrides it: such an input is not holdable, since the answer
// built from the witness's call may differ from the settings command's. A
// GOFLAGS that does not parse is not holdable either.
func settingsWitnessGoFlagsReason(goflags string) string {
	fields, err := splitQuoted(goflags)
	if err != nil {
		return fmt.Sprintf("GOFLAGS %q does not parse: %v", goflags, err)
	}
	for _, field := range fields {
		name, _, _ := strings.Cut(field, "=")
		if strings.HasPrefix(name, "--") {
			name = name[1:]
		}
		if name != "" && slices.Contains(settingsWitnessGoEnvFlags, name[1:]) {
			return fmt.Sprintf("GOFLAGS %q sets the flag -%s of go env, which changes what the settings command prints", goflags, name[1:])
		}
	}
	return ""
}

func witnessSettings(request wsproto.ToolchainSettingsWitnessRequest, env []string, run settingsWitnessRunner) wsproto.ToolchainSettingsWitnessResult {
	result := wsproto.ToolchainSettingsWitnessResult{Version: wsproto.ToolchainSettingsWitnessProtocolVersion}
	refuse := func(format string, args ...any) wsproto.ToolchainSettingsWitnessResult {
		result.Holdable = false
		result.Reason = fmt.Sprintf(format, args...)
		result.Files, result.Lookups = nil, nil
		return result
	}
	if request.Toolchain != SettingsWitnessToolchain {
		return refuse("putnami-go witnesses the settings of toolchain %s only, not %s", SettingsWitnessToolchain, request.Toolchain)
	}
	if reason := settingsWitnessArgsReason(request.Args); reason != "" {
		return refuse("%s", reason)
	}
	// GOTOOLCHAIN other than local lets the go command switch to another
	// toolchain by a go.mod or a go.work above its directory, which no file
	// of the witness names.
	if toolchain := envValue(env, "GOTOOLCHAIN"); toolchain != "local" {
		return refuse("GOTOOLCHAIN is %q, not local: the go command may switch to a toolchain a go.mod or a go.work selects", toolchain)
	}
	dir, err := os.MkdirTemp("", "putnami-go-settings-witness-")
	if err != nil {
		return refuse("create the directory of the settings command: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	// One go command, under the environment and in a directory of the
	// settings command, prints the settings variables, the facts and CC: one
	// go process, and the values of one resolution of the configuration.
	names := settingsWitnessNames(request.Args)
	values, err := goEnvJSON(run, request.Executable, env, dir, names)
	if err != nil {
		return refuse("the go command gave no answer: %v", err)
	}
	// encoding/json writes each byte that is not UTF-8 as U+FFFD, so a value
	// that holds one may not be the bytes go env prints or the path go reads:
	// such an input is not holdable.
	for _, name := range names {
		if strings.ContainsRune(values[name], utf8.RuneError) {
			return refuse("go env -json printed %s as %q: a byte that is not UTF-8 may stand behind U+FFFD", name, values[name])
		}
	}
	if reason := settingsWitnessGoFlagsReason(values["GOFLAGS"]); reason != "" {
		return refuse("%s", reason)
	}
	result.Answer = settingsWitnessAnswer(request.Args[1:], values)

	if !settingsWitnessReadRelease(values["GOVERSION"]) {
		return refuse("the go command is %q: the witness names the inputs of %s only", values["GOVERSION"], strings.Join(settingsWitnessGoReleases, ", "))
	}
	// A FIPS 140 snapshot is read from $GOROOT/lib/fips140 and unpacked in
	// the module cache by every go command, go env included.
	switch fips := values["GOFIPS140"]; fips {
	case "", "off", "latest":
	default:
		return refuse("GOFIPS140 is %q: the go command reads a FIPS 140 snapshot and the module cache", fips)
	}

	envFile, reason := settingsWitnessEnvFile(envValue(env, "GOENV"), values["GOENV"])
	if reason != "" {
		return refuse("%s", reason)
	}
	user := map[string]string{}
	if envFile != "" {
		if user, err = readGoEnvFile(envFile); err != nil {
			return refuse("read the GOENV file: %v", err)
		}
		result.Files = append(result.Files, envFile)
	}

	// The go command reads $GOROOT/go.env of the GOROOT the GOENV file names,
	// else of the GOROOT of the environment, else of its own installation.
	goroot := values["GOROOT"]
	if fromFile := user["GOROOT"]; fromFile != "" {
		goroot = fromFile
	}
	if !filepath.IsAbs(goroot) {
		return refuse("GOROOT %q is not an absolute path", goroot)
	}
	goroot = filepath.Clean(goroot)
	rootFile := filepath.Join(goroot, "go.env")
	root, err := readGoEnvFile(rootFile)
	if err != nil {
		return refuse("read $GOROOT/go.env: %v", err)
	}
	result.Files = append(result.Files, rootFile)
	if _, ok := root["CC"]; ok {
		return refuse("%s sets CC: the witness cannot ask the go binary for its default C compiler", rootFile)
	}

	defaultCC, reason := settingsWitnessDefaultCC(values, envValue(env, "CC"), user["CC"])
	if reason != "" {
		return refuse("%s", reason)
	}
	lookups, reason := settingsWitnessLookups(defaultCC, envValue(env, "CC"), user["CC"])
	if reason != "" {
		return refuse("%s", reason)
	}
	result.Lookups = lookups
	slices.Sort(result.Files)
	result.Files = slices.Compact(result.Files)
	result.Holdable = true
	return result
}

// settingsWitnessArgsReason says why the witness cannot hold the answer to
// args, or "" when args are `env` and variables it can witness.
func settingsWitnessArgsReason(args []string) string {
	if len(args) < 2 || args[0] != "env" {
		return fmt.Sprintf("the settings arguments %q are not go env and the variables it prints", args)
	}
	for _, name := range args[1:] {
		if strings.HasPrefix(name, "-") {
			return fmt.Sprintf("the settings arguments carry the flag %q", name)
		}
		if !slices.Contains(settingsWitnessVariables, name) {
			return fmt.Sprintf("go env %s reads more than the environment, the GOENV file and $GOROOT/go.env", name)
		}
	}
	return ""
}

// settingsWitnessEnvFile returns the GOENV file the go command read, or ""
// when it read none, from GOENV in the environment and the GOENV the go
// command named, with the reason it cannot be witnessed.
func settingsWitnessEnvFile(fromEnv, named string) (string, string) {
	switch {
	case fromEnv == "off":
		if named != "" {
			return "", fmt.Sprintf("GOENV is off, but the go command named the GOENV file %q", named)
		}
		return "", ""
	case fromEnv != "" && !filepath.IsAbs(fromEnv):
		return "", fmt.Sprintf("GOENV %q is not an absolute path", fromEnv)
	case fromEnv != "" && named != fromEnv:
		return "", fmt.Sprintf("GOENV is %q, but the go command named the GOENV file %q", fromEnv, named)
	case named == "":
		return "", "the go command found no GOENV file: it knows no user configuration directory"
	case !filepath.IsAbs(named):
		return "", fmt.Sprintf("the go command named the GOENV file %q, which is not an absolute path", named)
	}
	return named, ""
}

// settingsWitnessDefaultCC returns the default C compiler that go env looks
// up on PATH for CGO_ENABLED, or "" when it looks up none, from values, what
// the go env -json of the witness printed, envCC, the CC of the environment,
// and fileCC, the CC of the GOENV file; else the reason the input is not
// holdable. $GOROOT/go.env sets no CC: the witness refused it before.
//
// cmd/go/internal/cfg of Go 1.26 and 1.27 (defaultContext) looks up
// DefaultCC(GOOS, GOARCH), built into the go binary, only when the target
// platform is the host's and the environment sets no CC. go env prints as CC
// the CC of the environment, else of the GOENV file or $GOROOT/go.env, else
// DefaultCC(GOOS, GOARCH) (MkEnv of cmd/go/internal/envcmd). So, when go env
// looks up the default, the CC the witness's call printed is that default
// unless the GOENV file sets CC. A GOENV file that sets CC while the
// environment sets none, on the host platform, is not holdable: go env looks
// up a default that the one call of the witness does not print. With a CC in
// the environment, or another target platform, go env looks up no default.
func settingsWitnessDefaultCC(values map[string]string, envCC, fileCC string) (string, string) {
	hostOS, hostArch := values["GOHOSTOS"], values["GOHOSTARCH"]
	if hostOS == "" || hostArch == "" {
		return "", fmt.Sprintf("the go command named the host platform %q/%q, which is incomplete", hostOS, hostArch)
	}
	if envCC != "" || values["GOOS"] != hostOS || values["GOARCH"] != hostArch {
		return "", ""
	}
	if fileCC != "" {
		return "", fmt.Sprintf("the GOENV file sets CC %q and the environment none: the go command looks up its default C compiler, which one go env call cannot print beside that CC", fileCC)
	}
	if values["CC"] == "" {
		return "", "the go command named no default C compiler: CC is empty"
	}
	return values["CC"], ""
}

// settingsWitnessLookups returns the C compilers the go command may look up
// on PATH, sorted: the default C compiler as one name, as cfg looks it up for
// the cgo default, and the program of the default, of the CC of the
// environment and of the CC of the GOENV file, as a build splits each into
// quoted fields. An empty defaultCC, which go env does not look up, adds no
// name. A name with a path separator is kept when absolute; a relative one is
// a reason not to hold the answer.
func settingsWitnessLookups(defaultCC, envCC, fileCC string) ([]string, string) {
	names := []string{}
	add := func(what, name string) string {
		switch {
		case name == "":
			return ""
		case strings.ContainsRune(name, 0):
			return fmt.Sprintf("%s %q holds a NUL", what, name)
		case isPathName(name) && !filepath.IsAbs(name):
			return fmt.Sprintf("%s %q is a relative path", what, name)
		}
		names = append(names, name)
		return ""
	}
	if reason := add("the default C compiler", defaultCC); reason != "" {
		return nil, reason
	}
	for _, compiler := range []struct{ what, value string }{
		{"the default C compiler", defaultCC},
		{"the CC of the environment", envCC},
		{"the CC of the GOENV file", fileCC},
	} {
		fields, err := splitQuoted(compiler.value)
		if err != nil {
			return nil, fmt.Sprintf("%s %q does not parse: %v", compiler.what, compiler.value, err)
		}
		if len(fields) == 0 {
			continue
		}
		if reason := add(compiler.what, fields[0]); reason != "" {
			return nil, reason
		}
	}
	slices.Sort(names)
	return slices.Compact(names), ""
}

// isPathName reports whether the go command resolves name as a path rather
// than looking it up on PATH, as os/exec.LookPath does.
func isPathName(name string) bool {
	if runtime.GOOS == "windows" {
		return strings.ContainsAny(name, `:\/`)
	}
	return strings.Contains(name, "/")
}

// splitQuoted splits s into fields as cmd/internal/quoted.Split does: on
// spaces, tabs and line ends, with single or double quotes around a field and
// no unescaping inside them.
func splitQuoted(s string) ([]string, error) {
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
	var fields []string
	for len(s) > 0 {
		for len(s) > 0 && isSpace(s[0]) {
			s = s[1:]
		}
		if len(s) == 0 {
			break
		}
		if s[0] == '"' || s[0] == '\'' {
			quote := s[0]
			s = s[1:]
			i := strings.IndexByte(s, quote)
			if i < 0 {
				return nil, fmt.Errorf("unterminated %c string", quote)
			}
			fields = append(fields, s[:i])
			s = s[i+1:]
			continue
		}
		i := 0
		for i < len(s) && !isSpace(s[i]) {
			i++
		}
		fields = append(fields, s[:i])
		s = s[i:]
	}
	return fields, nil
}

// readGoEnvFile reads a Go environment file as cmd/go/internal/cfg does: one
// NAME=value per line, NAME starting with an upper-case letter, the last line
// of a name winning, every other line ignored. A missing file sets nothing;
// any other error is returned, since the go command would read nothing from a
// file the witness cannot keep watching.
func readGoEnvFile(path string) (map[string]string, error) {
	values := map[string]string{}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	for len(data) > 0 {
		line := data
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i], data[i+1:]
		} else {
			data = nil
		}
		i := bytes.IndexByte(line, '=')
		if i < 0 || line[0] < 'A' || 'Z' < line[0] {
			continue
		}
		values[string(line[:i])] = string(line[i+1:])
	}
	return values, nil
}

// goEnvJSON asks the go binary for names as one JSON object and returns their
// values. It fails unless the object names each of them.
func goEnvJSON(run settingsWitnessRunner, executable string, env []string, dir string, names []string) (map[string]string, error) {
	out, err := run(executable, append(slices.Clone(settingsWitnessJSONArgs), names...), env, dir)
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	if err := json.Unmarshal(out, &values); err != nil {
		return nil, fmt.Errorf("parse go env -json: %w", err)
	}
	for _, name := range names {
		if _, ok := values[name]; !ok {
			return nil, fmt.Errorf("go env -json named no %s", name)
		}
	}
	return values, nil
}

// runSettingsWitnessGo runs the go binary for the witness: with no input,
// under a deadline, with its output capped.
func runSettingsWitnessGo(executable string, args, env []string, dir string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), settingsWitnessTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = env
	cmd.Dir = dir
	stdout := &cappedBuffer{limit: settingsWitnessOutputLimit}
	stderr := &cappedBuffer{limit: settingsWitnessOutputLimit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 5 * time.Second
	if err := procstat.Run(cmd); err != nil {
		if detail := strings.TrimSpace(stderr.buf.String()); detail != "" {
			return nil, fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, detail)
		}
		return nil, fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	if stdout.over {
		return nil, fmt.Errorf("go %s wrote over %d bytes", strings.Join(args, " "), settingsWitnessOutputLimit)
	}
	return stdout.buf.Bytes(), nil
}

// cappedBuffer keeps the first limit bytes written to it and notes that more
// came.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); len(p) > room {
		b.over = true
		b.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}
