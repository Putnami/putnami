package orchestration

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// leafFiles is a workspace of two Go modules that go.work uses: lib, a
// library, and app, an application that imports lib and that no project
// depends on.
var leafFiles = map[string]string{
	".gitignore": ".putnami\n.gen\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/go", "/.ext/dev"], "includes": ["lib", "app"],` +
		` "registries": ` + registries + `}` + "\n",
	"go.work":          "go 1.26\n\nuse (\n\t./app\n\t./lib\n)\n",
	"lib/putnami.json": `{"name": "lib", "extensions": ["@putnami/go"]}` + "\n",
	"lib/go.mod":       "module example.com/lib\n\ngo 1.26\n",
	"lib/lib.go":       "// Package lib adds.\npackage lib\n\n// Add returns a plus b.\nfunc Add(a, b int) int { return a + b }\n",
	"lib/lib_test.go": "package lib\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n" +
		"\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"1 + 2 != 3\")\n\t}\n}\n",
	"app/putnami.json": `{"name": "app", "extensions": ["@putnami/go"], "dependencies": ["lib"]}` + "\n",
	"app/go.mod":       "module example.com/app\n\ngo 1.26\n",
	"app/main.go": "// Command app prints a sum.\npackage main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/lib\"\n)\n\n" +
		"func main() { fmt.Println(sum()) }\n\nfunc sum() int { return lib.Add(1, 2) }\n",
	"app/main_test.go": "package main\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) {\n" +
		"\tif sum() != 3 {\n\t\tt.Fatal(\"sum() != 3\")\n\t}\n}\n",
}

// leafCommand is the run of the leaf scenario: build and test every project,
// on one worker.
var leafCommand = []string{"build,test", "--all", "--max-parallel", "1"}

// leafTasks are the tasks a run after a comment line appended to the
// application executes, all of app: build~generate, because a comment line
// may add a directive it reads, build~compile and test~test, which compile
// the edited package, and build~infra, which reads what generate wrote.
// test~test-identity executes not: its key folds no Go source of the
// project, and the dependencies' generate keys did not move.
var leafTasks = []string{"build~compile", "build~generate", "build~infra", "test~test"}

// leafFloor is what each task of that run starts, by task. The engine starts
// no go call: the warm run kept the toolchain's settings answer under the
// witness putnami-go names, and the comment line moves no part of it. Each
// process is physically needed:
//
//   - build~compile: go build, 1 compile of the edited package and 1 link of
//     the binary. lib's compiled package comes from the Go build
//     cache.
//   - test~test: go list (the packages -coverpkg names),
//     go test, then 3 compiles (the edited package instrumented for
//     -coverpkg, its test variant and the test main) and 1 link of the test
//     binary, and go tool cover -html with the go list it starts for the
//     coverage report, a declared output.
var leafFloor = map[string]leafCounts{
	"build~compile": {goCalls: 1, compiles: 1, links: 1},
	"test~test":     {goCalls: 4, compiles: 3, links: 1},
}

// leafCounts is what one task of the leaf run starts.
type leafCounts struct {
	goCalls, compiles, links int
}

// TestALeafGoChangeCompilesOncePerNeed holds the floor of a warm run after a
// comment line is appended to an application that no project depends on: the
// run executes the application's build~compile and test~test, and no other Go
// task, and each starts the go calls, compiles and links leafFloor states.
// A compile that the Go build cache serves starts no compile process; -V=full
// probes, by which the go command names a tool, are not counted.
//
// The go command and the compiler and linker are the fake ones of a fake Go
// root, which record each call and run the real ones, so the test runs on
// Linux only.
func TestALeafGoChangeCompilesOncePerNeed(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	if runtime.GOOS != "linux" {
		t.Skip("the fake go command reads the process tree from /proc")
	}
	tc := goWitnessCase(t)
	tc.files = leafFiles
	tc.provisioned = nil
	tc.command = leafCommand
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPACKAGESDRIVER", "off")
	root := prepareExtensionCase(t, t.TempDir(), tc)
	logPath := filepath.Join(t.TempDir(), "go-calls.jsonl")
	fakeRoot := writeFakeGoRoot(t, goRoot(t), logPath, true)
	t.Setenv("GOROOT", fakeRoot)
	t.Setenv("PATH", filepath.Join(fakeRoot, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	goCache := t.TempDir()
	chmodCleanup(t, goCache)
	t.Setenv("PUTNAMI_GO_CACHE_DIR", goCache)
	// The fake Go root is a margin old before the warm run, as an installed
	// one is: the warm run keeps the settings answer it witnesses.
	time.Sleep(fileindex.Margin + 100*time.Millisecond)

	// Warm: every task ran once and the Go build cache holds the packages.
	if code, out := clitest.RunGateArgs(t, root, leafCommand...); code != 0 {
		t.Fatalf("putnami %v exit %d:\n%s", leafCommand, code, out)
	}
	clitest.SettleWorkTree(t, root)
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(root, "app", "main.go")
	data, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, main, string(data)+"// A comment line.\n")

	executed, _ := clitest.ExecutedTasks(t, root, leafCommand...)
	steps := readGoExtensionSteps(t)
	got := map[string]leafCounts{}
	calls := map[string][]string{}
	var problems []string
	for _, record := range readGoCalls(t, logPath) {
		task, err := steps.task(record, executed)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		counts := got[task]
		if !slices.Contains(record.Args, "-V=full") {
			name := record.Tool
			if name == "" {
				name = "go"
			}
			calls[task] = append(calls[task], name+" "+strings.Join(record.Args, " "))
		}
		switch {
		case record.Tool == "":
			counts.goCalls++
		case slices.Contains(record.Args, "-V=full"):
			continue
		case record.Tool == "compile":
			counts.compiles++
		case record.Tool == "link":
			counts.links++
		}
		got[task] = counts
	}
	var goTasks []string
	for _, key := range executed {
		_, step, _ := strings.Cut(key, ":")
		if strings.HasPrefix(key, "/app:") && slices.Contains(leafTasks, step) {
			goTasks = append(goTasks, step)
			continue
		}
		if isGoExtensionStep(steps, step) {
			problems = append(problems, fmt.Sprintf("the run executed %s; a comment line in app reaches no other Go task", key))
		}
	}
	sort.Strings(goTasks)
	if !slices.Equal(goTasks, leafTasks) {
		problems = append(problems, fmt.Sprintf("the run executed the Go tasks %v of app, want %v", goTasks, leafTasks))
	}
	for task, counts := range got {
		if floor, ok := leafFloor[task]; !ok || counts != floor {
			problems = append(problems, fmt.Sprintf("%s started %d go calls, %d compiles and %d links, want %d, %d and %d",
				task, counts.goCalls, counts.compiles, counts.links, floor.goCalls, floor.compiles, floor.links))
		}
	}
	t.Logf("the leaf run executed %v and started %+v", executed, got)
	for task, list := range calls {
		for _, call := range list {
			if len(call) > 300 {
				call = call[:300] + "..."
			}
			t.Logf("%s: %s", task, call)
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Fatalf("the leaf run is over its floor:\n%s", strings.Join(problems, "\n"))
	}
}

// isGoExtensionStep reports whether step, such as test~test-identity, is a
// step of the Go extension whose task runs the extension runtime.
func isGoExtensionStep(steps goExtensionSteps, step string) bool {
	command, _, _ := strings.Cut(step, "~")
	return slices.ContainsFunc(steps[command], func(s goExtensionStep) bool { return s.name == step })
}

// TestADependencyEditReachesItsDependentsTestsByItsBytes holds the other side
// of the identity: an edit of lib that compiles to other bytes runs app's
// test~test-identity and test~test, and an edit that compiles to the same
// bytes runs app's identity and serves app's test~test from the cache. It
// runs the real Go toolchain, on every platform.
func TestADependencyEditReachesItsDependentsTestsByItsBytes(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	tc := goWitnessCase(t)
	tc.files = leafFiles
	tc.provisioned = nil
	tc.command = leafCommand
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPACKAGESDRIVER", "off")
	root := prepareExtensionCase(t, t.TempDir(), tc)
	goCache := t.TempDir()
	chmodCleanup(t, goCache)
	t.Setenv("PUTNAMI_GO_CACHE_DIR", goCache)
	if code, out := clitest.RunGateArgs(t, root, leafCommand...); code != 0 {
		t.Fatalf("putnami %v exit %d:\n%s", leafCommand, code, out)
	}
	clitest.SettleWorkTree(t, root)

	lib := filepath.Join(root, "lib", "lib.go")
	edits := []struct {
		name, from, to string
		testRuns       bool
	}{
		{"same bytes", "{ return a + b }", "{ return a + b } // a + b", false},
		{"other bytes", "{ return a + b }", "{ return b + a + 0*a }", true},
	}
	for _, edit := range edits {
		data, err := os.ReadFile(lib)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), edit.from) {
			t.Fatalf("%s: lib.go holds no %q", edit.name, edit.from)
		}
		clitest.WriteFile(t, lib, strings.Replace(string(data), edit.from, edit.to, 1))
		executed, _ := clitest.ExecutedTasks(t, root, leafCommand...)
		if !slices.Contains(executed, "/app:test~test-identity") {
			t.Errorf("%s: an edit of lib did not run app's test identity: %v", edit.name, executed)
		}
		if got := slices.Contains(executed, "/app:test~test"); got != edit.testRuns {
			t.Errorf("%s: app's test~test ran = %v, want %v: %v", edit.name, got, edit.testRuns, executed)
		}
		clitest.SettleWorkTree(t, root)
	}
}
