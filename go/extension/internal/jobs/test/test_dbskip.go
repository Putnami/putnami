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
	"go.putnami.dev/sdk/extension/jsonl"
	"golang.org/x/mod/modfile"
)

// noTestDatabaseMarker starts the skip message of a suite whose test database
// did not answer. It is go.putnami.dev/database/testprovider.SkipMarker, held
// here as text because this extension does not depend on the framework; keep
// the two equal.
const noTestDatabaseMarker = "[putnami: no test database]"

// maxNamedSkippedSuites bounds how many suites one line names.
const maxNamedSkippedSuites = 10

// skippedSuite is one suite a `go test -json` transcript skipped because its
// test database did not answer.
type skippedSuite struct {
	Package string
	Test    string
}

// String names the suite as `package.Test`.
func (s skippedSuite) String() string { return s.Package + "." + s.Test }

// shortName names the suite within the module at modulePath: `Test` in the
// module's root package, `sub/pkg.Test` below it, and `package.Test` outside
// it or when the module path is unknown.
func (s skippedSuite) shortName(modulePath string) string {
	switch {
	case modulePath == "":
		return s.String()
	case s.Package == modulePath:
		return s.Test
	case strings.HasPrefix(s.Package, modulePath+"/"):
		return strings.TrimPrefix(s.Package, modulePath+"/") + "." + s.Test
	default:
		return s.String()
	}
}

// skippedWithoutTestDatabase returns the suites a `go test -json` transcript
// skipped because their test database did not answer, sorted by package then
// test, without duplicates.
func skippedWithoutTestDatabase(outputs ...string) []skippedSuite {
	seen := make(map[skippedSuite]bool)
	for _, output := range outputs {
		for line := range strings.SplitSeq(output, "\n") {
			if !strings.Contains(line, "no test database") {
				continue
			}
			var event parse.TestEvent
			if json.Unmarshal([]byte(line), &event) != nil || event.Action != "output" || event.Test == "" ||
				!strings.Contains(event.Output, noTestDatabaseMarker) {
				continue
			}
			seen[skippedSuite{Package: event.Package, Test: event.Test}] = true
		}
	}
	suites := make([]skippedSuite, 0, len(seen))
	for suite := range seen {
		suites = append(suites, suite)
	}
	slices.SortFunc(suites, func(a, b skippedSuite) int {
		if c := strings.Compare(a.Package, b.Package); c != 0 {
			return c
		}
		return strings.Compare(a.Test, b.Test)
	})
	return suites
}

// boundedNames joins the first maxNamedSkippedSuites names and counts the
// rest.
func boundedNames(names []string) string {
	if len(names) <= maxNamedSkippedSuites {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxNamedSkippedSuites], ", "), len(names)-maxNamedSkippedSuites)
}

// skippedSuitesLine is the warning that names the suites skipped without a
// test database, or "" when none was.
func skippedSuitesLine(suites []skippedSuite) string {
	if len(suites) == 0 {
		return ""
	}
	names := make([]string, len(suites))
	for i, suite := range suites {
		names[i] = suite.String()
	}
	return fmt.Sprintf("%d suite(s) skipped because their test database did not answer, so their SQL did not run: %s. "+
		"The result is not cached: the next run runs them again. "+
		"Start the database, or pass --require-test-db to fail them.", len(suites), boundedNames(names))
}

// skippedSuitesHostDependence is the host dependence of a result whose
// suites were skipped without a test database, naming them within the module
// at modulePath, or "" when none was. It closes the result's summary line and
// rides the result as its hostDependence, which keeps the CLI from caching a
// verdict a database that answers would change.
func skippedSuitesHostDependence(suites []skippedSuite, modulePath string) string {
	if len(suites) == 0 {
		return ""
	}
	names := make([]string, len(suites))
	for i, suite := range suites {
		names[i] = suite.shortName(modulePath)
	}
	return fmt.Sprintf("%d suite(s) skipped without a test database: %s", len(suites), boundedNames(names))
}

// skippedSuitesCode is the diagnostic code of the warning.
const skippedSuitesCode = "TEST_DATABASE_DID_NOT_ANSWER"

// skippedSuitesDiagnostic is the warning diagnostic that names the suites
// skipped without a test database, or nil when none was.
func skippedSuitesDiagnostic(suites []skippedSuite) *parse.ToolDiagnostic {
	line := skippedSuitesLine(suites)
	if line == "" {
		return nil
	}
	return &parse.ToolDiagnostic{Category: skippedSuitesCode, Severity: "warning", Description: line}
}

// reportSkippedWithoutTestDatabase reports the suites a solo transcript
// skipped without a test database: one warning diagnostic, and the result's
// host dependence, which it returns for the summary line. It returns "" when
// no suite was skipped.
func reportSkippedWithoutTestDatabase(emit *jsonl.Emitter, output, modulePath string) string {
	suites := skippedWithoutTestDatabase(output)
	if diagnostic := skippedSuitesDiagnostic(suites); diagnostic != nil {
		emit.DiagnosticWithCode(diagnostic.Severity, diagnostic.Description, "", 0, 0, diagnostic.Category)
	}
	reason := skippedSuitesHostDependence(suites, modulePath)
	emit.MarkHostDependent(reason)
	return reason
}

// testDatabaseModule is the module whose test provider skips a suite with
// noTestDatabaseMarker.
const testDatabaseModule = "go.putnami.dev/database"

// unreadSkipsHostDependence is the host dependence of a run whose transcript
// is plain text (`--test-json=false`), whose skips cannot be read: a run that
// may skip a suite without its test database (mayRunWithoutTestDatabase) is
// marked as if one was. "" otherwise.
func unreadSkipsHostDependence(env []string, projectPath string) string {
	if !mayRunWithoutTestDatabase(env, projectPath) {
		return ""
	}
	return "suites may have skipped without a test database, which --test-json=false does not name"
}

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

// reportUnreadSkips marks the result of a plain-text run with
// unreadSkipsHostDependence, which it returns for the summary line.
func reportUnreadSkips(emit *jsonl.Emitter, env []string, projectPath string) string {
	reason := unreadSkipsHostDependence(env, projectPath)
	emit.MarkHostDependent(reason)
	return reason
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
// noTestDatabaseMarker, as testprovider.ForTest decides: not on CI, and with
// no binding, one in the auto mode, or one in the skip mode that names a
// database. A binding that states no mode requires its database, one in the
// skip mode that names none skips without the marker, and one the provider
// cannot read fails the suite.
func skipsWithoutTestDatabase(env []string) bool {
	if strings.TrimSpace(envValue(env, "CI")) != "" {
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

// withHostDependence closes a summary line with the result's host
// dependence, the form the CLI gives a batched member's line.
func withHostDependence(summary, hostDependence string) string {
	switch {
	case hostDependence == "":
		return summary
	case summary == "":
		return hostDependence
	default:
		return summary + "; " + hostDependence
	}
}
