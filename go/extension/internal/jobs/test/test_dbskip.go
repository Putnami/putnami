package test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"go.putnami.dev/go/extension/internal/parse"
	"go.putnami.dev/sdk/extension/jsonl"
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
