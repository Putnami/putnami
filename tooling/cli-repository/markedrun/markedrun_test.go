package markedrun

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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

// heldProcessEnv makes the test binary a process that ends once its standard
// input does.
const heldProcessEnv = "PUTNAMI_MARKEDRUN_TEST_HELD"

func TestMain(m *testing.M) {
	if os.Getenv(heldProcessEnv) != "" {
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// heldRuns returns n processes that each end once its release is called.
func heldRuns(t *testing.T, n int) (runs []*testRun, release []func()) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		cmd := exec.Command(exe)
		cmd.Env = append(os.Environ(), heldProcessEnv+"=1")
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stdin.Close() })
		runs = append(runs, &testRun{cmd: cmd, label: strconv.Itoa(i)})
		release = append(release, func() {
			_, _ = io.WriteString(stdin, "released")
			_ = stdin.Close()
		})
	}
	return runs, release
}

// startedLabels are the processes of runs that have started.
func startedLabels(runs []*testRun) []string {
	var labels []string
	for _, run := range runs {
		run.mu.Lock()
		if !run.started.IsZero() {
			labels = append(labels, run.label)
		}
		run.mu.Unlock()
	}
	return labels
}

// waitForStarted waits until exactly the processes want have started.
func waitForStarted(t *testing.T, runs []*testRun, want ...string) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !slices.Equal(startedLabels(runs), want) {
		if time.Now().After(deadline) {
			t.Fatalf("the processes %v started, want %v", startedLabels(runs), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A suite starts no more processes than the CPU it was granted: the next one
// starts, in order, once one ends.
func TestAProcessStartsOnlyOnceOneOfTheWidthEnds(t *testing.T) {
	runs, release := heldRuns(t, 4)
	started := startRuns(runs, 2)
	waitForStarted(t, runs, "0", "1")
	// A runner that starts them all does so at once: leave it the time to.
	time.Sleep(200 * time.Millisecond)
	waitForStarted(t, runs, "0", "1")
	release[1]()
	waitForStarted(t, runs, "0", "1", "2")
	release[0]()
	waitForStarted(t, runs, "0", "1", "2", "3")
	release[2]()
	release[3]()
	<-started.done
	for _, run := range runs {
		if run.err != nil || string(run.stdout) != "released" {
			t.Errorf("process %s: %v\n%s%s", run.label, run.err, run.stdout, run.stderr.String())
		}
	}
}

// A process that waits for its turn when the suite is stopped never starts.
func TestAStoppedSuiteStartsNoOtherProcess(t *testing.T) {
	runs, release := heldRuns(t, 2)
	started := startRuns(runs, 1)
	waitForStarted(t, runs, "0")
	started.startNoMore()
	release[0]()
	<-started.done
	if got := startedLabels(runs); !slices.Equal(got, []string{"0"}) {
		t.Errorf("the processes %v started, want the first alone", got)
	}
}

// At go test's deadline the suite stops the process that runs, starts no
// other, and reports each by what happened to it.
func TestASuiteAtItsDeadlineReportsWhatEndedRanAndWaited(t *testing.T) {
	runs, release := heldRuns(t, 3)
	started := startRuns(runs, 1)
	release[0]()
	waitForStarted(t, runs, "0", "1")
	deadline := make(chan time.Time, 1)
	deadline <- time.Now()
	report := awaitOrStop(deadline, runs, started)
	_, running, _ := strings.Cut(report, "so they were stopped:\n")
	running, waiting, _ := strings.Cut(running, "\nthese had not started:\n")
	waiting, ended, _ := strings.Cut(waiting, "\nthese had ended:\n")
	if !strings.HasPrefix(running, "1 (running for ") || waiting != "2" || !strings.HasPrefix(ended, "0 (") {
		t.Errorf("the report names %q running, %q waiting and %q ended, want 1, 2 and 0:\n%s", running, waiting, ended, report)
	}
}
