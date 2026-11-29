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
// report every case alike. Its description gives the schema.
const parityCorpus = "../../../framework/application/test/fixtures/hook-runner-parity.json"

type parityHook struct {
	Name      string `json:"name"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exitCode"`
	Order     *int   `json:"order"`
	Manifest  string `json:"manifest"`
	Missing   bool   `json:"missing"`
	Link      bool   `json:"link"`
	SleepMs   int    `json:"sleepMs"`
	TimeoutMs int    `json:"timeoutMs"`
}

type parityCase struct {
	Name        string       `json:"name"`
	PackageJSON string       `json:"packageJson"`
	Hooks       []parityHook `json:"hooks"`
	Expect      struct {
		Exports             map[string]string         `json:"exports"`
		Assets              map[string]string         `json:"assets"`
		Statuses            []string                  `json:"statuses"`
		Unavailable         []string                  `json:"unavailable"`
		UnavailablePrefixes []string                  `json:"unavailablePrefixes"`
		Error               string                    `json:"error"`
		ErrorPrefix         string                    `json:"errorPrefix"`
		Order               []string                  `json:"order"`
		Context             map[string]map[string]any `json:"context"`
	} `json:"expect"`
}

// parityRoot is where a corpus hook's package lives, and the extension root
// the hook runs from.
func parityRoot(project string, h parityHook) string {
	if h.Link {
		return filepath.Join(project, "packages", filepath.Base(h.Name))
	}
	return filepath.Join(project, "node_modules", filepath.FromSlash(h.Name))
}

func parityExpand(text, project string, hooks []parityHook) string {
	for _, h := range hooks {
		text = strings.ReplaceAll(text, "{root:"+h.Name+"}", parityRoot(project, h))
	}
	return strings.ReplaceAll(text, "{project}", project)
}

func writeParityProject(t *testing.T, dir string, c parityCase) {
	t.Helper()
	deps := map[string]string{}
	for _, h := range c.Hooks {
		deps[h.Name] = "1.0.0"
		if h.Link {
			deps[h.Name] = "workspace:*"
		}
		if h.Missing {
			continue
		}
		root := parityRoot(dir, h)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := h.Manifest
		if manifest == "" {
			def := map[string]any{"command": "bun", "args": []string{"run", "{extensionRoot}/bin/generate.ts"}}
			if h.Order != nil {
				def["order"] = *h.Order
			}
			if h.TimeoutMs > 0 {
				def["timeoutMs"] = h.TimeoutMs
			}
			data, _ := json.Marshal(map[string]any{"hooks": map[string]any{"preBuild": def}})
			manifest = string(data)
		}
		if err := os.WriteFile(filepath.Join(root, "putnami.extension.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		if h.Link {
			link := filepath.Join(dir, "node_modules", filepath.FromSlash(h.Name))
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(root, link); err != nil {
				t.Fatal(err)
			}
		}
	}
	pkg := c.PackageJSON
	if pkg == "" {
		data, _ := json.Marshal(map[string]any{"name": "app", "dependencies": deps})
		pkg = string(data)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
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
			// Real paths, as discovery resolves a workspace: link (macOS
			// keeps temporary directories under a symlinked /var).
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			writeParityProject(t, dir, c)

			var order []string
			contexts := map[string]map[string]any{}
			withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
				for _, h := range c.Hooks {
					if len(args) < 2 || args[1] != parityRoot(dir, h)+"/bin/generate.ts" {
						continue
					}
					order = append(order, h.Name)
					var ctx map[string]any
					if raw, err := os.ReadFile(argAfterFlag(args, "--putnami-context")); err == nil {
						_ = json.Unmarshal(raw, &ctx)
					}
					contexts[h.Name] = ctx
					if h.SleepMs > h.TimeoutMs && h.TimeoutMs > 0 {
						// exec.Run kills the command at its timeout and
						// reports exit code -1 with what it had written.
						return &exec.Result{Success: false, ExitCode: -1}, nil
					}
					return &exec.Result{Success: h.ExitCode == 0, ExitCode: h.ExitCode, Stdout: h.Stdout, Stderr: h.Stderr}, nil
				}
				return nil, fmt.Errorf("unexpected command %q", args)
			})

			result, err := RunHooks(dir, dir, "app", HookPreBuild, "build", "bun", false, nil, nil)
			if c.Expect.Order != nil && !reflect.DeepEqual(append([]string{}, order...), c.Expect.Order) {
				t.Errorf("order %q, want %q", order, c.Expect.Order)
			}
			for hook, want := range c.Expect.Context {
				for key, value := range want {
					if s, ok := value.(string); ok {
						value = parityExpand(s, dir, c.Hooks)
					}
					if got := contexts[hook][key]; !reflect.DeepEqual(got, value) {
						t.Errorf("%s context %s = %v, want %v", hook, key, got, value)
					}
				}
			}
			if c.Expect.Error != "" || c.Expect.ErrorPrefix != "" {
				if err == nil {
					t.Fatalf("no error, want %q%q", c.Expect.Error, c.Expect.ErrorPrefix)
				}
				if want := parityExpand(c.Expect.Error, dir, c.Hooks); c.Expect.Error != "" && err.Error() != want {
					t.Fatalf("err = %v\nwant %s", err, want)
				}
				if !strings.HasPrefix(err.Error(), c.Expect.ErrorPrefix) {
					t.Fatalf("err = %v\nwant prefix %s", err, c.Expect.ErrorPrefix)
				}
				return
			}
			if err != nil {
				t.Fatalf("RunHooks: %v", err)
			}
			if !reflect.DeepEqual(result.Exports, c.Expect.Exports) || !reflect.DeepEqual(result.Assets, c.Expect.Assets) {
				t.Errorf("exports %v, assets %v\nwant %v, %v", result.Exports, result.Assets, c.Expect.Exports, c.Expect.Assets)
			}
			statuses := append([]string{}, result.Statuses...)
			if !reflect.DeepEqual(statuses, c.Expect.Statuses) {
				t.Errorf("statuses %q, want %q", statuses, c.Expect.Statuses)
			}
			got := append([]string{}, result.Unavailable...)
			if c.Expect.UnavailablePrefixes != nil {
				if len(got) != len(c.Expect.UnavailablePrefixes) {
					t.Fatalf("unavailable:\n%s\nwant prefixes:\n%s", strings.Join(got, "\n"), strings.Join(c.Expect.UnavailablePrefixes, "\n"))
				}
				for i, prefix := range c.Expect.UnavailablePrefixes {
					if !strings.HasPrefix(got[i], prefix) {
						t.Errorf("unavailable[%d] = %q, want prefix %q", i, got[i], prefix)
					}
				}
				return
			}
			if !reflect.DeepEqual(got, c.Expect.Unavailable) {
				t.Errorf("unavailable:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.Expect.Unavailable, "\n"))
			}
		})
	}
}

func argAfterFlag(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}
