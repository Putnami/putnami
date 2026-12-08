package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/typescript/extension/internal/project"
)

// writeRunnerProject writes a project that depends on @putnami/application
// and a second extension, both declaring a preBuild hook, and returns the path
// of the generate runner when withRunner ships it.
func writeRunnerProject(t *testing.T, dir string, withRunner bool) string {
	return writeRunnerProjectAt(t, dir, withRunner, 1)
}

// writeRunnerProjectAt is writeRunnerProject with the generate runner
// protocol @putnami/application declares (0 declares none).
func writeRunnerProjectAt(t *testing.T, dir string, withRunner bool, protocol int) string {
	t.Helper()
	manifest := `{"hooks":{"preBuild":{"kind":"command","command":"bun","args":["run","{extensionRoot}/bin/generate"]}}}`
	for _, dep := range []string{"@putnami/application", "@putnami/web"} {
		root := filepath.Join(dir, "node_modules", filepath.FromSlash(dep))
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "putnami.extension.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	appPkg := filepath.Join(dir, "node_modules", "@putnami", "application", "package.json")
	appManifest := `{"name":"@putnami/application","version":"0.5.0"}`
	if protocol != 0 {
		appManifest = fmt.Sprintf(`{"name":"@putnami/application","version":"0.5.0","putnami":{"generateRunnerProtocol":%d}}`, protocol)
	}
	if err := os.WriteFile(appPkg, []byte(appManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := `{"name":"app","dependencies":{"@putnami/application":"1.0.0","@putnami/web":"1.0.0"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := filepath.Join(dir, "node_modules", "@putnami", "application", "bin", "putnami-generate.ts")
	if withRunner {
		if err := os.WriteFile(runner, []byte("// runner\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return runner
}

func TestRunHooksPreBuild_RunsTheHooksThroughTheRunner(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "pre-build-hooks-run-through-the-framework-runner", "hooks-run-through-the-framework-runner")
	dir := t.TempDir()
	runner := writeRunnerProject(t, dir, true)

	var calls [][]string
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		calls = append(calls, append([]string{name}, args...))
		return &exec.Result{Success: true, Stdout: strings.Join([]string{
			`{"v":1,"type":"log","level":"info","message":"from web"}`,
			`{"v":1,"type":"summary","level":"info","message":"generate completed","data":{"protocol":1,"exports":{"loader":"/p/loader.ts"},"assets":{"public/a.js":"/p/a.js"},"hookCount":2,"statuses":["","fresh"],"unavailable":["hook @putnami/web reported its routes unavailable: no entry"]}}`,
		}, "\n") + "\n"}, nil
	})

	var logs []string
	result, err := RunHooks(dir, dir, "app", HookPreBuild, "serve", "/bin/bun", true, nil, func(level, message string) {
		logs = append(logs, level+":"+message)
	})
	if err != nil {
		t.Fatalf("RunHooks: %v", err)
	}

	// One call, the runner's: the Go loop, which hands each hook a
	// --putnami-context file, never runs.
	want := []string{"/bin/bun", "run", runner, "--hooks-only", "--jsonl", "--project", dir, "--mode", "serve", "--debug"}
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("exec calls = %q, want one call %q", calls, want)
	}
	if slices.Contains(calls[0], "--putnami-context") {
		t.Fatalf("the Go loop ran a hook: %q", calls[0])
	}
	if result.Exports["loader"] != "/p/loader.ts" || result.Assets["public/a.js"] != "/p/a.js" {
		t.Errorf("result = %+v, want the runner's exports and assets", result)
	}
	if result.HookCount != 2 || !slices.Equal(result.Statuses, []string{"", "fresh"}) {
		t.Errorf("hook count %d, statuses %q, want 2 and the runner's statuses", result.HookCount, result.Statuses)
	}
	if len(result.Unavailable) != 1 || !strings.Contains(result.Unavailable[0], "no entry") {
		t.Errorf("unavailable = %q, want the runner's cause", result.Unavailable)
	}
	if !slices.Equal(logs, []string{"info:from web"}) {
		t.Errorf("logs = %q, want the hook's log forwarded", logs)
	}
}

func TestRunHooksPreBuild_ReportsTheFailedHookTheRunnerNames(t *testing.T) {
	dir := t.TempDir()
	writeRunnerProject(t, dir, true)
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 1, Stdout: `{"v":1,"type":"error","level":"error","message":"hook @putnami/web: hook exited with code 1: boom"}` + "\n"}, nil
	})

	_, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
	if err == nil || err.Error() != "hook @putnami/web: hook exited with code 1: boom" {
		t.Fatalf("err = %v, want the runner's hook error as RunHooks words it", err)
	}
}

func TestRunHooksPreBuild_RunnerWithoutSummaryFails(t *testing.T) {
	dir := t.TempDir()
	writeRunnerProject(t, dir, true)
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: true, Stdout: `{"v":1,"type":"summary","data":{"protocol":1,"exports":{}}}` + "\n"}, nil
	})

	_, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no hookCount") {
		t.Fatalf("err = %v, want a summary without hookCount refused", err)
	}

	for stdout, want := range map[string]string{
		`{"v":1,"type":"summary","data":{"protocol":2,"hookCount":0}}`: "reports protocol 2, and this extension reads protocol 1",
		`{"v":1,"type":"summary","data":{"hookCount":0}}`:              "reports protocol none, and this extension reads protocol 1",
	} {
		withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
			return &exec.Result{Success: true, Stdout: stdout + "\n"}, nil
		})
		if _, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}

	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: true}, nil
	})
	if _, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil); err == nil || !strings.Contains(err.Error(), "emitted no summary event") {
		t.Fatalf("err = %v, want a runner without summary refused", err)
	}

	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		return &exec.Result{Success: false, ExitCode: 2, Stderr: "usage"}, nil
	})
	_, err = RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "exited with code 2: usage") {
		t.Fatalf("err = %v, want the runner's exit code and stderr", err)
	}
}

func TestRunHooksPreBuild_AFrameworkWithoutTheRunnerRunsEachHook(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "pre-build-hooks-run-through-the-framework-runner", "an-unread-runner-protocol-runs-each-hook")
	dir := t.TempDir()
	writeRunnerProject(t, dir, false)

	var calls int
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		calls++
		if slices.Contains(args, "--hooks-only") {
			t.Fatalf("ran the runner, which the framework does not ship: %q", args)
		}
		return &exec.Result{Success: true, Stdout: `{"type":"summary","data":{"httpRoutes":{"v":1,"state":"complete"}}}` + "\n"}, nil
	})

	var logs []string
	result, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, func(level, message string) {
		logs = append(logs, level+": "+message)
	})
	if err != nil {
		t.Fatalf("RunHooks: %v", err)
	}
	if calls != 2 || result.HookCount != 2 {
		t.Fatalf("calls %d, hook count %d, want each of the 2 hooks run", calls, result.HookCount)
	}
	want := "warn: @putnami/application 0.5.0 declares generate runner protocol 1 but ships no putnami-generate bin: the CLI runs the 2 preBuild hook(s) one by one instead of through putnami-generate; " +
		"install @putnami/application and @putnami/typescript from one release to run them as a project without the CLI runs them"
	if !slices.Equal(logs, []string{want}) {
		t.Fatalf("logs = %q, want the one fallback notice %q", logs, want)
	}
}

func TestRunHooksPreBuild_HookConfigKeepsTheGoLoop(t *testing.T) {
	dir := t.TempDir()
	writeRunnerProject(t, dir, true)
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		if slices.Contains(args, "--hooks-only") {
			t.Fatalf("the runner cannot forward a hook config: %q", args)
		}
		return &exec.Result{Success: true, Stdout: `{"type":"summary","data":{"httpRoutes":{"v":1,"state":"complete"}}}` + "\n"}, nil
	})
	if _, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, map[string]any{"k": "v"}, nil); err != nil {
		t.Fatalf("RunHooks: %v", err)
	}
}

func TestLocateRunner_FindsTheFrameworkAHookPackageResolves(t *testing.T) {
	dir := t.TempDir()
	web := filepath.Join(dir, "pkgs", "web")
	app := filepath.Join(dir, "node_modules", "@putnami", "application")
	runner := filepath.Join(app, "bin", "putnami-generate.ts")
	if err := os.MkdirAll(filepath.Dir(runner), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runner, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "package.json"), []byte(`{"putnami":{"generateRunnerProtocol":1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// From web's directory, Node resolves @putnami/application up the tree.
	if got, _ := locateRunner([]discoveredHook{{name: "@putnami/web", extensionRoot: web}}); got != runner {
		t.Fatalf("locateRunner = %q, want %q", got, runner)
	}
	// A copy no hook package reaches is not considered.
	if got, candidate := locateRunner(nil); got != "" || candidate != nil {
		t.Fatalf("locateRunner without hooks = %q, %+v, want none", got, candidate)
	}
}

func TestRunHooksPreBuild_AnotherRunnerProtocolRunsTheGoLoopBeforeAnyHook(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "pre-build-hooks-run-through-the-framework-runner", "an-unread-runner-protocol-runs-each-hook")
	for _, protocol := range []int{0, 2} {
		dir := t.TempDir()
		writeRunnerProjectAt(t, dir, true, protocol)
		var calls int
		withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
			calls++
			if slices.Contains(args, "--hooks-only") {
				t.Fatalf("protocol %d: started the runner: %q", protocol, args)
			}
			return &exec.Result{Success: true, Stdout: `{"type":"summary","data":{"httpRoutes":{"v":1,"state":"complete"}}}` + "\n"}, nil
		})
		var logs []string
		if _, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, func(level, message string) {
			logs = append(logs, message)
		}); err != nil {
			t.Fatalf("protocol %d: RunHooks: %v", protocol, err)
		}
		if calls != 2 {
			t.Fatalf("protocol %d: %d calls, want each hook run by the Go loop", protocol, calls)
		}
		want := map[int]string{
			0: "@putnami/application 0.5.0 declares no generate runner protocol:",
			2: "@putnami/application 0.5.0 declares generate runner protocol 2, and this extension reads protocol 1:",
		}[protocol]
		if len(logs) != 1 || !strings.HasPrefix(logs[0], want) {
			t.Fatalf("protocol %d: logs = %q, want one notice starting %q", protocol, logs, want)
		}
	}
}

func TestRunnerTimeout_SumsTheHookTimeouts(t *testing.T) {
	got := runnerTimeout([]discoveredHook{
		{hook: &hookDefinition{TimeoutMs: 1000}},
		{hook: &hookDefinition{}},
	})
	if want := runnerSlack + 2*runnerPipeWaitDelay + time.Second + defaultHookTimeout; got != want {
		t.Fatalf("runnerTimeout = %v, want %v", got, want)
	}
}

func TestRunHooksPreBuild_RunsThePublishedRunnerItsBinNames(t *testing.T) {
	dir := t.TempDir()
	source := writeRunnerProject(t, dir, false)
	// The npm packager rewrites bin entries and files from .ts to .js.
	app := filepath.Join(dir, "node_modules", "@putnami", "application")
	published := filepath.Join(app, "bin", "putnami-generate.js")
	if err := os.WriteFile(published, []byte("// runner\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"@putnami/application","version":"0.6.0","bin":{"putnami-generate":"./bin/putnami-generate.js","putnami-application-generate":"./bin/generate.js"},"putnami":{"generateRunnerProtocol":1}}`
	if err := os.WriteFile(filepath.Join(app, "package.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("the published layout holds %s", source)
	}

	var calls [][]string
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		calls = append(calls, args)
		return &exec.Result{Success: true, Stdout: `{"v":1,"type":"summary","data":{"protocol":1,"hookCount":2}}` + "\n"}, nil
	})
	var logs []string
	if _, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, func(level, message string) {
		logs = append(logs, message)
	}); err != nil {
		t.Fatalf("RunHooks: %v", err)
	}
	if len(calls) != 1 || len(calls[0]) < 2 || calls[0][1] != published {
		t.Fatalf("calls = %q, want one run of %s", calls, published)
	}
	if len(logs) != 0 {
		t.Fatalf("logs = %q, want no fallback notice", logs)
	}
}

func TestRunnerFile_RefusesABinOutsideThePackage(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "pkg")
	pkg := &project.PackageJSON{Bin: json.RawMessage(`{"putnami-generate":"../elsewhere.js"}`)}
	if err := os.WriteFile(filepath.Join(base, "elsewhere.js"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := runnerFile(dir, pkg); got != "" {
		t.Fatalf("runnerFile = %q, want none outside the package", got)
	}
}
