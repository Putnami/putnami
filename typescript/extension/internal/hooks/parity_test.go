package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.putnami.dev/sdk/extension/exec"
)

// parityCorpus is the corpus the putnami-generate runner of @putnami/application
// replays too (test/bin/putnami-generate.test.ts): this loop and the runner
// report every case alike.
const parityCorpus = "../../../framework/application/test/fixtures/hook-runner-parity.json"

type parityHook struct {
	Name     string `json:"name"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exitCode"`
}

type parityCase struct {
	Name   string       `json:"name"`
	Hooks  []parityHook `json:"hooks"`
	Expect struct {
		Exports     map[string]string `json:"exports"`
		Assets      map[string]string `json:"assets"`
		Statuses    []string          `json:"statuses"`
		Unavailable []string          `json:"unavailable"`
		Error       string            `json:"error"`
	} `json:"expect"`
}

func TestRunHooksPreBuild_ReportsTheRunnerParityCorpus(t *testing.T) {
	data, err := os.ReadFile(parityCorpus)
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []parityCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) == 0 {
		t.Fatal("the corpus holds no case")
	}
	for _, c := range corpus.Cases {
		t.Run(c.Name, func(t *testing.T) {
			dir := t.TempDir()
			deps := map[string]string{}
			byRoot := map[string]parityHook{}
			for _, h := range c.Hooks {
				root := filepath.Join(dir, "node_modules", filepath.FromSlash(h.Name))
				if err := os.MkdirAll(root, 0o755); err != nil {
					t.Fatal(err)
				}
				manifest := `{"hooks":{"preBuild":{"kind":"command","command":"bun","args":["run","{extensionRoot}/bin/generate.ts"]}}}`
				if err := os.WriteFile(filepath.Join(root, "putnami.extension.json"), []byte(manifest), 0o644); err != nil {
					t.Fatal(err)
				}
				deps[h.Name] = "1.0.0"
				byRoot[root] = h
			}
			pkg, _ := json.Marshal(map[string]any{"name": "app", "dependencies": deps})
			if err := os.WriteFile(filepath.Join(dir, "package.json"), pkg, 0o644); err != nil {
				t.Fatal(err)
			}
			withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
				for root, h := range byRoot {
					if len(args) > 1 && args[1] == root+"/bin/generate.ts" {
						return &exec.Result{Success: h.ExitCode == 0, ExitCode: h.ExitCode, Stdout: h.Stdout, Stderr: h.Stderr}, nil
					}
				}
				return nil, fmt.Errorf("unexpected command %q", args)
			})

			result, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
			if c.Expect.Error != "" {
				if err == nil || err.Error() != c.Expect.Error {
					t.Fatalf("err = %v\nwant %s", err, c.Expect.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("RunHooks: %v", err)
			}
			if !reflect.DeepEqual(result.Exports, c.Expect.Exports) || !reflect.DeepEqual(result.Assets, c.Expect.Assets) {
				t.Errorf("exports %v, assets %v\nwant %v, %v", result.Exports, result.Assets, c.Expect.Exports, c.Expect.Assets)
			}
			if !reflect.DeepEqual(result.Statuses, c.Expect.Statuses) {
				t.Errorf("statuses %q, want %q", result.Statuses, c.Expect.Statuses)
			}
			got := result.Unavailable
			if got == nil {
				got = []string{}
			}
			if !reflect.DeepEqual(got, c.Expect.Unavailable) {
				t.Errorf("unavailable:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.Expect.Unavailable, "\n"))
			}
		})
	}
}
