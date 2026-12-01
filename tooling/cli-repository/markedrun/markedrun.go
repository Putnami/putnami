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
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/specreport"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// CLIModulePath is the module whose marked tests the suites run.
const CLIModulePath = "go.putnami.dev/tooling/cli"

// RepotestImportPath is the package of the markers.
const RepotestImportPath = CLIModulePath + "/internal/repotest"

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
	cliDir := filepath.Join(RepositoryRoot(t), filepath.FromSlash(CLIModuleDir))
	marked := markedTests(t, cliDir, suite.Call)
	if len(marked) == 0 {
		t.Fatalf("no test under %s calls %s first, so %s runs nothing", CLIModuleDir, suite.Call, suite.Project)
	}

	fragmentDir := t.TempDir()
	results, packageOutput := runMarkedTests(t, cliDir, suite, race, marked, fragmentDir)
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
			case !ran:
				t.Fatalf("%s did not run:\n%s", test, packageOutput[test.pkg])
			case result.action == "fail":
				t.Fatalf("%s failed:\n%s", test, result.output)
			case result.action == "skip":
				t.Skipf("%s skipped:\n%s", test, result.output)
			}
		})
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
	return strings.TrimPrefix(m.pkg, CLIModulePath+"/") + "." + m.name
}

// markedTests lists, sorted, the test functions of the CLI's module whose
// first statement is the marker call.
func markedTests(t *testing.T, cliDir, call string) []markedTest {
	t.Helper()
	var marked []markedTest
	WalkTestFiles(t, cliDir, func(rel string, _ *token.FileSet, file *ast.File) {
		pkg := CLIModulePath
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
		if match, matchErr := build.Default.MatchFile(filepath.Dir(path), entry.Name()); matchErr != nil || !match {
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

// runMarkedTests runs the marked tests in one go test invocation over their
// packages, their spec fragments written to fragmentDir, and returns the
// outcome of each, its output with the lines of its failed subtests first, and
// the output of each package.
func runMarkedTests(t *testing.T, cliDir string, suite Suite, race bool, marked []markedTest, fragmentDir string) (map[markedTest]testResult, map[string]string) {
	t.Helper()
	packages := map[string]bool{}
	names := map[string]bool{}
	for _, test := range marked {
		packages[test.pkg] = true
		names[regexp.QuoteMeta(test.name)] = true
	}
	args := []string{"test", "-json", "-count=1", "-timeout=20m", "-run", "^(" + strings.Join(sortedKeys(names), "|") + ")$"}
	if race {
		args = append(args, "-race")
	}
	args = append(args, sortedKeys(packages)...)

	cmd := exec.Command(goBinary(t), args...)
	cmd.Dir = cliDir
	cmd.Env = append(os.Environ(), repotest.Env+"="+suite.Env, spectest.FragmentDirEnv+"="+fragmentDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		var exited *exec.ExitError
		if !errors.As(err, &exited) {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
		}
	}

	results, packageOutput := foldTestEvents(stdout, marked)
	if stderr.Len() > 0 {
		for pkg := range packages {
			packageOutput[pkg] += stderr.String()
		}
	}
	return results, packageOutput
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
		pkg := CLIModulePath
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
	for _, test := range markedTests(t, cliDir, suite.Call) {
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
