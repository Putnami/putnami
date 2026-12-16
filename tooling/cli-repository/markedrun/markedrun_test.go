package markedrun

import (
	"encoding/json"
	"path/filepath"
	"regexp"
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

// Each package that runs a process per marked test names the process-wide
// state that keeps its tests from sharing a binary, and holds marked tests of
// one of the suites, so no entry outlives the tests it isolates.
func TestEachProcessPerTestPackageNamesItsStateAndHoldsMarkedTests(t *testing.T) {
	cliDir := filepath.Join(RepositoryRoot(t), filepath.FromSlash(CLIModuleDir))
	held := map[string]bool{}
	for _, suite := range []Suite{Repository, Framework} {
		for _, test := range markedTests(t, cliDir, suite.Call) {
			held[test.pkg] = true
		}
	}
	for pkg, state := range processPerTest {
		if strings.TrimSpace(state) == "" {
			t.Errorf("%s runs a process per marked test and names no process-wide state", pkg)
		}
		if !held[pkg] {
			t.Errorf("%s runs a process per marked test and holds none", pkg)
		}
	}
}

// Each test longestFirst names is a marked test of a package that runs a
// process per marked test, named once, so the order it states is the one the
// runner starts. A test may be marked on one host only, as a file with a
// linux build constraint is: the runner of another host does not start it,
// and its place in the order is then unused.
func TestLongestFirstNamesIsolatedMarkedTestsOnce(t *testing.T) {
	cliDir := filepath.Join(RepositoryRoot(t), filepath.FromSlash(CLIModuleDir))
	held := map[markedTest]bool{}
	for _, suite := range []Suite{Repository, Framework} {
		for _, test := range markedTestsOnEveryHost(t, cliDir, suite.Call) {
			held[test] = true
		}
	}
	seen := map[markedTest]bool{}
	for _, test := range longestFirst {
		if seen[test] {
			t.Errorf("longestFirst names %s twice", test)
		}
		seen[test] = true
		if _, isolated := processPerTest[test.pkg]; !isolated || !held[test] {
			t.Errorf("longestFirst names %s, which is no marked test run in a process of its own", test)
		}
	}
}

// The shards of a test partition its subtest names: every name matches
// exactly one pattern, so no case runs twice and none is left out.
func TestSubtestShardsPartitionEveryName(t *testing.T) {
	names := []string{"a", "an", "an_x", "a_x", "ab", "b", "bazel", "cloud", "delegated_tools_absent", "go",
		"moon", "nx", "pants", "rush", "rust", "sdd", "shell", "turbo", "typescript", "sources",
		"the_workspace's_configuration", "z", "0", "_", "Á"}
	for test, shards := range subtestShards {
		if len(shards) < 2 {
			t.Errorf("%s has %d shard, want at least two", test, len(shards))
		}
		for _, name := range names {
			matched := 0
			for _, shard := range shards {
				if regexp.MustCompile(shard).MatchString(name) {
					matched++
				}
			}
			if matched != 1 {
				t.Errorf("%s: subtest %q matches %d shards, want exactly one", test, name, matched)
			}
		}
	}
}

// A failure of any process of a test fails it, and it skips only when every
// process skipped it.
func TestMergeResultsFailsOnAnyFailureAndSkipsOnlyOnEverySkip(t *testing.T) {
	for _, tc := range []struct{ a, b, want string }{
		{"pass", "fail", "fail"}, {"fail", "pass", "fail"}, {"skip", "pass", "pass"},
		{"pass", "skip", "pass"}, {"skip", "skip", "skip"}, {"skip", "fail", "fail"},
	} {
		got := mergeResults(mergeResults(testResult{}, testResult{action: tc.a, output: "a"}), testResult{action: tc.b, output: "b"})
		if got.action != tc.want || got.output != "ab" {
			t.Errorf("merge(%s, %s) = %s %q, want %s \"ab\"", tc.a, tc.b, got.action, got.output, tc.want)
		}
	}
}

// The shared caches are the machine's as the run that started the suite
// placed them, and fresh ones of the run where none resolves.
func TestSharedCachesAreTheMachines(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}
	goCache, artifacts := sharedCaches(t, env(map[string]string{
		"GOCACHE": "/m/cache/go/build", "GOMODCACHE": "/m/cache/go/mod", "PUTNAMI_HOME": "/m",
	}))
	if goCache != "/m/cache/go" || artifacts != "/m/artifacts" {
		t.Errorf("from GOCACHE and PUTNAMI_HOME: %q, %q", goCache, artifacts)
	}
	goCache, artifacts = sharedCaches(t, env(map[string]string{
		"PUTNAMI_GO_CACHE_DIR": "/g", "PUTNAMI_ARTIFACT_DIR": "/a", "GOCACHE": "/elsewhere/build",
	}))
	if goCache != "/g" || artifacts != "/a" {
		t.Errorf("from the explicit roots: %q, %q", goCache, artifacts)
	}
	goCache, _ = sharedCaches(t, env(map[string]string{"GOCACHE": "/x/gocache", "GOMODCACHE": "/x/mod"}))
	if !strings.HasSuffix(goCache, string(filepath.Separator)+"go") || strings.HasPrefix(goCache, "/x") {
		t.Errorf("a GOCACHE of another layout: %q, want a fresh root", goCache)
	}
}
