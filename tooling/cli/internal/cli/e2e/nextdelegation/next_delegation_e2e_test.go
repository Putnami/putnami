// Package nextdelegation drives a Next.js app through the real CLI with
// @putnami/next: the extension's runtime is built from this tree, the app is
// the chatbot fixture of the extension, and next and pnpm are stubs that log
// each run. These tests swap the process streams and the working directory,
// so they run in their own test binary.
package nextdelegation

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

func TestMain(m *testing.M) {
	abs, err := filepath.Abs("../../../../../..")
	if err != nil {
		panic(err)
	}
	repoRoot = abs
	os.Exit(clitest.Main(m))
}

// repoRoot is the root of this repository, absolute, since the CLI runs
// change the working directory.
var repoRoot string

const feature = "cli/init-from-next"

// buildRuntime builds the @putnami/next runtime from this tree, the way its
// prepare script does.
func buildRuntime(t *testing.T) string {
	t.Helper()
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the Next.js runtime is built with go, which is not on PATH: %v", err)
	}
	out := filepath.Join(t.TempDir(), "putnami-next")
	cmd := exec.Command(goBinary, "build", "-o", out, "./cmd/putnami-next")
	cmd.Dir = filepath.Join(repoRoot, "integrations/next")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "CGO_ENABLED=0")
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the Next.js runtime: %v\n%s", err, data)
	}
	return out
}

// nextWorkspace writes a workspace that loads @putnami/next from a local copy
// of its manifest, whose prepare copies runtime, with the chatbot fixture at
// apps/chatbot and a pnpm lockfile at the root.
func nextWorkspace(t *testing.T, runtime string) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"package.json", "next.config.ts"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, "integrations/next/testdata/chatbot", name))
		if err != nil {
			t.Fatal(err)
		}
		clitest.WriteFile(t, filepath.Join(root, "apps/chatbot", name), string(data))
	}
	clitest.WriteFile(t, filepath.Join(root, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\nnode_modules\n")
	clitest.WriteFile(t, filepath.Join(root, "putnami.workspace.json"), `{"name": "chat", "extensions": ["/next-extension"], "includes": []}`)
	writeExtension(t, root, runtime)
	return root
}

// writeExtension writes, under next-extension of the workspace at root, a
// local copy of the @putnami/next manifest whose prepare copies runtime.
func writeExtension(t *testing.T, root, runtime string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "integrations/next/putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	// The copy needs no Go toolchain lock, no @putnami/dev and no agent
	// content: its prepare copies the runtime this test built.
	delete(manifest, "extensionDependencies")
	delete(manifest, "agentContent")
	var rt map[string]json.RawMessage
	if err := json.Unmarshal(manifest["runtime"], &rt); err != nil {
		t.Fatal(err)
	}
	delete(rt, "toolchains")
	rt["prepare"] = json.RawMessage(`{"command": "{extensionRoot}/bin/prepare", "args": ["--output", "{runtimeOutput}"], "inputs": ["bin/prepare"]}`)
	if manifest["runtime"], err = json.Marshal(rt); err != nil {
		t.Fatal(err)
	}
	if data, err = json.MarshalIndent(manifest, "", "  "); err != nil {
		t.Fatal(err)
	}
	ext := filepath.Join(root, "next-extension")
	clitest.WriteFile(t, filepath.Join(ext, "putnami.extension.json"), string(data))
	prepare := filepath.Join(ext, "bin", "prepare")
	clitest.WriteFile(t, prepare, "#!/bin/sh\nset -e\nmkdir -p \"$2/compiled\"\ncp '"+runtime+"' \"$2/compiled/putnami-next\"\n")
	if err := os.Chmod(prepare, 0o755); err != nil {
		t.Fatal(err)
	}
}

// writeStub writes into dir an executable name that logs each call with its
// working directory to log, then runs body.
func writeStub(t *testing.T, dir, name, log, body string) {
	t.Helper()
	clitest.WriteFile(t, filepath.Join(dir, name), "#!/bin/sh\nset -e\necho \"$(pwd) "+name+" $*\" >> '"+log+"'\n"+body+"\n")
	if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestANextAppKeepsBuildingThroughItsOwnScripts(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, feature, "next-delegates-to-the-app-scripts", "a-next-app-builds-lints-and-tests-through-its-own-scripts-uncached")
	clitest.RequireShell(t)
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	log := filepath.Join(t.TempDir(), "calls.log")
	root := nextWorkspace(t, buildRuntime(t))
	bin := t.TempDir()
	writeStub(t, bin, "pnpm", log, "")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if code, out := clitest.RunGateArgs(t, root, "projects", "sync"); code != 0 {
		t.Fatalf("projects sync exit %d:\n%s", code, out)
	}
	clitest.InitGitRepo(t, root)
	if code, out := clitest.RunGateArgs(t, root, "lint,test"); code != 0 {
		t.Fatalf("lint,test exit %d:\n%s", code, out)
	}
	code, out := clitest.RunGateArgs(t, root, "build")
	if code != 0 {
		t.Fatalf("build exit %d:\n%s", code, out)
	}
	logged, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := filepath.EvalSymlinks(filepath.Join(root, "apps/chatbot"))
	var scripts []string
	for _, line := range strings.Split(strings.TrimSpace(string(logged)), "\n") {
		dir, call, _ := strings.Cut(line, " pnpm ")
		if call == "" {
			continue
		}
		if real, _ := filepath.EvalSymlinks(dir); real != app {
			t.Errorf("pnpm ran in %s, want the app's directory", dir)
		}
		scripts = append(scripts, call)
	}
	// The chatbot has a build and a test script and no lint script: lint
	// runs nothing.
	if strings.Join(scripts, ",") != "run test,run build" {
		t.Errorf("pnpm ran %v, want run build and run test\n%s", scripts, out)
	}
	// Next.js keeps its own cache: no key, so no lookup and nothing stored.
	clitest.RequireUncachedRun(t, root, "build", out)
}

func TestInitFromNextMovesARootAppUnderApps(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, feature, "init-from-next", "init-from-next-moves-a-root-app-under-apps-before-its-sync")
	clitest.RequireShell(t)
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	t.Setenv("PUTNAMI_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	root := nextWorkspace(t, buildRuntime(t))
	// The app sits at the repository root.
	for _, name := range []string{"package.json", "next.config.ts"} {
		if err := os.Rename(filepath.Join(root, "apps/chatbot", name), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(filepath.Join(root, "apps")); err != nil {
		t.Fatal(err)
	}
	clitest.WriteFile(t, filepath.Join(root, "app/page.tsx"), "export default function Page() { return null; }\n")
	// A pattern anchored at the root, which the app's .gitignore gets.
	clitest.WriteFile(t, filepath.Join(root, ".gitignore"), ".putnami\n.gen\nnode_modules\n/.next/\n")
	clitest.InitGitRepo(t, root)

	// A rerun without --apply reports the move and writes nothing.
	code, out := clitest.RunGateArgs(t, root, "init", "--from", "next")
	if code != 0 || !strings.Contains(out, "would move to apps/chatbot") {
		t.Fatalf("init --from next preview exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "package.json")); err != nil {
		t.Fatalf("the preview moved the app: %v", err)
	}
	code, out = clitest.RunGateArgs(t, root, "init", "--from", "next", "--apply")
	if code != 0 {
		t.Fatalf("init --from next --apply exit %d:\n%s", code, out)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml")); !strings.Contains(string(data), "packages:\n  - apps/chatbot\n") {
		t.Errorf("pnpm-workspace.yaml lists no apps/chatbot member: %q", data)
	}
	if !strings.Contains(out, "+ apps/chatbot") || !strings.Contains(out, "moved to apps/chatbot") {
		t.Errorf("init did not report the move and adopt apps/chatbot:\n%s", out)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "apps/chatbot/.gitignore")); !strings.Contains(string(data), "/.next/\n") {
		t.Errorf("apps/chatbot/.gitignore lacks the anchored pattern: %q", data)
	}
	// The app moved under apps/chatbot with the anchored patterns of the .gitignore; the lockfile and
	// the local extension stayed at the root.
	for _, rel := range []string{"apps/chatbot/package.json", "apps/chatbot/app/page.tsx", "apps/chatbot/putnami.json", "apps/chatbot/.gitignore", "pnpm-workspace.yaml", "pnpm-lock.yaml", "next-extension/putnami.extension.json"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s: %v\n%s", rel, err, out)
		}
	}
}
