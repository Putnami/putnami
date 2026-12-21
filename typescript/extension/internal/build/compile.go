package build

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// compileScript is bun-compile.ts: the compile of one executable, `bun build
// --compile` with the reactValues plugin, which serves ES modules the values
// of the React packages' CommonJS exports in place of Bun's getters. It is a
// byte-identical copy of src/build/bun-compile.ts of @putnami/application,
// which putnami-build runs; its header says what it writes.
//
//go:embed bun-compile.ts
var compileScript []byte

// compileScriptName is the file name of compileScript in the compile's
// working directory.
const compileScriptName = "bun-compile.ts"

// execRunFunc is the function used to run subprocesses. It defaults to exec.Run
// but can be replaced in tests for isolation.
var execRunFunc = exec.Run

// DefaultBunTargets are the cross-compilation targets for bun build --compile.
//
// They are the DISTRIBUTION matrix, which `--compile-target all` asks for, not a
// default every compile owes: an unbound compile builds the host's target, and a
// compile bound to a package channel resolves the one target that channel
// consumes (see ResolveCompileTargets). Windows support is suspended, so the
// matrix holds no Windows target; `--compile-target bun-windows-x64` still names
// one.
var DefaultBunTargets = []string{
	"bun-linux-x64",
	"bun-linux-arm64",
	"bun-darwin-x64",
	"bun-darwin-arm64",
}

// AllCompileTargets is the `--compile-target` value that names the
// distribution matrix, DefaultBunTargets.
const AllCompileTargets = "all"

// DefaultDockerPlatform is the image platform assumed when none is named. It
// mirrors the `platform` flag default of the `package` command.
const DefaultDockerPlatform = "linux/amd64"

// CompileTarget maps a source file to an output path.
type CompileTarget struct {
	Source string
	Target string
}

// CompileTargetRequest carries the plan-time inputs that decide which bun
// targets a compile produces.
//
// Every field is a resolved job parameter the task declares as a cache-key
// input (`from: "params"`), never something read from the project tree or the
// machine at execution time: a target set the key cannot see would let a
// four-target entry answer a one-target request.
type CompileTargetRequest struct {
	// CompileTarget is an explicit `--compile-target`. It names one target and
	// wins over everything else.
	CompileTarget string
	// Docker reports that this invocation packages an image — the `--docker`
	// flag, or a project's `options.package.docker`. The `package` pipeline
	// schedules its compile step ONLY for the docker channel, so under that
	// intent the used target set is exactly the image's.
	Docker bool
	// DockerPlatform is the image platform (`--platform`), empty for the default.
	DockerPlatform string
	// HostOS and HostArch name the machine an unbound compile builds for, in
	// Go's spelling (runtime.GOOS, runtime.GOARCH). The task declares the
	// `hostPlatform` runtime input, so the key carries them too: an entry
	// compiled on darwin never answers a compile on linux.
	HostOS   string
	HostArch string
}

// ResolveCompileTargets resolves the bun target set from plan-time inputs.
//
// An image carries ONE executable, for one os/arch. Compiling four and copying
// one in was three whole bun compiles discarded per packaged service, so the
// docker intent binds the compile to the image's target — the same mapping
// findBinaryForPlatform uses to pick the binary back out, so the file the
// packager looks for is by construction the file the compile wrote.
//
// `build --compile` is bound to no channel: it builds the executable the
// machine runs, as `putnami-build` of @putnami/application does, so a local
// production build writes one file a start script names. `--compile-target
// all` asks for the four-target distribution matrix.
func ResolveCompileTargets(req CompileTargetRequest) ([]string, error) {
	if req.CompileTarget == AllCompileTargets {
		return append([]string(nil), DefaultBunTargets...), nil
	}
	if req.CompileTarget != "" {
		return []string{req.CompileTarget}, nil
	}
	if req.Docker {
		target, err := ImageCompileTarget(req.DockerPlatform)
		if err != nil {
			return nil, err
		}
		return []string{target}, nil
	}
	target, err := HostCompileTarget(req.HostOS, req.HostArch)
	if err != nil {
		return nil, err
	}
	return []string{target}, nil
}

// HostCompileTarget maps a Go platform ("linux", "amd64") to the bun compile
// target of an executable that machine runs ("bun-linux-x64"), the target
// hostCompileTarget of @putnami/application names for the same machine. A
// musl host, such as Alpine, needs the -musl target named explicitly.
func HostCompileTarget(goos, goarch string) (string, error) {
	if goos == "" || goarch == "" {
		return "", fmt.Errorf("the host platform is unknown (os %q, arch %q): name one with --compile-target", goos, goarch)
	}
	switch goarch {
	case "amd64", "arm64":
	default:
		return "", fmt.Errorf("bun compiles no executable for the host architecture %q: name a target with --compile-target, such as bun-linux-x64", goarch)
	}
	return "bun-" + goos + "-" + bunArch(goarch), nil
}

// ImageCompileTarget maps a Docker platform ("linux/amd64") to the bun compile
// target that produces the executable an image of that platform runs
// ("bun-linux-x64").
func ImageCompileTarget(dockerPlatform string) (string, error) {
	if dockerPlatform == "" {
		dockerPlatform = DefaultDockerPlatform
	}
	osName, arch, ok := strings.Cut(dockerPlatform, "/")
	if !ok || osName == "" || arch == "" {
		return "", fmt.Errorf(
			"invalid platform format %q: expected an \"os/arch\" pair (e.g. %s)", dockerPlatform, DefaultDockerPlatform)
	}
	return "bun-" + osName + "-" + bunArch(arch), nil
}

// bunArch translates a Docker architecture name to bun's spelling. Only the
// names differ; the architecture does not.
func bunArch(arch string) string {
	switch arch {
	case "amd64", "x86_64":
		return "x64"
	case "aarch64":
		return "arm64"
	default:
		return arch
	}
}

// TargetSuffix is the filename suffix a compiled target carries
// ("bun-linux-x64" → "-linux-x64", "bun-windows-x64" → "-windows-x64.exe":
// Windows starts only a program whose name ends in ".exe"). It is the single
// source of that spelling: the compile writes it and the docker packager
// searches for it.
func TargetSuffix(target string) string {
	suffix := strings.Replace(target, "bun-", "-", 1)
	if strings.HasPrefix(target, "bun-windows-") {
		return suffix + ".exe"
	}
	return suffix
}

// resolveCompileOutputFile computes the output file path for a compile target.
func resolveCompileOutputFile(outputPath, entrypoint, target string) string {
	outputFile := filepath.Join(outputPath, filepath.Base(entrypoint))
	outputFile = strings.TrimSuffix(outputFile, filepath.Ext(outputFile)) + TargetSuffix(target)
	return outputFile
}

// buildCompileArgs builds the bun args of a compile: script, a copy of
// compileScript, writes what `bun build --compile --env=disable` writes, with
// the reactValues plugin. A non-empty config names the bunfig.toml whose build
// keys the script applies, as bun build --config does. --env=disable keeps
// every process.env read, NODE_ENV included, a run-time read, as the transpile
// and the Node bundle do: without it Bun inlines the builder's NODE_ENV
// ("development" by default), so an executable an image runs with
// NODE_ENV=production would read the local config environment and serve
// development error pages. The JSX runtime is the one choice --env=disable
// leaves to the builder: see compileEnv. With bytecode, the executable carries
// the bundle's precompiled bytecode, so it starts without parsing the bundle.
// --no-install keeps the script from installing a package. With splitting, the
// project's compile-splitting option, the script splits the code (see
// compileScript).
func buildCompileArgs(script, config, entrypoint, outputFile, target string, bytecode, splitting bool) []string {
	args := []string{"--no-install", script, entrypoint, "--outfile", outputFile, "--target", target}
	if bytecode {
		args = append(args, "--bytecode")
	}
	if splitting {
		args = append(args, "--splitting")
	}
	if config != "" {
		args = append(args, "--config="+config)
	}
	return args
}

// compileEnv is the environment the compile runs with.
//
// A compile picks its JSX runtime from the builder's NODE_ENV, even with
// --env=disable: unless it is "production", every JSX element becomes a
// jsxDEV call from react/jsx-dev-runtime. That module resolves at run time,
// and under NODE_ENV=production, the environment an image runs with, it
// exports no jsxDEV, so the executable exits at its first JSX element. With
// NODE_ENV=production the compile emits jsx and jsxs from react/jsx-runtime,
// which every NODE_ENV provides; --env=disable still leaves process.env reads,
// NODE_ENV included, to run time.
func compileEnv() map[string]string {
	return map[string]string{"NODE_ENV": "production"}
}

// reproducibleBytecodeBun is the earliest Bun release measured to write
// --bytecode output that is byte-identical across compiles of the same inputs.
// An image content-addresses its executable, so its digest stays the same for
// an unchanged service only when the compile is byte-identical.
var reproducibleBytecodeBun = [3]int{1, 4, 5}

// bunCompilesReproducibleBytecode reports whether the bun at bunBin is
// reproducibleBytecodeBun or later, from what it prints for --version. Only a
// version it reads as earlier compiles without bytecode. A probe that fails,
// or prints a version this does not read, fails the compile, so one cache key
// always holds the executable of one Bun release.
func bunCompilesReproducibleBytecode(bunBin, workDir string) (bool, error) {
	version, err := readBunVersion(bunBin, workDir)
	if err != nil {
		return false, err
	}
	return slices.Compare(version[:], reproducibleBytecodeBun[:]) >= 0, nil
}

// readBunVersion returns the version the bun at bunBin prints for --version.
// A probe that fails, or prints a version parseBunVersion does not read, is an
// error.
func readBunVersion(bunBin, workDir string) ([3]int, error) {
	result, err := execRunFunc(bunBin, []string{"--version"}, exec.Dir(workDir), exec.Timeout(30*time.Second))
	if err != nil {
		return [3]int{}, fmt.Errorf("read the version of %s: %w", bunBin, err)
	}
	if result == nil || !result.Success {
		detail := ""
		if result != nil {
			detail = strings.TrimSpace(result.Stderr)
		}
		return [3]int{}, fmt.Errorf("read the version of %s: bun --version failed%s", bunBin, cond(detail != "", ": "+detail, ""))
	}
	version, ok := parseBunVersion(result.Stdout)
	if !ok {
		return [3]int{}, fmt.Errorf("read the version of %s: bun --version printed %q", bunBin, strings.TrimSpace(result.Stdout))
	}
	return version, nil
}

// parseBunVersion reads the major, minor and patch numbers of what bun prints
// for --version, such as "1.4.5". A pre-release or build suffix after the
// patch number is ignored.
func parseBunVersion(output string) ([3]int, bool) {
	var version [3]int
	parts := strings.SplitN(strings.TrimSpace(output), ".", 3)
	if len(parts) != 3 {
		return version, false
	}
	if end := strings.IndexFunc(parts[2], func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
		parts[2] = parts[2][:end]
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return version, false
		}
		version[i] = n
	}
	return version, true
}

// RunCompile compiles one executable per resolved target, with compileScript.
//
// The target set is a PARAMETER, never a decision made here: the caller
// resolves it from plan-time inputs (ResolveCompileTargets) so the set that
// produced a cache entry is the set its key was computed from.
//
// Bun runs from a directory of its own under outputPath, never from the
// project. The compile writes each executable to a temporary
// ".<hash>-<n>.bun-build" file in its working directory, and extracts each
// cross-compilation runtime to a ".<hash>-<n>.tmp" directory there. In the
// project, git lists them as untracked files while the compile runs, so a
// source binding computed at that moment covers files no commit holds. Under
// outputPath, the final rename stays on one filesystem.
//
// The working directory decides two inputs, and both stay bound to the
// project: the entrypoint resolves against projectPath, and the project's
// bunfig.toml, which bun reads only from its working directory, is passed
// with --config. The working directory holds compileScript too.
//
// splitting splits the executable's code, the project's compile-splitting
// option: it starts an executable whose startup Bun's bundle evaluates out of
// order, at the cost of byte-identical compiles when a module loaded through
// import() imports CSS. Off by default.
func RunCompile(bunBin, projectPath, outputPath string, entrypoint string, targets []string, splitting bool) ([]string, []string, error) {
	outputPath, err := filepath.Abs(outputPath)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve compile output %s: %w", outputPath, err)
	}
	if err := os.MkdirAll(outputPath, 0755); err != nil {
		return nil, nil, fmt.Errorf("create compile output %s: %w", outputPath, err)
	}
	workDir, err := os.MkdirTemp(outputPath, ".bun-compile-")
	if err != nil {
		return nil, nil, fmt.Errorf("create compile working directory: %w", err)
	}
	defer os.RemoveAll(workDir)

	entry := entrypoint
	if !filepath.IsAbs(entry) {
		entry = filepath.Join(projectPath, entry)
	}
	config := filepath.Join(projectPath, "bunfig.toml")
	if info, statErr := os.Stat(config); statErr != nil || info.IsDir() {
		config = ""
	}

	script := filepath.Join(workDir, compileScriptName)
	if err := os.WriteFile(script, compileScript, 0o600); err != nil {
		return nil, nil, fmt.Errorf("write the compile script: %w", err)
	}

	var files []string
	var errors []string
	bytecode, err := bunCompilesReproducibleBytecode(bunBin, workDir)
	if err != nil {
		return nil, nil, err
	}

	for _, target := range targets {
		outputFile := resolveCompileOutputFile(outputPath, entrypoint, target)

		args := buildCompileArgs(script, config, entry, outputFile, target, bytecode, splitting)

		result, err := execRunFunc(bunBin, args, exec.Dir(workDir), exec.Env(toolchain.BunEnv(compileEnv())), exec.Timeout(5*time.Minute))
		if err != nil {
			errors = append(errors, fmt.Sprintf("Compile failed for %s [%s]: %v", entrypoint, target, err))
			continue
		}

		if !result.Success {
			stderr := strings.TrimSpace(result.Stderr)
			errors = append(errors, fmt.Sprintf("Compile failed for %s [%s]%s", entrypoint, target,
				cond(stderr != "", ":\n"+stderr, "")))
			continue
		}

		files = append(files, outputFile)
	}

	return files, errors, nil
}

func cond(test bool, ifTrue, ifFalse string) string {
	if test {
		return ifTrue
	}
	return ifFalse
}
