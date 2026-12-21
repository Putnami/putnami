package build

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/exec"
)

// The pages that name where `putnami build` writes, by repository path.
var buildOutputPages = []string{
	"typescript/extension/doc/02-build.md",
	"typescript/doc/framework/00-extension/04-build-test-lint.md",
	"typescript/doc/framework/00-extension/06-publish-and-docker.md",
	"tooling/extension-sdk/doc/02-context.md",
}

// TestBuildDocsNameTheRealOutputPaths keeps the build docs on the paths the
// commands write: the command output directory the protocol names, and the
// host executable the compile step writes into it. A page that names the
// output layout of an earlier release fails.
func TestBuildDocsNameTheRealOutputPaths(t *testing.T) {
	root := repositoryRoot(t)
	read := func(rel string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	for _, rel := range buildOutputPages {
		page := read(rel)
		for _, stale := range []string{".putnami/projects/", "latest/output", "`output/"} {
			if strings.Contains(page, stale) {
				t.Errorf("%s names %q, a path no command writes; the command output directory is %s",
					rel, stale, wsproto.CommandOutputRel("<project path>", "build"))
			}
		}
	}

	page := read("typescript/extension/doc/02-build.md")
	for _, want := range []string{
		"`" + wsproto.CommandOutputRel("<project path>", "build") + "/`",
		"`" + wsproto.CommandOutputRel("<project path>", "<command>") + "/`",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("doc/02-build.md does not name the command output directory %s", want)
		}
	}

	// The worked example: project `web` at `web/`, built on a Linux x64 host.
	host, err := HostCompileTarget("linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	executable := wsproto.CommandOutputRel("web", "build") + "/compile/" +
		resolveCompileOutputFileName("serve.bundled.ts", host)
	if !strings.Contains(page, executable) {
		t.Errorf("doc/02-build.md does not start the executable the compile step writes, %s", executable)
	}
}

// resolveCompileOutputFileName is the file name resolveCompileOutputFile
// gives an entrypoint's executable for a target.
func resolveCompileOutputFileName(entrypoint, target string) string {
	return filepath.Base(resolveCompileOutputFile("compile", entrypoint, target))
}

// TestAnUnboundCompileWritesTheDocumentedExecutable runs the compile step of a
// web application on a Linux x64 host, its bundled serve entry into the
// command output directory of project `web`, and checks that it writes the
// one file the docs and the template guidance tell a start script to run.
func TestAnUnboundCompileWritesTheDocumentedExecutable(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "web")
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		if slices.Equal(args, []string{"--version"}) {
			return &exec.Result{Success: true, Stdout: "1.4.5\n"}, nil
		}
		for i, a := range args {
			if a == "--outfile" && i+1 < len(args) {
				if err := os.MkdirAll(filepath.Dir(args[i+1]), 0o755); err != nil {
					return nil, err
				}
				if err := os.WriteFile(args[i+1], []byte("binary"), 0o755); err != nil {
					return nil, err
				}
			}
		}
		return &exec.Result{Success: true, ExitCode: 0}, nil
	})

	targets, err := ResolveCompileTargets(CompileTargetRequest{HostOS: "linux", HostArch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	outputDir := filepath.Join(wsproto.CommandOutputDir(root, "web", "build"), "compile")
	files, compileErrors, err := RunCompile("bun", project, outputDir, ".gen/src/serve.bundled.ts", targets, false)
	if err != nil || len(compileErrors) != 0 {
		t.Fatalf("RunCompile: %v %v", err, compileErrors)
	}
	want := filepath.Join(root, filepath.FromSlash(".putnami/out/web/~build/compile/serve.bundled-linux-x64"))
	if len(files) != 1 || files[0] != want {
		t.Fatalf("compiled %v, want the one executable %s", files, want)
	}
	entries, err := os.ReadDir(outputDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{"serve.bundled-linux-x64"}) {
		t.Errorf("the compile directory holds %v, want serve.bundled-linux-x64 alone", names)
	}
}
