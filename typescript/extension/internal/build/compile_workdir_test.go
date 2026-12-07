package build

import (
	"bytes"
	"os"
	stdexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/gittest"
)

// fakeCompileBun stands in for bun build --compile. Like Bun, it writes its
// temporary executable in its working directory, then renames it to the
// --outfile. While the temporary file exists, it records what git lists as
// untracked in the project: what a source binding computed at that moment sees.
const fakeCompileBun = `#!/bin/sh
if [ "$1" = "--version" ]; then echo 1.4.5; exit 0; fi
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--outfile" ]; then out="$2"; fi
  shift
done
tmp=".0123456789abcdef-00000000.bun-build"
echo binary > "$tmp"
git -C "$FAKE_BUN_PROJECT" ls-files --others --exclude-standard -- . >> "$FAKE_BUN_SNAPSHOT"
mv "$tmp" "$out"
`

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	gittest.Run(t, dir, args...)
}

// compileRepo is a repository that ignores .putnami and stages one source file
// of apps/hello. It returns the root, the project and the compile output.
func compileRepo(t *testing.T) (root, projectPath, outputPath string) {
	t.Helper()
	root = t.TempDir()
	projectPath = filepath.Join(root, "apps", "hello")
	outputPath = filepath.Join(root, ".putnami", "out", "apps", "hello", "~build", "compile")
	if err := os.MkdirAll(filepath.Join(projectPath, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".putnami\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "src", "main.ts"), []byte("console.log(1);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "init", "-q")
	runGit(t, root, "add", "-A")
	return root, projectPath, outputPath
}

func TestCompileRepoIsTheSameOnAForeignMachine(t *testing.T) {
	gittest.AssertMachineIndependent(t, func() string {
		root, _, _ := compileRepo(t)
		return root
	})
}

// TestRunCompileLeavesNoUntrackedFileInTheProject guards the working directory
// of the compile: from the project root, Bun's temporary executable was an
// untracked file of the project while the compile ran. The workspace ignores .putnami, as the
// .gitignore that putnami init writes does, and holds the compile output there.
func TestRunCompileLeavesNoUntrackedFileInTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake bun is a POSIX shell script")
	}
	if _, err := stdexec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	_, projectPath, outputPath := compileRepo(t)

	bunBin := filepath.Join(t.TempDir(), "bun")
	if err := os.WriteFile(bunBin, []byte(fakeCompileBun), 0o755); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(t.TempDir(), "untracked")
	t.Setenv("FAKE_BUN_PROJECT", projectPath)
	t.Setenv("FAKE_BUN_SNAPSHOT", snapshot)

	files, errs, err := RunCompile(bunBin, projectPath, outputPath, "./src/main.ts", []string{"bun-linux-x64"})
	if err != nil || len(errs) > 0 {
		t.Fatalf("RunCompile: err=%v errors=%v", err, errs)
	}
	if want := filepath.Join(outputPath, "main-linux-x64"); len(files) != 1 || files[0] != want {
		t.Fatalf("files = %v, want [%s]", files, want)
	}
	seen, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatalf("the fake bun recorded no snapshot: %v", err)
	}
	if untracked := strings.TrimSpace(string(seen)); untracked != "" {
		t.Errorf("git listed untracked files in the project during the compile: %q", strings.Fields(untracked))
	}
	entries, err := os.ReadDir(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "main-linux-x64" {
			t.Errorf("compile output holds %q after the compile, want only the executable", e.Name())
		}
	}
}

// TestRunCompileKeepsTheProjectInputs compiles with the real Bun from outside
// the project, and checks the two inputs Bun takes from its working directory
// still come from the project: the relative entrypoint and the bunfig.toml.
func TestRunCompileKeepsTheProjectInputs(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compiled-react-values", "the-compile-applies-the-project-bunfig")
	bunBin, err := stdexec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	projectPath := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectPath, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	source := "declare const FROM_BUNFIG: string;\nconsole.log(FROM_BUNFIG);\n"
	if err := os.WriteFile(filepath.Join(projectPath, "src", "main.ts"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	bunfig := "[define]\nFROM_BUNFIG = \"'project-bunfig'\"\n"
	if err := os.WriteFile(filepath.Join(projectPath, "bunfig.toml"), []byte(bunfig), 0o644); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(t.TempDir(), "compile")
	target := "bun-" + runtime.GOOS + "-" + bunArch(runtime.GOARCH)

	files, errs, err := RunCompile(bunBin, projectPath, outputPath, "./src/main.ts", []string{target})
	if err != nil || len(errs) > 0 {
		t.Fatalf("RunCompile: err=%v errors=%v", err, errs)
	}
	if len(files) != 1 {
		t.Fatalf("files = %v, want one executable", files)
	}
	out, err := stdexec.Command(files[0]).Output()
	if err != nil {
		t.Fatalf("run %s: %v", files[0], err)
	}
	if got := strings.TrimSpace(string(out)); got != "project-bunfig" {
		t.Errorf("the executable printed %q, want the define of the project's bunfig.toml", got)
	}
	entries, err := os.ReadDir(projectPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "src" && e.Name() != "bunfig.toml" {
			t.Errorf("the compile left %q in the project", e.Name())
		}
	}
}

// TestCompileScriptIsTheApplicationCopy guards the one compile of
// putnami build and putnami-build: compileScript is the bytes of the compile
// script of @putnami/application.
func TestCompileScriptIsTheApplicationCopy(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compiled-react-values", "putnami-build-runs-the-application-compile-script")
	source := filepath.Join("..", "..", "..", "framework", "application", "src", "build", compileScriptName)
	want, err := os.ReadFile(source)
	if err != nil {
		t.Skipf("the application compile script is not in this checkout: %v", err)
	}
	if !bytes.Equal(compileScript, want) {
		t.Errorf("internal/build/%s differs from %s: copy it", compileScriptName, filepath.ToSlash(source))
	}
}

// reactValuesProject is a project whose react is a CommonJS module that
// changes its own export when the entry calls patch(). An ES module that
// reads the export as a value prints the version; one that reads it through
// a getter prints "patched".
var reactValuesProject = map[string]string{
	"package.json":                    `{"name":"site","private":true}`,
	"node_modules/react/package.json": `{"name":"react","version":"19.0.0","main":"index.js"}`,
	"node_modules/react/index.js": "exports.version = '19.0.0';\n" +
		"exports.patch = function () { exports.version = 'patched'; };\n",
	"src/main.ts": "import { patch, version } from 'react';\npatch();\nconsole.log(version);\n",
}

// TestCompiledExecutableReadsReactExportsAsBunRunDoes compiles with the real
// Bun and runs the executable: it prints what `bun run` prints for the same
// entry, the React export as a value.
func TestCompiledExecutableReadsReactExportsAsBunRunDoes(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compiled-react-values", "the-executable-reads-react-exports-as-bun-run-does")
	if testing.Short() {
		t.Skip("compiles an executable")
	}
	bunBin, err := stdexec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "site")
	for rel, body := range reactValuesProject {
		path := filepath.Join(project, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := stdexec.Command(bunBin, "--no-install", "src/main.ts")
	run.Dir = project
	want, err := run.Output()
	if err != nil {
		t.Fatalf("bun run src/main.ts: %v", err)
	}
	if strings.TrimSpace(string(want)) != "19.0.0" {
		t.Fatalf("bun run printed %q, want the version as a value", want)
	}
	target := "bun-" + runtime.GOOS + "-" + bunArch(runtime.GOARCH)

	files, errs, err := RunCompile(bunBin, project, filepath.Join(t.TempDir(), "compile"), "./src/main.ts", []string{target})
	if err != nil || len(errs) > 0 || len(files) != 1 {
		t.Fatalf("RunCompile = %v, %v, %v; want one executable", files, errs, err)
	}
	executable := stdexec.Command(files[0])
	executable.Dir = t.TempDir()
	got, err := executable.Output()
	if err != nil {
		t.Fatalf("run %s: %v", files[0], err)
	}
	if string(got) != string(want) {
		t.Errorf("the executable printed %q, want %q as bun run prints", got, want)
	}
}
