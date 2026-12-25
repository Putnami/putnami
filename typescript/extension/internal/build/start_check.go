package build

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.putnami.dev/sdk/extension/exec"
)

// StartCheckVariable is the variable the start check sets on the compiled
// executable. The start guard of the bundled serve entry reads it: once the
// modules its start path imports have evaluated and the application's first
// start has proven its config definitions active, it exits with status 0,
// before the application prepares, migrates or listens. A page, a loader or
// an action module loaded through import() evaluates on its first request.
const StartCheckVariable = "PUTNAMI_START_CHECK"

// startCheckTimeout bounds one start check. An executable still running then
// has not crashed: a serve entry that waits before it starts an application.
const startCheckTimeout = 30 * time.Second

// startCheckOutputLines is how many of the executable's last output lines a
// failed start check reports.
const startCheckOutputLines = 40

// bundledServeEntry is the entry WriteBundledServe writes, relative to the
// project: the one entry whose executable carries the start guard.
const bundledServeEntry = ".gen/src/serve.bundled.ts"

// startCheckDocs is the published page on the start check and compileSplitting.
const startCheckDocs = "https://putnami.dev/docs/frameworks/typescript/extension/build-test-lint#the-start-check"

// outOfOrderEvaluation matches the errors of a module evaluated before what
// it imports, as Bun's bundle evaluates a package reached two ways.
var outOfOrderEvaluation = regexp.MustCompile(`is not a constructor|is not a function|before initialization|undefined is not an object`)

// StartsBundledServe reports whether entrypoint, as the compile resolved it
// against projectPath, is the bundled serve entry.
func StartsBundledServe(projectPath, entrypoint string) bool {
	entry := entrypoint
	if !filepath.IsAbs(entry) {
		entry = filepath.Join(projectPath, entry)
	}
	return filepath.Clean(entry) == filepath.Join(projectPath, filepath.FromSlash(bundledServeEntry))
}

// CheckCompiledStart starts the executable once, with StartCheckVariable set,
// from an empty working directory. It answers an error when the executable
// exits with a failure before its start guard runs: the error holds its last
// output lines, names compileSplitting when they read as a module evaluated
// out of order, and names compileStartCheck to skip the check. It answers a
// warning, and no error, when the executable does not start at all, such as
// one this machine's C library cannot run, or still runs after
// startCheckTimeout.
func CheckCompiledStart(executable string) (warning string, err error) {
	workDir, err := os.MkdirTemp("", "putnami-start-check-")
	if err != nil {
		return "", fmt.Errorf("create the start check directory: %w", err)
	}
	defer os.RemoveAll(workDir)

	name := filepath.Base(executable)
	ctx, cancel := context.WithTimeout(context.Background(), startCheckTimeout)
	defer cancel()
	result, runErr := execRunFunc(executable, nil,
		exec.Dir(workDir),
		exec.Env(map[string]string{StartCheckVariable: "1"}),
		exec.WithContext(ctx))
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("the start check of %s passed on its %s timeout: the executable did not reach its start guard, "+
			"so no Application of @putnami/application started", name, startCheckTimeout), nil
	}
	if runErr != nil {
		return fmt.Sprintf("the start check of %s was skipped: this machine cannot run it (%v)", name, runErr), nil
	}
	if result.Success {
		return "", nil
	}
	output := result.Stdout + result.Stderr
	cause := "A module the start path imports may read a variable the build does not set: read it when a request runs. "
	if outOfOrderEvaluation.MatchString(output) {
		cause = "If `putnami serve` runs the same code, the bundle of a Bun older than 1.5.0 may evaluate a package before it is initialized: " +
			"one module imports it through a subpath, such as zod/v4, and a module loaded through import() through its root. " +
			"Set compileSplitting in the project's putnami.json, or load that package with import() on first use. "
	}
	return "", fmt.Errorf("the compiled executable %s exited with status %d at start, before its application started:\n%s\n"+
		"%sSet compileStartCheck to false to skip this check; see %s",
		name, result.ExitCode, lastLines(output, startCheckOutputLines), cause, startCheckDocs)
}

// lastLines is the last n lines of text, without its trailing newlines, indented.
func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return "  " + strings.Join(lines, "\n  ")
}
