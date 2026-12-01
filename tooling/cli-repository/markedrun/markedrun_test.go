package markedrun

import (
	"encoding/json"
	"strings"
	"testing"
)

// A failed marked test reports the lines of its failed subtests first, so the
// first lines a report keeps name the subtest that failed and its error, ahead
// of the logs of the subtests that passed or skipped before it. The stream is
// what go test -json prints for such a test.
func TestAFailedMarkedTestReportsItsFailedSubtestsFirst(t *testing.T) {
	const pkg = "go.putnami.dev/tooling/cli/internal/counts"
	var stream strings.Builder
	for _, event := range []testEvent{
		{"run", pkg, "TestCounts", ""},
		{"output", pkg, "TestCounts", "=== RUN   TestCounts\n"},
		{"output", pkg, "TestCounts/a", "    counts_test.go:10: a skipped\n"},
		{"output", pkg, "TestCounts/a", "--- SKIP: TestCounts/a (0.00s)\n"},
		{"skip", pkg, "TestCounts/a", ""},
		{"output", pkg, "TestCounts/b", "    counts_test.go:12: b logs its ledger\n"},
		{"output", pkg, "TestCounts/b", "    counts_test.go:14: b fails\n"},
		{"output", pkg, "TestCounts/b", "--- FAIL: TestCounts/b (0.00s)\n"},
		{"fail", pkg, "TestCounts/b", ""},
		{"output", pkg, "TestCounts/c", "    counts_test.go:12: c logs its ledger\n"},
		{"pass", pkg, "TestCounts/c", ""},
		{"output", pkg, "TestCounts", "--- FAIL: TestCounts (0.00s)\n"},
		{"fail", pkg, "TestCounts", ""},
		{"output", pkg, "", "FAIL\n"},
	} {
		line, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		stream.Write(line)
		stream.WriteByte('\n')
	}
	test := markedTest{pkg: pkg, name: "TestCounts"}
	results, packageOutput := foldTestEvents([]byte(stream.String()), []markedTest{test})
	want := "=== RUN   TestCounts\n" +
		"    counts_test.go:12: b logs its ledger\n" +
		"    counts_test.go:14: b fails\n" +
		"--- FAIL: TestCounts/b (0.00s)\n" +
		"--- FAIL: TestCounts (0.00s)\n" +
		"    counts_test.go:10: a skipped\n" +
		"--- SKIP: TestCounts/a (0.00s)\n" +
		"    counts_test.go:12: c logs its ledger\n"
	if got := results[test]; got.action != "fail" || got.output != want {
		t.Errorf("result = %s:\n%s\nwant fail:\n%s", got.action, got.output, want)
	}
	if got := packageOutput[pkg]; got != "FAIL\n" {
		t.Errorf("package output = %q, want %q", got, "FAIL\n")
	}
}
