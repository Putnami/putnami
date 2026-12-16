package repository

import (
	"encoding/json"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/repository/markedrun"
)

// TestTheCLITestsThatReadTheRepository runs every test of @putnami/cli marked
// with repotest.Require, in its own package, with the marker's environment
// set, and reports each one as a subtest. A marked test that does not run, a
// failure to build its package included, fails here.
//
// Every test of this binary runs in parallel: go test's deadline counts from
// the binary's start, and a check that ran before this one, such as the key
// closure's go run and go list on a cold cache, took about 2 of its 10 minutes
// on a loaded runner.
func TestTheCLITestsThatReadTheRepository(t *testing.T) {
	t.Parallel()
	markedrun.Run(t, markedrun.Repository, raceEnabled, prove)
}

// prove declares a check a marked test proved, from this project's tree, which
// is the one that reports it.
func prove(t *testing.T, proof markedrun.Proof) {
	t.Helper()
	spectest.Proves(t, proof.Feature, proof.Requirement, proof.Check)
}

// TestTheInventoryListsEveryMarkedTest keeps the README's list of the tests
// this project runs equal to the marked tests, so a reader sees where each
// repository check of the CLI runs.
func TestTheInventoryListsEveryMarkedTest(t *testing.T) {
	t.Parallel()
	markedrun.CheckInventory(t, markedrun.Repository)
}

// TestTheMarkerIsTheFirstStatementOfATestFunction keeps the discovery honest:
// a marker call, repotest.Require or repotest.RequireFramework, anywhere else,
// such as in a helper or after a statement that reads the repository, is one
// neither project would find, or one that lets the CLI's suite read before it
// skips.
func TestTheMarkerIsTheFirstStatementOfATestFunction(t *testing.T) {
	t.Parallel()
	cliDir := filepath.Join(markedrun.RepositoryRoot(t), filepath.FromSlash(markedrun.CLIModuleDir))
	markedrun.WalkTestFiles(t, cliDir, func(rel string, fset *token.FileSet, file *ast.File) {
		for _, spec := range file.Imports {
			if spec.Path.Value == `"`+markedrun.RepotestImportPath+`"` && spec.Name != nil {
				t.Errorf("%s:%d imports %s as %s: the marker is found by its package name, so import it unnamed",
					rel, fset.Position(spec.Pos()).Line, markedrun.RepotestImportPath, spec.Name.Name)
			}
		}
		first := map[ast.Node]bool{}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && markedrun.IsTestFunc(fn) && fn.Body != nil && len(fn.Body.List) > 0 {
				first[fn.Body.List[0]] = true
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			stmt, ok := node.(*ast.ExprStmt)
			if !ok {
				return true
			}
			for _, suite := range []markedrun.Suite{markedrun.Repository, markedrun.Framework} {
				if markedrun.IsMarker(stmt, suite.Call) && !first[stmt] {
					t.Errorf("%s:%d: %s is not the first statement of a Test function, so %s does not run it "+
						"and the CLI's suite may read the repository before it skips",
						rel, fset.Position(stmt.Pos()).Line, suite.Call, suite.Project)
				}
			}
			return true
		})
	})
}

// cliOwnInputsOutsideItsTree are the CLI suite's declared test inputs outside
// tooling/cli: the protocol corpora its own conformance tests reproduce.
var cliOwnInputsOutsideItsTree = map[string]bool{
	"../../protocols/ci/fixtures/change-plan/**": true,
	"../../protocols/ci/fixtures/impact-plan/**": true,
}

// TestTheCLISuiteKeysOnItsOwnTree is the regression guard for the split: a
// test input of @putnami/cli outside its tree, beyond the protocol corpora,
// makes a change to that file re-run the CLI's whole suite. Mark the test
// that reads it with repotest.Require and declare the file here instead.
func TestTheCLISuiteKeysOnItsOwnTree(t *testing.T) {
	t.Parallel()
	root := markedrun.RepositoryRoot(t)
	cliPatterns := testFilePatterns(t, filepath.Join(root, filepath.FromSlash(markedrun.CLIModuleDir), "putnami.json"))
	own := testFilePatterns(t, "putnami.json")
	declared := map[string]bool{}
	for _, pattern := range own {
		declared[pattern] = true
	}
	for _, pattern := range cliPatterns {
		outside := strings.HasPrefix(strings.TrimPrefix(pattern, "git:"), "../")
		if outside && !cliOwnInputsOutsideItsTree[pattern] {
			t.Errorf("@putnami/cli declares the test input %q outside its tree, so a change there re-runs its whole suite; "+
				"mark the test that reads it with %s and declare the input in tooling/cli-repository", pattern, repotest.Call)
		}
		if outside && !declared[pattern] {
			t.Errorf("@putnami/cli declares the test input %q, which this project does not: the marked tests run here", pattern)
		}
	}
	if !declared["git:../cli/**"] {
		t.Error("this project does not declare git:../cli/**, so a change to a marked test or its fixture is a cache hit here")
	}
}

func testFilePatterns(t *testing.T, manifest string) []string {
	t.Helper()
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatalf("read %s: %v", manifest, err)
	}
	var decoded struct {
		Options struct {
			Test struct {
				FilePatterns []string `json:"filePatterns"`
			} `json:"test"`
		} `json:"options"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("parse %s: %v", manifest, err)
	}
	return decoded.Options.Test.FilePatterns
}

// TestThisProjectKeysOnNoFrameworkSource is the regression guard for the
// framework split: a test input of this project under the TypeScript
// framework makes an edit of a framework library, a comment included, run
// every marked test. A test that executes the framework's sources marks itself
// with repotest.RequireFramework, and @putnami/cli-repository-framework
// declares what it reads.
func TestThisProjectKeysOnNoFrameworkSource(t *testing.T) {
	t.Parallel()
	for _, pattern := range testFilePatterns(t, "putnami.json") {
		if strings.HasPrefix(strings.TrimPrefix(strings.TrimPrefix(pattern, "!"), "git:"), "../../typescript/framework/") {
			t.Errorf("this project declares the test input %q under the TypeScript framework; "+
				"mark the test that reads it with %s and declare the input in tooling/cli-repository-framework",
				pattern, repotest.FrameworkCall)
		}
	}
}
