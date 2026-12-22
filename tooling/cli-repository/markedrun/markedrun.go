// Package markedrun runs the tests of @putnami/cli that a marker of
// go.putnami.dev/tooling/cli/internal/repotest selects, for the project whose
// suite that marker names: @putnami/cli-repository for repotest.Require,
// @putnami/cli-repository-framework for repotest.RequireFramework.
//
// It is test support, imported only by those projects' _test.go files, and
// ships nothing. Its import path is a child of the CLI's module path, so it may
// import the CLI's internal packages.
package markedrun

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/specreport"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// cliModulePath is the module whose marked tests the suites run.
const cliModulePath = "go.putnami.dev/tooling/cli"

// RepotestImportPath is the package of the markers.
const RepotestImportPath = cliModulePath + "/internal/repotest"

// CLIModuleDir is that module's directory from the repository root.
const CLIModuleDir = "tooling/cli"

// Proof is one check a marked test proved.
type Proof struct {
	Feature, Requirement, Check string
}

// Suite is the set of marked tests one project runs.
type Suite struct {
	// Project is the project that runs the suite, as a message names it.
	Project string
	// Call is the marker statement that selects the suite's tests.
	Call string
	// Env is the value of repotest.Env the suite's tests run under.
	Env string
}

// Repository is the suite of @putnami/cli-repository: the tests that read this
// repository's files and execute no source of the TypeScript framework.
var Repository = Suite{Project: "@putnami/cli-repository", Call: repotest.Call, Env: repotest.Repository}

// Framework is the suite of @putnami/cli-repository-framework: the tests that
// execute the TypeScript framework's sources.
var Framework = Suite{Project: "@putnami/cli-repository-framework", Call: repotest.FrameworkCall, Env: repotest.Framework}

// Run runs every test of @putnami/cli marked with the suite's call, in its own
// package, with the suite's environment set, and reports each one as a
// subtest. A marked test that does not run, a failure to build its package
// included, fails here. race runs the marked tests under the race detector.
//
// A proof is reported by the project whose tree declares it, and neither the
// marked test's file, the CLI's, nor this package is the reporting project's.
// So each subtest, which passes, fails or skips with its marked test, calls
// prove for each check that test proved: prove calls spectest.Proves from the
// reporting project's own _test.go file, and the CLI's features keep their
// evidence. Run returns how many proofs it declared.
//
// prove takes a Proof, not the three strings spectest.Proves takes, so
// spectest.Proves itself cannot be passed: its declaration would then be this
// file, which no reporting project holds.
func Run(t *testing.T, suite Suite, race bool, prove func(t *testing.T, proof Proof)) int {
	runBegan = time.Now()
	cliDir := filepath.Join(RepositoryRoot(t), filepath.FromSlash(CLIModuleDir))
	marked := markedTests(t, cliDir, suite.Call)
	if len(marked) == 0 {
		t.Fatalf("no test under %s calls %s first, so %s runs nothing", CLIModuleDir, suite.Call, suite.Project)
	}

	fragmentDir := t.TempDir()
	results, packageOutput, stopped := runMarkedTests(t, cliDir, suite, race, marked, fragmentDir)
	proofs := proofsByTest(t, cliDir, fragmentDir, marked)
	declared := 0
	for _, test := range marked {
		t.Run(test.String(), func(t *testing.T) {
			for _, proof := range proofs[test] {
				prove(t, Proof{Feature: proof.Feature, Requirement: proof.Requirement, Check: proof.Check})
				declared++
			}
			result, ran := results[test]
			switch {
			case !ran && stopped != "":
				// The report below names what held the suite; the package's output would bury it.
				t.Fatalf("%s did not run: go test's deadline stopped the suite before its process ended or started", test)
			case !ran:
				t.Fatalf("%s did not run:\n%s", test, packageOutput[test.pkg])
			case result.action == "fail":
				t.Fatalf("%s failed:\n%s", test, result.output)
			case result.action == "skip":
				t.Skipf("%s skipped:\n%s", test, result.output)
			}
		})
	}
	if stopped != "" {
		t.Error(stopped)
	}
	return declared
}

// markedTest is one test function of the CLI's module whose first statement is
// repotest.Require.
type markedTest struct {
	pkg  string // import path
	name string
}

func (m markedTest) String() string {
	return strings.TrimPrefix(m.pkg, cliModulePath+"/") + "." + m.name
}

// markedTests lists, sorted, the test functions of the CLI's module whose
// first statement is the marker call.
func markedTests(t *testing.T, cliDir, call string) []markedTest {
	t.Helper()
	return markedTestsOn(t, build.Default, cliDir, call)
}

// markedTestsOnEveryHost is markedTests on Linux, macOS and Windows, sorted
// and each named once: a test a build constraint keeps to one host, as
// //go:build linux does, is marked for the suite, which runs it on that host.
func markedTestsOnEveryHost(t *testing.T, cliDir, call string) []markedTest {
	t.Helper()
	var marked []markedTest
	for _, goos := range []string{"linux", "darwin", "windows"} {
		host := build.Default
		host.GOOS = goos
		marked = append(marked, markedTestsOn(t, host, cliDir, call)...)
	}
	sort.Slice(marked, func(i, j int) bool { return marked[i].String() < marked[j].String() })
	return slices.Compact(marked)
}

// markedTestsOn is markedTests on the host whose build constraints host
// states.
func markedTestsOn(t *testing.T, host build.Context, cliDir, call string) []markedTest {
	t.Helper()
	var marked []markedTest
	walkTestFiles(t, host, cliDir, func(rel string, _ *token.FileSet, file *ast.File) {
		pkg := cliModulePath
		if dir := filepath.ToSlash(filepath.Dir(rel)); dir != "." {
			pkg += "/" + dir
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !IsTestFunc(fn) || fn.Body == nil || len(fn.Body.List) == 0 {
				continue
			}
			if stmt, ok := fn.Body.List[0].(*ast.ExprStmt); ok && IsMarker(stmt, call) {
				marked = append(marked, markedTest{pkg: pkg, name: fn.Name.Name})
			}
		}
	})
	sort.Slice(marked, func(i, j int) bool { return marked[i].String() < marked[j].String() })
	return marked
}

// WalkTestFiles parses every _test.go file of the CLI's module, skipping the
// testdata trees go test never compiles.
func WalkTestFiles(t *testing.T, cliDir string, visit func(rel string, fset *token.FileSet, file *ast.File)) {
	t.Helper()
	walkTestFiles(t, build.Default, cliDir, visit)
}

// walkTestFiles is WalkTestFiles on the host whose build constraints host
// states.
func walkTestFiles(t *testing.T, host build.Context, cliDir string, visit func(rel string, fset *token.FileSet, file *ast.File)) {
	t.Helper()
	fset := token.NewFileSet()
	err := filepath.WalkDir(cliDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); path != cliDir && (name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		// A file the host's build constraints exclude is one go test does not
		// compile here, so its tests run on the hosts that compile it.
		if match, matchErr := host.MatchFile(filepath.Dir(path), entry.Name()); matchErr != nil || !match {
			return matchErr
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			return parseErr
		}
		rel, relErr := filepath.Rel(cliDir, path)
		if relErr != nil {
			return relErr
		}
		visit(rel, fset, file)
		return nil
	})
	if err != nil {
		t.Fatalf("read the tests of %s: %v", CLIModuleDir, err)
	}
}

// IsTestFunc reports whether fn is a test function go test runs by name.
func IsTestFunc(fn *ast.FuncDecl) bool {
	return fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") && fn.Name.Name != "TestMain"
}

// IsMarker reports whether stmt calls marker, such as repotest.Require.
func IsMarker(stmt *ast.ExprStmt, marker string) bool {
	call, ok := stmt.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name+"."+sel.Sel.Name == marker
}

type testResult struct {
	action string
	output string
}

// transcript is the output of one marked test, each line with the (sub)test
// that printed it, and the (sub)tests that failed.
type transcript struct {
	lines  []transcriptLine
	failed map[string]bool
}

type transcriptLine struct {
	test, text string
}

// String is the output with the lines of the failed (sub)tests first, in the
// order they were printed, then the others. A report keeps the first lines of
// a failure message: a marked test whose passing or skipped subtests log
// before the one that fails would otherwise have its cause cut from the
// summary, under the logs of the subtests that did not fail.
func (tr *transcript) String() string {
	var failing, rest strings.Builder
	for _, line := range tr.lines {
		if tr.failed[line.test] {
			failing.WriteString(line.text)
		} else {
			rest.WriteString(line.text)
		}
	}
	return failing.String() + rest.String()
}

// testEvent is one line of `go test -json`.
type testEvent struct {
	Action  string
	Package string
	Test    string
	Output  string
}

// processPerTest names the packages whose marked tests cannot share a test
// binary, with the process-wide state that prevents it. Their tests run one
// after another inside a binary, since t.Parallel cannot isolate that state,
// so each of them runs in a test process of its own instead, concurrently with
// the others and with the go test of every other package: their package, run
// as one binary, took most of the suite's wall time.
var processPerTest = map[string]string{
	cliModulePath + "/internal/cli/e2e/orchestration": "each test runs the CLI in process: it swaps os.Stdout and " +
		"os.Stderr, changes the working directory, and sets the environment of the runs it counts with t.Setenv",
}

// longestFirst names, longest first, the marked tests whose process holds the
// suite's critical path: each runs its cases one after another, so it cannot
// use more than one core for long, and it sets the suite's wall time once
// every other process has ended. They start first, after the go test of the
// other packages. Every process keeps the default CPU priority: a lower one is
// lower against the whole machine, not against the suite alone, and in a gate
// that runs every project at once it starves the go test of the other packages
// past go test's deadline. Measured on 2 vCPU with the suite alone, in minutes
// of wall time with every process running at once: TestTheExtensionCounts 5.4,
// TestAWarmChange… 5.8, then TestTheColdRunGoCallsHoldTheirLedger 4.2 and
// TestAGoWorkWorkspaceWithANestedClientRunTwiceExecutesNoTask 3.5; the go
// test of the other packages took 4.9, spread over its packages.
var longestFirst = []markedTest{
	{pkg: cliModulePath + "/internal/cli/e2e/orchestration", name: "TestAWarmChangeOfAGoOrTypeScriptSourceWorksOnlyOnWhatItReaches"},
	{pkg: cliModulePath + "/internal/cli/e2e/orchestration", name: "TestTheExtensionCounts"},
	{pkg: cliModulePath + "/internal/cli/e2e/orchestration", name: "TestTheFrameworkExtensionCounts"},
	{pkg: cliModulePath + "/internal/cli/e2e/orchestration", name: "TestTheColdRunGoCallsHoldTheirLedger"},
	{pkg: cliModulePath + "/internal/cli/e2e/orchestration", name: "TestAGoWorkWorkspaceWithANestedClientRunTwiceExecutesNoTask"},
}

// subtestShards splits the cases of a marked test whose cases run one after
// another, and each prepare a workspace of their own, over processes of their
// own: a -test.run pattern of its subtests per process. The patterns of a
// test partition every subtest name, whatever the cases are (the last one is
// the complement of the others), so each case runs in exactly one process, and
// a process whose pattern matches no case runs none. The cases of a process
// still share its Putnami home; the shared cache keeps a runtime built once.
// Each was the suite's critical path, waiting on its own runs far more than
// computing: TestAWarmChange… 4.4 minutes, TestTheExtensionCounts 3.5, on
// 2 vCPU with the processes above.
var subtestShards = map[markedTest][]string{
	// sources, the_workspace's_configuration; an_unchanged_run…,
	// an_answer_that_moves; the four a_project's_configuration: edits.
	{pkg: cliModulePath + "/internal/cli/e2e/orchestration", name: "TestAWarmChangeOfAGoOrTypeScriptSourceWorksOnlyOnWhatItReaches"}: {
		"^an", "^a_", "^a$|^a[^n_]", "^[^a]",
	},
	// The cases by name: bazel, cloud; delegated_tools_absent, go, moon; nx,
	// pants, rush, rust; sdd, shell, turbo, typescript.
	{pkg: cliModulePath + "/internal/cli/e2e/orchestration", name: "TestTheExtensionCounts"}: {
		"^[a-c]", "^[d-m]", "^[n-r]", "^[^a-r]",
	},
}

// mergeResults folds the outcome of one process of a test into what the
// test's other processes reported: a failure wins, then a pass, and the test
// skips only when every process skipped it. The output keeps every process's.
func mergeResults(held, next testResult) testResult {
	if held.action == "" {
		return next
	}
	merged := testResult{action: held.action, output: held.output + next.output}
	switch {
	case held.action == "fail" || next.action == "fail":
		merged.action = "fail"
	case held.action == "pass" || next.action == "pass":
		merged.action = "pass"
	}
	return merged
}

// testRun is one process of the marked tests: the go test of the packages
// that share their binaries, or one marked test of a processPerTest package.
type testRun struct {
	cmd      *exec.Cmd
	packages []string     // the packages whose output a failure to start charges
	label    string       // what the transcript calls the process
	rank     int          // its place in longestFirst, len(longestFirst) when it has none, -1 to start before them
	output   bytes.Buffer // the standard output while the process runs
	stderr   bytes.Buffer
	stdout   []byte
	err      error
	mu       sync.Mutex // guards started and elapsed, which awaitOrReport reads
	started  time.Time
	elapsed  time.Duration
}

// startedRuns are the processes startRuns starts.
type startedRuns struct {
	// done is closed once every process that started has ended and no other
	// will start.
	done chan struct{}
	// startNoMore leaves the processes that have not started unstarted. Once
	// it returns, no process starts.
	startNoMore func()
}

// startRuns starts the processes of runs in their order, at most width at a
// time. The suite's width is the CPU the scheduler granted its test task,
// which it exports as GOMAXPROCS: the rest of the machine is the other tasks'.
func startRuns(runs []*testRun, width int) *startedRuns {
	stop, dispatched := make(chan struct{}), make(chan struct{})
	slots := make(chan struct{}, max(width, 1))
	started := &startedRuns{done: make(chan struct{})}
	started.startNoMore = sync.OnceFunc(func() {
		close(stop)
		<-dispatched
	})
	go func() {
		var wg sync.WaitGroup
		defer func() {
			close(dispatched)
			wg.Wait()
			close(started.done)
		}()
		for _, run := range runs {
			select {
			case <-stop:
				return
			case slots <- struct{}{}:
			}
			select {
			case <-stop:
				return
			default:
			}
			run.start()
			wg.Add(1)
			go func() {
				defer wg.Done()
				run.wait()
				<-slots
			}()
		}
	}()
	return started
}

// start starts the process of run.
func (run *testRun) start() {
	run.cmd.Stdout = &run.output
	run.cmd.Stderr = &run.stderr
	// A process a marked test started outside the group, such as one
	// in a session of its own, can hold the output pipes once the
	// group is gone: Wait then gives them up instead of holding the
	// suite until go test's own timeout panics over the report.
	run.cmd.WaitDelay = pipeDrain
	inOwnGroup(run.cmd)
	run.mu.Lock()
	run.started = time.Now()
	run.mu.Unlock()
	run.err = run.cmd.Start()
}

// wait waits for the process start started, and keeps what it wrote.
func (run *testRun) wait() {
	if run.err == nil {
		run.err = run.cmd.Wait()
	}
	run.mu.Lock()
	run.elapsed = time.Since(run.started)
	run.mu.Unlock()
	run.stdout = run.output.Bytes()
	progress("%s ended after %s, %s of CPU", run.label, run.elapsed.Round(time.Second), cpuOf(run.cmd).Round(time.Second))
}

// runMarkedTests runs the marked tests, their spec fragments written to
// fragmentDir, and returns the outcome of each, its output with the lines of
// its failed subtests first, and the output of each package. The tests of the
// packages processPerTest does not name run in one go test invocation over
// their packages; each test of a package it names runs in its own process of
// that package's test binary, compiled once. They run concurrently, as many at
// a time as startRuns allows.
func runMarkedTests(t *testing.T, cliDir string, suite Suite, race bool, marked []markedTest, fragmentDir string) (map[markedTest]testResult, map[string]string, string) {
	t.Helper()
	// The marked tests share the machine's Go caches and artifact store
	// (repotest.SharedGoCacheEnv), or fresh ones for this run where none
	// resolves.
	goCache, artifacts := sharedCaches(t, os.Getenv)
	env := append(os.Environ(), repotest.Env+"="+suite.Env, spectest.FragmentDirEnv+"="+fragmentDir,
		repotest.SharedGoCacheEnv+"="+goCache, repotest.SharedArtifactDirEnv+"="+artifacts)
	goBin := goBinary(t)
	packages := map[string]bool{}
	names := map[string]bool{}
	isolated := map[string][]markedTest{}
	for _, test := range marked {
		if _, ok := processPerTest[test.pkg]; ok {
			isolated[test.pkg] = append(isolated[test.pkg], test)
			continue
		}
		packages[test.pkg] = true
		names[regexp.QuoteMeta(test.name)] = true
	}

	var runs []*testRun
	rank := func(test markedTest) int {
		for i, long := range longestFirst {
			if long == test {
				return i
			}
		}
		return len(longestFirst)
	}
	if len(packages) > 0 {
		args := []string{"test", "-json", "-count=1", "-timeout=20m", "-run", "^(" + strings.Join(sortedKeys(names), "|") + ")$"}
		if race {
			args = append(args, "-race")
		}
		args = append(args, sortedKeys(packages)...)
		cmd := exec.Command(goBin, args...)
		cmd.Dir = cliDir
		cmd.Env = env
		runs = append(runs, &testRun{cmd: cmd, packages: sortedKeys(packages), label: "the go test of the other packages", rank: -1})
	}
	binDir := t.TempDir()
	var compileMu sync.Mutex
	compileFailures := map[string]string{}
	var compiles sync.WaitGroup
	isolatedRuns := map[string][]*testRun{}
	for _, pkg := range sortedIsolated(isolated) {
		binary := filepath.Join(binDir, strings.ReplaceAll(strings.TrimPrefix(pkg, cliModulePath+"/"), "/", "_")+".test")
		compiles.Add(1)
		go func() {
			defer compiles.Done()
			args := []string{"test", "-c", "-o", binary}
			if race {
				args = append(args, "-race")
			}
			cmd := exec.Command(goBin, append(args, pkg)...)
			cmd.Dir = cliDir
			cmd.Env = env
			compiling := time.Now()
			out, err := cmd.CombinedOutput()
			progress("compiled %s in %s, %s of CPU", pkg, time.Since(compiling).Round(time.Second), cpuOf(cmd).Round(time.Second))
			if err != nil {
				compileMu.Lock()
				compileFailures[pkg] = fmt.Sprintf("go test -c %s: %v\n%s", pkg, err, out)
				compileMu.Unlock()
			}
		}()
		dir := filepath.Join(cliDir, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(pkg, cliModulePath), "/")))
		for _, test := range isolated[pkg] {
			shards := subtestShards[test]
			if len(shards) == 0 {
				shards = []string{""}
			}
			for _, shard := range shards {
				pattern, label := "^"+regexp.QuoteMeta(test.name)+"$", test.String()
				if shard != "" {
					pattern += "/" + shard
					label += "/" + shard
				}
				// go test runs a test binary in its package directory, with
				// these flags; test2json turns its output into go test -json's.
				cmd := exec.Command(goBin, "tool", "test2json", "-t", "-p", pkg, binary,
					"-test.v=test2json", "-test.paniconexit0", "-test.timeout=20m", "-test.run", pattern)
				cmd.Dir = dir
				cmd.Env = env
				isolatedRuns[pkg] = append(isolatedRuns[pkg], &testRun{cmd: cmd, packages: []string{pkg}, label: label, rank: rank(test)})
			}
		}
	}
	// The processes of a package start once its binary is built, and every
	// process starts in longestFirst's order, after the go test of the other
	// packages, which holds the most work of one process.
	compiles.Wait()
	for _, pkg := range sortedIsolated(isolated) {
		if _, failed := compileFailures[pkg]; failed {
			continue
		}
		runs = append(runs, isolatedRuns[pkg]...)
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].rank < runs[j].rank })
	stopped := awaitOrStop(deadlineOf(t), runs, startRuns(runs, runtime.GOMAXPROCS(0)))

	// When each process ran, so a slow suite names its critical path.
	var begun time.Time
	for _, run := range runs {
		if !run.started.IsZero() && (begun.IsZero() || run.started.Before(begun)) {
			begun = run.started
		}
	}
	for _, run := range runs {
		if run.started.IsZero() {
			continue
		}
		from := run.started.Sub(begun)
		t.Logf("%s ran from %s to %s, %s of CPU", run.label, from.Round(time.Second), (from + run.elapsed).Round(time.Second), cpuOf(run.cmd).Round(time.Second))
	}

	results := map[markedTest]testResult{}
	packageOutput := map[string]string{}
	for _, run := range runs {
		if errors.Is(run.err, exec.ErrWaitDelay) {
			// The process ended, and something it started still held its
			// output: the results it wrote count.
			t.Logf("%s ended, but a process it started held its output open %s later", run.label, pipeDrain)
		} else if run.err != nil {
			var exited *exec.ExitError
			if !errors.As(run.err, &exited) {
				t.Fatalf("%s: %v\n%s", strings.Join(run.cmd.Args, " "), run.err, run.stderr.String())
			}
		}
		runResults, runOutput := foldTestEvents(run.stdout, marked)
		for test, result := range runResults {
			results[test] = mergeResults(results[test], result)
		}
		for pkg, out := range runOutput {
			packageOutput[pkg] += out
		}
		if run.stderr.Len() > 0 {
			for _, pkg := range run.packages {
				packageOutput[pkg] += run.stderr.String()
			}
		}
	}
	for pkg, failure := range compileFailures {
		packageOutput[pkg] += failure
	}
	return results, packageOutput, stopped
}

// sharedCaches resolves the Go cache root and the artifact store of the
// machine the suite runs on, as the run that started it placed them: the Go
// cache root its go test was given (PUTNAMI_GO_CACHE_DIR, or the directory of
// a GOCACHE named build whose GOMODCACHE is its sibling mod), and the artifact
// store (PUTNAMI_ARTIFACT_DIR, else the artifacts of PUTNAMI_HOME or of the
// user's Putnami home). What does not resolve is a fresh directory of this run.
func sharedCaches(t *testing.T, getenv func(string) string) (goCache, artifacts string) {
	t.Helper()
	goCache = getenv("PUTNAMI_GO_CACHE_DIR")
	if build := getenv("GOCACHE"); goCache == "" && filepath.Base(build) == "build" &&
		getenv("GOMODCACHE") == filepath.Join(filepath.Dir(build), "mod") {
		goCache = filepath.Dir(build)
	}
	artifacts = getenv("PUTNAMI_ARTIFACT_DIR")
	if home := getenv("PUTNAMI_HOME"); artifacts == "" && home != "" {
		artifacts = filepath.Join(home, "artifacts")
	}
	if home, err := os.UserHomeDir(); artifacts == "" && err == nil {
		artifacts = filepath.Join(home, ".putnami", "artifacts")
	}
	if goCache == "" || artifacts == "" {
		fresh := writableTempDir(t)
		if goCache == "" {
			goCache = filepath.Join(fresh, "go")
		}
		if artifacts == "" {
			artifacts = filepath.Join(fresh, "artifacts")
		}
	}
	return goCache, artifacts
}

// writableTempDir is a temporary directory removed after the test even when
// it holds read-only files, as the Go module cache does.
func writableTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "markedrun-shared-cache-")
	if err != nil {
		t.Fatalf("create the shared cache: %v", err)
	}
	t.Cleanup(func() {
		if root, err := os.OpenRoot(dir); err == nil {
			defer root.Close()
			_ = fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
				if err == nil && entry.IsDir() {
					_ = root.Chmod(rel, 0o755)
				}
				return nil
			})
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove the shared cache: %v", err)
		}
	})
	return dir
}

// deadlineMargin is how long before go test's deadline the runner stops the
// processes still running and reports them: go test's own timeout panics
// with a stack dump that buries which process held the suite.
const deadlineMargin = 20 * time.Second

// pipeDrain is how long Wait reads the output pipes of a process once it
// ended, or was stopped, before it closes them: well within deadlineMargin,
// so a stop at the deadline still reports.
const pipeDrain = 5 * time.Second

// deadlineOf fires deadlineMargin before go test's deadline for t, and never
// when it has none.
func deadlineOf(t *testing.T) <-chan time.Time {
	t.Helper()
	deadline, ok := t.Deadline()
	if !ok {
		return nil
	}
	return time.After(time.Until(deadline) - deadlineMargin)
}

// awaitOrStop waits for every run, or, when deadline (deadlineOf) fires
// first, stops the runs still going and returns a report that
// names each and how long it ran, which Run states last, where a report that
// keeps the end of a long output reads it. The suite fails either way; this
// way it says why.
func awaitOrStop(deadline <-chan time.Time, runs []*testRun, started *startedRuns) string {
	done := started.done
	select {
	case <-done:
		return ""
	case <-deadline:
	}
	started.startNoMore()
	var running, waiting []string
	for _, run := range runs {
		run.mu.Lock()
		started, ended := run.started, run.elapsed > 0
		run.mu.Unlock()
		if started.IsZero() {
			waiting = append(waiting, run.label)
			continue
		}
		if ended {
			continue
		}
		running = append(running, fmt.Sprintf("%s (running for %s)", run.label, time.Since(started).Round(time.Second)))
		stopGroup(run.cmd)
	}
	<-done
	for _, run := range runs {
		if len(run.packages) > 1 {
			if unfinished := unfinishedTests(run.stdout); len(unfinished) > 0 {
				running = append(running, "  in "+run.label+", still running: "+strings.Join(unfinished, ", "))
			}
		}
	}
	var ended []string
	for _, run := range runs {
		if run.elapsed > 0 && !slices.ContainsFunc(running, func(line string) bool { return strings.HasPrefix(line, run.label+" (") }) {
			ended = append(ended, fmt.Sprintf("%s (%s, %s of CPU)", run.label, run.elapsed.Round(time.Second), cpuOf(run.cmd).Round(time.Second)))
		}
	}
	return fmt.Sprintf("go test's deadline was %s away and these processes still ran, so they were stopped:\n%s\n"+
		"these had not started:\n%s\nthese had ended:\n%s",
		deadlineMargin, strings.Join(running, "\n"), strings.Join(waiting, "\n"), strings.Join(ended, "\n"))
}

// unfinishedTests reads a go test -json stream that was stopped and names the
// tests that had started and not ended, by package.
func unfinishedTests(stdout []byte) []string {
	open := map[string]bool{}
	var order []string
	scanner := bufio.NewScanner(bytes.NewReader(stdout))
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		var event testEvent
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.Test == "" || strings.Contains(event.Test, "/") {
			continue
		}
		key := strings.TrimPrefix(event.Package, cliModulePath+"/") + "." + event.Test
		switch event.Action {
		case "run":
			if !open[key] {
				order = append(order, key)
			}
			open[key] = true
		case "pass", "fail", "skip":
			open[key] = false
		}
	}
	var unfinished []string
	for _, key := range order {
		if open[key] {
			unfinished = append(unfinished, key)
		}
	}
	return unfinished
}

// progress writes one line to the standard error of the test binary as it
// happens: a suite that a timeout stops prints none of its t.Log lines, and
// these say which process held it.
func progress(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "markedrun %s: "+format+"\n", append([]any{time.Since(runBegan).Round(time.Second)}, args...)...)
}

// runBegan is when Run began, the origin of the progress lines.
var runBegan = time.Now()

// cpuOf is the CPU time the ended command and the processes it waited for
// used.
func cpuOf(cmd *exec.Cmd) time.Duration {
	if cmd.ProcessState == nil {
		return 0
	}
	return cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
}

func sortedIsolated(isolated map[string][]markedTest) []string {
	keys := make([]string, 0, len(isolated))
	for key := range isolated {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// foldTestEvents reads the `go test -json` stream of the marked tests: the
// outcome of each marked test that ended, with its output, the lines of its
// failed subtests first, and the output of each package outside any test.
func foldTestEvents(stdout []byte, marked []markedTest) (map[markedTest]testResult, map[string]string) {
	wanted := map[markedTest]bool{}
	for _, test := range marked {
		wanted[test] = true
	}
	outputs := map[markedTest]*transcript{}
	results := map[markedTest]testResult{}
	pkgOut := map[string]*strings.Builder{}
	scanner := bufio.NewScanner(bytes.NewReader(stdout))
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		var event testEvent
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			continue
		}
		top, _, _ := strings.Cut(event.Test, "/")
		key := markedTest{pkg: event.Package, name: top}
		if event.Test == "" {
			if pkgOut[event.Package] == nil {
				pkgOut[event.Package] = &strings.Builder{}
			}
			pkgOut[event.Package].WriteString(event.Output)
			continue
		}
		if !wanted[key] {
			continue
		}
		if outputs[key] == nil {
			outputs[key] = &transcript{failed: map[string]bool{}}
		}
		if event.Output != "" {
			outputs[key].lines = append(outputs[key].lines, transcriptLine{test: event.Test, text: event.Output})
		}
		if event.Action == "fail" {
			outputs[key].failed[event.Test] = true
		}
		if event.Test == top && (event.Action == "pass" || event.Action == "fail" || event.Action == "skip") {
			results[key] = testResult{action: event.Action}
		}
	}
	for key, result := range results {
		result.output = outputs[key].String()
		results[key] = result
	}
	packageOutput := map[string]string{}
	for pkg, out := range pkgOut {
		packageOutput[pkg] = out.String()
	}
	return results, packageOutput
}

// proofsByTest reads the spec fragments the marked tests wrote and groups them
// by the test that declared them: its package directory and root test name.
func proofsByTest(t *testing.T, cliDir, fragmentDir string, tests []markedTest) map[markedTest][]spectest.Fragment {
	t.Helper()
	marked := map[markedTest]bool{}
	for _, test := range tests {
		marked[test] = true
	}
	fragments, warnings := specreport.ReadFragments(fragmentDir)
	for _, warning := range warnings {
		t.Errorf("spec fragments of the marked tests: %s", warning)
	}
	root, err := filepath.EvalSymlinks(cliDir)
	if err != nil {
		t.Fatalf("resolve %s: %v", cliDir, err)
	}
	proofs := map[markedTest][]spectest.Fragment{}
	for _, fragment := range fragments {
		file, err := filepath.EvalSymlinks(fragment.File)
		if err != nil {
			file = fragment.File
		}
		rel, err := filepath.Rel(root, filepath.Dir(file))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Errorf("spec fragment (%s, %s, %s) is declared in %s, outside %s", fragment.Feature, fragment.Requirement, fragment.Check, fragment.File, CLIModuleDir)
			continue
		}
		pkg := cliModulePath
		if rel != "." {
			pkg += "/" + filepath.ToSlash(rel)
		}
		key := markedTest{pkg: pkg, name: fragment.Symbol}
		proofs[key] = append(proofs[key], fragment)
	}
	for key := range proofs {
		if !marked[key] {
			t.Errorf("spec fragments %v name %s, which is no marked test: a proof declared outside the marked test's own package is reported by nobody", proofs[key], key)
		}
		sort.Slice(proofs[key], func(i, j int) bool {
			a, b := proofs[key][i], proofs[key][j]
			return a.Feature+"\x00"+a.Requirement+"\x00"+a.Check < b.Feature+"\x00"+b.Requirement+"\x00"+b.Check
		})
	}
	return proofs
}

// goBinary is the go command on PATH, the toolchain the step runs under.
func goBinary(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("no go command: %v", err)
	}
	return path
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// RepositoryRoot walks up to the directory holding putnami.workspace.json.
func RepositoryRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no %s above the test working directory", wsproto.WorkspaceConfigFilename)
		}
		dir = parent
	}
}

// CheckInventory keeps the list of the tests a project runs, in the README.md
// of the test's working directory, equal to the tests the suite's call marks,
// so a reader sees where each repository check of the CLI runs.
func CheckInventory(t *testing.T, suite Suite) {
	cliDir := filepath.Join(RepositoryRoot(t), filepath.FromSlash(CLIModuleDir))
	want := make([]string, 0)
	for _, test := range markedTestsOnEveryHost(t, cliDir, suite.Call) {
		want = append(want, test.String())
	}
	data, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	_, rest, found := strings.Cut(string(data), "<!-- marked-tests:start -->\n")
	block, _, closed := strings.Cut(rest, "<!-- marked-tests:end -->")
	if !found || !closed {
		t.Fatal("README.md has no marked-tests block")
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(block), "\n") {
		got = append(got, strings.TrimSuffix(strings.TrimPrefix(line, "- `"), "`"))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("README.md lists the marked tests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
