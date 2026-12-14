package test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.putnami.dev/go/extension/internal/parse"
	pdb "go.putnami.dev/protocol/database"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/sdk/extension/dbtestenv"
	"go.putnami.dev/sdk/extension/jsonl"
	"golang.org/x/mod/modfile"
)

// noTestDatabaseMarker starts the skip message of a suite whose test database
// did not answer. It is go.putnami.dev/database/testprovider.SkipMarker, held
// here as text because this extension does not depend on the framework; keep
// the two equal.
const noTestDatabaseMarker = "[putnami: no test database]"

// maxNamedSkippedSuites bounds how many suites the summary line names.
const maxNamedSkippedSuites = 10

// skippedWithoutTestDatabase returns the suites a `go test -json` transcript
// skipped because their test database did not answer, as `package.Test`,
// sorted and without duplicates.
func skippedWithoutTestDatabase(outputs ...string) []string {
	seen := make(map[string]bool)
	for _, output := range outputs {
		for line := range strings.SplitSeq(output, "\n") {
			if !strings.Contains(line, "no test database") {
				continue
			}
			var event struct {
				Action  string
				Package string
				Test    string
				Output  string
			}
			if json.Unmarshal([]byte(line), &event) != nil || event.Action != "output" || event.Test == "" ||
				!strings.Contains(event.Output, noTestDatabaseMarker) {
				continue
			}
			seen[event.Package+"."+event.Test] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// skippedSuitesLine is the one line that names the suites skipped without a
// test database, or "" when none was.
func skippedSuitesLine(names []string) string {
	if len(names) == 0 {
		return ""
	}
	shown := names
	more := ""
	if len(shown) > maxNamedSkippedSuites {
		shown = shown[:maxNamedSkippedSuites]
		more = fmt.Sprintf(" and %d more", len(names)-maxNamedSkippedSuites)
	}
	return fmt.Sprintf("%d suite(s) skipped because their test database did not answer, so their SQL did not run: %s%s. "+
		"Start the database, or pass --require-test-db to fail them.", len(names), strings.Join(shown, ", "), more)
}

// skippedSuitesCode is the diagnostic code of the summary line: the result
// depends on whether the test database answered, so the CLI does not cache it.
const skippedSuitesCode = extensionproto.UnavailableServiceDiagnosticCode

// emitSkippedWithoutTestDatabase reports once, as a warning diagnostic a
// plain run shows, the suites the transcripts skipped without a test database.
func emitSkippedWithoutTestDatabase(emit *jsonl.Emitter, outputs ...string) {
	if line := skippedSuitesLine(skippedWithoutTestDatabase(outputs...)); line != "" {
		emit.DiagnosticWithCode("warning", line, "", 0, 0, skippedSuitesCode)
	}
}

// skippedSuitesDiagnostic is the warning a batch member carries for the
// suites skipped without a test database, or nil when none was.
func skippedSuitesDiagnostic(names []string) *parse.ToolDiagnostic {
	line := skippedSuitesLine(names)
	if line == "" {
		return nil
	}
	return &parse.ToolDiagnostic{Category: skippedSuitesCode, Severity: "warning", Description: line}
}

// unreadSkipsLine is the warning of a plain-text run (`--test-json=false`),
// whose transcript names no skipped suite, when the run may have skipped one
// without its test database (mayRunWithoutTestDatabase); "" otherwise.
func unreadSkipsLine(env []string, projectPath string) string {
	if !mayRunWithoutTestDatabase(env, projectPath) {
		return ""
	}
	return "Suites may have skipped because their test database did not answer, which --test-json=false does not name. " +
		"Start the database, or pass --require-test-db to fail them."
}

// unreadSkipsDiagnostic is the batch member form of unreadSkipsLine, or nil.
func unreadSkipsDiagnostic(env []string, projectPath string) *parse.ToolDiagnostic {
	line := unreadSkipsLine(env, projectPath)
	if line == "" {
		return nil
	}
	return &parse.ToolDiagnostic{Category: skippedSuitesCode, Severity: "warning", Description: line}
}

// reportSkippedWithoutTestDatabase reports, as one warning diagnostic with
// the code service-unavailable, the suites a solo or race transcript skipped
// without a test database: named from a `go test -json` transcript, unnamed
// from a plain-text one that may have skipped one.
func reportSkippedWithoutTestDatabase(emit *jsonl.Emitter, output string, useJSON bool, env []string, projectPath string) {
	if useJSON {
		emitSkippedWithoutTestDatabase(emit, output)
		return
	}
	if line := unreadSkipsLine(env, projectPath); line != "" {
		emit.DiagnosticWithCode("warning", line, "", 0, 0, skippedSuitesCode)
	}
}

// attachSkippedWithoutTestDatabase reports on one batch member the suites its
// own output skipped without a test database, and those no member owns, as
// one warning with the code service-unavailable; a plain-text transcript
// names none, and the member carries the unnamed warning when it may have
// skipped one. The member is then not cached, as a solo run is not.
func attachSkippedWithoutTestDatabase(result *batchProjectResult, project *batchProject, output string, unowned []string, useJSON bool) {
	var diagnostic *parse.ToolDiagnostic
	if useJSON {
		names := skippedWithoutTestDatabase(output)
		names = append(names, unowned...)
		slices.Sort(names)
		diagnostic = skippedSuitesDiagnostic(slices.Compact(names))
	} else {
		diagnostic = unreadSkipsDiagnostic(project.env, project.fullPath)
	}
	if diagnostic == nil {
		return
	}
	result.Diagnostics = append(result.Diagnostics, *diagnostic)
	result.Summary.Warnings++
}

// unownedSkippedSuites returns the suites of the group's transcripts skipped
// without a test database that no member's own output names. They cannot be
// charged to one member, so every member of the group carries them.
func unownedSkippedSuites(transcripts []string, outputs map[string]string) []string {
	owned := make(map[string]bool)
	for _, output := range outputs {
		for _, name := range skippedWithoutTestDatabase(output) {
			owned[name] = true
		}
	}
	var unowned []string
	for _, name := range skippedWithoutTestDatabase(transcripts...) {
		if !owned[name] {
			unowned = append(unowned, name)
		}
	}
	return unowned
}

// testDatabaseModule is the module whose test provider skips a suite with
// noTestDatabaseMarker.
const testDatabaseModule = "go.putnami.dev/database"

// mayRunWithoutTestDatabase reports whether a `go test` of the module at
// projectPath, under env, may skip a suite because its test database did not
// answer: the module is or requires testDatabaseModule, and env has the test
// provider skip such a suite rather than fail it (skipsWithoutTestDatabase).
func mayRunWithoutTestDatabase(env []string, projectPath string) bool {
	if readModulePath(projectPath) != testDatabaseModule && !requiresModule(projectPath, testDatabaseModule) {
		return false
	}
	return skipsWithoutTestDatabase(env)
}

// goTestCount is the `-count` of a `go test` whose suites may be skipped
// without their test database: "1", unless the run states its own count. Go's
// test cache keys on the binding a suite reads, not on whether its database
// answered, so without it a run once the database answers would replay the
// skip instead of running the suite.
func goTestCount(count string, env []string, projectPath string) string {
	if count == "" && mayRunWithoutTestDatabase(env, projectPath) {
		return "1"
	}
	return count
}

// requiresModule reports whether the go.mod at moduleRoot requires module,
// directly or indirectly.
func requiresModule(moduleRoot, module string) bool {
	data, err := os.ReadFile(filepath.Join(moduleRoot, "go.mod"))
	if err != nil {
		return false
	}
	file, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return false
	}
	for _, require := range file.Require {
		if require.Mod.Path == module {
			return true
		}
	}
	return false
}

// skipsWithoutTestDatabase reports whether the test provider, under env,
// skips a suite whose database does not answer rather than failing it, with
// noTestDatabaseMarker, as testprovider.ForTest decides: the run's test
// database mode is not require (the mode `putnami test` sets on CI and under
// --require-test-db), and there is no binding, one in the auto mode, or one in
// the skip mode that names a database. A binding that states no mode requires
// its database, one in the skip mode that names none skips without the
// marker, and one the provider cannot read fails the suite.
func skipsWithoutTestDatabase(env []string) bool {
	if strings.TrimSpace(envValue(env, dbtestenv.EnvTestDBMode)) == string(pdb.TestModeRequire) {
		return false
	}
	raw := strings.TrimSpace(envValue(env, envDatabaseTestBindings))
	if raw == "" {
		return true
	}
	var binding struct {
		Mode      pdb.TestMode               `json:"mode"`
		Databases map[string]json.RawMessage `json:"databases"`
	}
	if json.Unmarshal([]byte(raw), &binding) != nil {
		return false
	}
	switch binding.Mode {
	case pdb.TestModeAuto:
		return true
	case pdb.TestModeSkip:
		return len(binding.Databases) > 0
	default:
		return false
	}
}

// envValue is the value env holds for key, the last one when it holds more.
func envValue(env []string, key string) string {
	prefix := key + "="
	value := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			value = strings.TrimPrefix(entry, prefix)
		}
	}
	return value
}
