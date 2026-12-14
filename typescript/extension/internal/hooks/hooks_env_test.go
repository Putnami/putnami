package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/exec"
)

// A hook process, run by the Go loop or by the generate runner, sees
// NODE_ENV=development and none of the inherited variables that select a
// configuration environment or a deployment, whatever the caller's shell sets.
func TestAnInheritedNodeEnvDoesNotReachAHook(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-environment", "hooks-run-in-a-fixed-environment", "an-inherited-node-env-does-not-reach-a-hook")
	inherited := map[string]string{
		"NODE_ENV":    "production",
		"APP_ENV":     "prod",
		"ENV":         "staging",
		"K_SERVICE":   "x",
		"CONFIG_DATA": `{"port":1}`,
	}
	for name, value := range inherited {
		t.Setenv(name, value)
	}

	// run executes the options a call composed on a real process that
	// records its environment and answers summary.
	run := func(t *testing.T, summary string) (map[string]string, func(string, []string, ...exec.Option) (*exec.Result, error)) {
		envFile := filepath.Join(t.TempDir(), "env")
		seen := map[string]string{}
		return seen, func(_ string, _ []string, opts ...exec.Option) (*exec.Result, error) {
			result, err := exec.Run("/bin/sh", []string{"-c", `env > "$0"; printf '%s\n' "$1"`, envFile, summary}, opts...)
			if err != nil {
				return nil, err
			}
			data, readErr := os.ReadFile(envFile)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, line := range strings.Split(string(data), "\n") {
				if name, value, ok := strings.Cut(line, "="); ok {
					seen[name] = value
				}
			}
			return result, nil
		}
	}
	check := func(t *testing.T, seen map[string]string) {
		t.Helper()
		if seen["NODE_ENV"] != "development" {
			t.Errorf("NODE_ENV = %q, want development", seen["NODE_ENV"])
		}
		for name := range inherited {
			if name == "NODE_ENV" {
				continue
			}
			if value, ok := seen[name]; ok {
				t.Errorf("the hook process sees %s=%q", name, value)
			}
		}
	}

	t.Run("go loop", func(t *testing.T) {
		dir := t.TempDir()
		seen, fn := run(t, `{"type":"summary","data":{"exports":{}}}`)
		withMockExec(t, fn)
		h := discoveredHook{
			kind:          HookPreBuild,
			name:          "@test/ext",
			extensionRoot: dir,
			hook:          &hookDefinition{Kind: "command", Command: "bun", Args: []string{"generate.ts"}},
		}
		if _, _, _, err := invokeHook(dir, dir, "app", "build", "bun", h, false, nil, nil); err != nil {
			t.Fatalf("invokeHook: %v", err)
		}
		check(t, seen)
	})
	t.Run("generate runner", func(t *testing.T) {
		dir := t.TempDir()
		seen, fn := run(t, `{"v":1,"type":"summary","level":"info","message":"generate completed","data":{"protocol":1,"exports":{},"hookCount":0}}`)
		withMockExec(t, fn)
		if _, err := runThroughRunner(filepath.Join(dir, "runner.ts"), dir, dir, "app", "build", "bun", false, nil, nil); err != nil {
			t.Fatalf("runThroughRunner: %v", err)
		}
		check(t, seen)
	})
}
