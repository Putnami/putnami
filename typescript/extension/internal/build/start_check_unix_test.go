//go:build unix

package build

import (
	"context"
	"os"
	stdexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

// compileStartCheckService compiles a service whose src/main.ts imports
// src/startup.ts, which calls lib/v4 when it loads, and names src/later.ts,
// which imports lib, through import(): the minimal case of the bundle of a
// Bun older than 1.5.0 evaluating a package out of order. With crash, its
// start path also throws "is not a constructor" on any Bun. It answers the
// executable.
func compileStartCheckService(t *testing.T, bun string, splitting, crash bool) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "api")
	files := map[string]string{
		"package.json": `{"name":"api","private":true,"main":"src/main.ts"}`,
		"src/main.ts": "import { application, http } from '@putnami/application';\n" +
			"import { started } from './startup';\n" +
			"export const loadLater = () => import('./later');\n" +
			"export const app = () => (started ? application().use(http()) : application());\n",
		"src/startup.ts":                "import * as v4 from 'lib/v4';\nexport const started = v4.lazy(() => 1);\n",
		"src/later.ts":                  "import { lazy } from 'lib';\nexport const later = lazy(() => 2);\n",
		"node_modules/lib/package.json": `{"name":"lib","type":"module","exports":{".":"./index.js","./v4":"./v4/index.js"},"sideEffects":false}`,
		"node_modules/lib/v4/schemas.js": "export function lazy(getter) { return new Lazy(getter); }\n" +
			"export const Lazy = /* @__PURE__ */ (() => class Lazy { constructor(g) { this.g = g; } })();\n",
		"node_modules/lib/v4/external.js": "export * from './schemas.js';\n",
		"node_modules/lib/v4/index.js":    "export * from './external.js';\n",
		"node_modules/lib/index.js":       "export * from './v4/external.js';\n",
	}
	if crash {
		// A start path that fails as a package evaluated out of order fails, whatever the Bun.
		files["src/startup.ts"] += "const Missing = Reflect.get(globalThis, 'NoSuchClass');\nexport const crashed = new Missing();\n"
	}
	for rel, body := range files {
		path := filepath.Join(project, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linkFrameworkPackages(t, filepath.Join(project, "node_modules"))
	manifest := writeCapabilityActivationManifest(t, project, `{"protocolVersion":1,"project":"api"}`)
	entry, err := GenerateBundledServe(project, manifest, nil)
	if err != nil || entry == "" {
		t.Fatalf("GenerateBundledServe = %q, %v; want an entry", entry, err)
	}
	if !StartsBundledServe(project, entry) {
		t.Fatalf("StartsBundledServe(%q) = false; want the bundled serve entry", entry)
	}
	target, err := HostCompileTarget(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	executables, failures, err := RunCompile(bun, project, filepath.Join(root, "out"), entry, []string{target}, splitting)
	if err != nil || len(failures) > 0 || len(executables) != 1 {
		t.Fatalf("RunCompile = %v, %v, %v; want one executable", executables, failures, err)
	}
	return executables[0]
}

// TestACompiledExecutableThatCrashesAtStartFailsTheBuild starts an executable
// once: one whose start path throws "is not a constructor" while its modules
// evaluate, as a package that a Bun older than 1.5.0 evaluates out of order
// does, fails the check, which names the error and compileSplitting; the
// split executable of the minimal case reaches its start guard, which exits
// before it listens.
func TestACompiledExecutableThatCrashesAtStartFailsTheBuild(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "a-compiled-executable-that-crashes-at-start-fails-the-build")
	if testing.Short() {
		t.Skip("compiles an executable")
	}
	bun, err := stdexec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}

	_, err = CheckCompiledStart(compileStartCheckService(t, bun, false, true))
	if err == nil {
		t.Fatal("CheckCompiledStart passed an executable that crashes at start")
	}
	for _, want := range []string{"is not a constructor", "compileSplitting", "compileStartCheck", startCheckDocs} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the start check failure does not name %q:\n%s", want, err)
		}
	}

	split := compileStartCheckService(t, bun, true, false)
	if warning, err := CheckCompiledStart(split); err != nil || warning != "" {
		t.Fatalf("CheckCompiledStart(split) = %q, %v; want a pass", warning, err)
	}
	// The guard itself exits: the check does not pass on its timeout.
	ctx, cancel := context.WithTimeout(context.Background(), startCheckTimeout/2)
	defer cancel()
	cmd := stdexec.CommandContext(ctx, split)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), StartCheckVariable+"=1")
	started := time.Now()
	if out, err := cmd.CombinedOutput(); err != nil || ctx.Err() != nil {
		t.Fatalf("the executable did not exit at its start guard after %s: %v\n%s", time.Since(started), err, out)
	}
}

// TestOnlyTheBundledServeEntryIsStarted keeps the check to the entry that
// carries the start guard: another entry, such as a tool's bin, may act on
// its arguments.
func TestOnlyTheBundledServeEntryIsStarted(t *testing.T) {
	project := t.TempDir()
	for entry, want := range map[string]bool{
		".gen/src/serve.bundled.ts":                         true,
		filepath.Join(project, ".gen/src/serve.bundled.ts"): true,
		"src/cli.ts": false,
		filepath.Join(project, "other/.gen/src/serve.bundled.ts"): false,
	} {
		if got := StartsBundledServe(project, entry); got != want {
			t.Errorf("StartsBundledServe(%q) = %v, want %v", entry, got, want)
		}
	}
}

// TestAStartCheckNamesTheCauseItSeesAndSkipsAnExecutableThisMachineCannotRun
// keeps the failure to what the output shows: an exit with no sign of a
// module evaluated out of order does not name compileSplitting, and a file
// this machine cannot execute is a skipped check, not a failed build.
func TestAStartCheckNamesTheCauseItSeesAndSkipsAnExecutableThisMachineCannotRun(t *testing.T) {
	dir := t.TempDir()
	exits := filepath.Join(dir, "exits")
	if err := os.WriteFile(exits, []byte("#!/bin/sh\necho 'DATABASE_URL is required' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	warning, err := CheckCompiledStart(exits)
	if err == nil || warning != "" {
		t.Fatalf("CheckCompiledStart(exits) = %q, %v; want a failure", warning, err)
	}
	if !strings.Contains(err.Error(), "DATABASE_URL is required") || strings.Contains(err.Error(), "compileSplitting") ||
		!strings.Contains(err.Error(), "compileStartCheck") {
		t.Errorf("the failure of an executable that reads an unset variable = %v", err)
	}

	foreign := filepath.Join(dir, "foreign")
	if err := os.WriteFile(foreign, []byte{0x7f, 'E', 'L', 'F', 0, 0, 0, 0}, 0o755); err != nil {
		t.Fatal(err)
	}
	warning, err = CheckCompiledStart(foreign)
	if err != nil || !strings.Contains(warning, "skipped") {
		t.Fatalf("CheckCompiledStart(foreign) = %q, %v; want a skipped check", warning, err)
	}
}
