package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

const initFromNextFeature = "cli/init-from-next"

func TestInitFromNextDeclaresTheNextExtensionAndItsAgentContent(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "init-from-next", "init-from-next-declares-the-extension-opts-into-its-content-and-syncs")
	dir := t.TempDir()
	stubWorkspaceInitStages(t, "", 0)
	t.Chdir(dir)
	// The app lies below the root, as in a pnpm or npm workspace.
	if err := os.MkdirAll(filepath.Join(dir, "apps/web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "apps/web/next.config.ts"), []byte("export default {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var installed []string
	installExtension = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ string) error {
		installed = append(installed, args...)
		return nil
	}
	var steps []string
	runInitAdoptJob = func(_ context.Context, _ string, _ *wsproto.Config, _ LifecycleEnv, from string, dry bool) error {
		if !dry {
			steps = append(steps, "adopt "+initSources[from].adoptJob)
		}
		return nil
	}
	var synced *wsproto.Config
	syncInitProjects = func(_ context.Context, _ string, cfg *wsproto.Config, _ LifecycleEnv) error {
		steps = append(steps, "sync")
		synced = cfg
		return nil
	}
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "next", "--workspace", "chatbot"}, LifecycleEnv{})
	})
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	var cfg initConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Extensions, []string{"@putnami/next"}) || len(cfg.Templates) != 0 {
		t.Errorf("workspace config = %s, want @putnami/next declared alone", data)
	}
	// The content is the extension's own: init opts into it once the
	// installed release is pinned, in its agent content phase.
	if got := initLanguageContent(initSources["next"].starter); !slices.Equal(got, []string{"@putnami/next"}) {
		t.Errorf("init --from next opts into %v, want @putnami/next", got)
	}
	if !strings.Contains(out, "Installing agent content") {
		t.Errorf("init ran no agent content phase:\n%s", out)
	}
	if !slices.Contains(installed, "@putnami/next") {
		t.Errorf("installed = %v, want @putnami/next", installed)
	}
	if synced == nil || !slices.Contains(synced.Extensions.Names(), "@putnami/next") {
		t.Errorf("projects sync ran on %+v", synced)
	}
	// The adoption task, which moves an app at the root under apps/<name>,
	// runs before the first sync.
	if len(steps) < 2 || steps[0] != "adopt next-adopt-root" || steps[1] != "sync" {
		t.Errorf("init ran %v, want the adoption task then the sync", steps)
	}
}

// The Putnami project a Next.js app moves to depends on the @putnami framework
// packages: init declares the Putnami registry for their scope, as the
// TypeScript starter does, so the install and upgrade --deps read every
// channel, canary included, there and not on npmjs.org, which carries only
// promoted releases.
func TestInitFromNextDeclaresThePutnamiNPMRegistry(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "init-from-next", "init-from-next-declares-the-putnami-npm-registry")
	dir := t.TempDir()
	stubWorkspaceInitStages(t, "", 0)
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "next.config.mjs"), []byte("export default {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	installExtension = func(context.Context, string, *wsproto.Config, []string, string) error { return nil }
	runInitAdoptJob = func(context.Context, string, *wsproto.Config, LifecycleEnv, string, bool) error { return nil }
	syncInitProjects = func(context.Context, string, *wsproto.Config, LifecycleEnv) error { return nil }
	if out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "next", "--workspace", "umami"}, LifecycleEnv{})
	}); err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	var npm struct {
		Scopes map[string]string `json:"scopes"`
	}
	raw := wsproto.Load(dir).Registries["npm"]
	if err := json.Unmarshal(raw, &npm); err != nil || len(npm.Scopes) != 1 || npm.Scopes["@putnami"] != "https://npm.putnami.dev" {
		t.Fatalf("registries.npm = %s (%v), want the @putnami scope on https://npm.putnami.dev", raw, err)
	}
}

// A workspace an earlier `init --from next` wrote declares no registry: a
// rerun previews the entry, --apply adds it and keeps every other member, and
// an entry the workspace declares keeps its value.
func TestInitFromNextApplyAddsAMissingPutnamiNPMRegistry(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "init-from-next", "init-from-next-declares-the-putnami-npm-registry")
	for _, tc := range []struct{ name, config, want string }{
		{name: "missing", config: `{"name":"umami","extensions":["@putnami/next"]}`, want: "https://npm.putnami.dev"},
		{name: "declared", config: `{"name":"umami","extensions":["@putnami/next"],"registries":{"npm":{"scopes":{"@putnami":"https://mirror.example"}}}}`, want: "https://mirror.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stubWorkspaceInitStages(t, "", 0)
			t.Chdir(dir)
			for path, content := range map[string]string{
				wsproto.WorkspaceConfigFilename: tc.config,
				"apps/web/next.config.mjs":      "export default {};\n",
			} {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			workspace.InvalidateLoadCache(dir)
			installExtension = func(context.Context, string, *wsproto.Config, []string, string) error { return nil }
			runInitAdoptJob = func(context.Context, string, *wsproto.Config, LifecycleEnv, string, bool) error { return nil }
			syncInitProjects = func(context.Context, string, *wsproto.Config, LifecycleEnv) error { return nil }
			previewInitSync = func(context.Context, string, *wsproto.Config, string, []string, []string, LifecycleEnv) error {
				return nil
			}

			preview, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), dir, []string{"--from", "next"}, LifecycleEnv{})
			})
			if err != nil {
				t.Fatalf("preview: %v\n%s", err, preview)
			}
			if got := strings.Contains(preview, "registries + npm"); got != (tc.name == "missing") {
				t.Errorf("preview names the registry entry = %v, want %v:\n%s", got, tc.name == "missing", preview)
			}
			if data, _ := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); string(data) != tc.config {
				t.Fatalf("the preview wrote the config:\n%s", data)
			}
			if out, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), dir, []string{"--from", "next", "--apply"}, LifecycleEnv{})
			}); err != nil {
				t.Fatalf("apply: %v\n%s", err, out)
			}
			workspace.InvalidateLoadCache(dir)
			cfg := wsproto.Load(dir)
			var npm struct {
				Scopes map[string]string `json:"scopes"`
			}
			if err := json.Unmarshal(cfg.Registries["npm"], &npm); err != nil || npm.Scopes["@putnami"] != tc.want {
				t.Fatalf("registries.npm = %s (%v), want @putnami on %s", cfg.Registries["npm"], err, tc.want)
			}
			if cfg.Name != "umami" || !slices.Contains(cfg.Extensions.Names(), "@putnami/next") {
				t.Fatalf("the apply lost a member: %+v", cfg)
			}
		})
	}
}

func TestABareInitProposesNoNextAdoptionForAnAppBelowTheRoot(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "init-from-next", "init-from-next-declares-the-extension-opts-into-its-content-and-syncs")
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "site"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "site/next.config.mjs"), []byte("export default {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// --from next accepts an app below the root; the detection a bare init
	// runs reads the root markers alone.
	if !holdsSource(dir, initSources["next"]) || holdsAny(dir, initSources["next"].markers) {
		t.Errorf("an app in site/ is not an adoption source for --from next alone")
	}
	// A directory whose own name reads as a pattern is no pattern.
	odd := filepath.Join(t.TempDir(), "ws[1]")
	if err := os.MkdirAll(filepath.Join(odd, "apps/web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(odd, "apps/web/next.config.ts"), []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !holdsSource(odd, initSources["next"]) {
		t.Errorf("an app under a directory named ws[1] is not found")
	}
}

func TestInitFromNextRefusesARepositoryWithoutANextConfig(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "init-from-next", "init-from-next-declares-the-extension-opts-into-its-content-and-syncs")
	dir := t.TempDir()
	t.Chdir(dir)
	err := WorkspaceInit(context.Background(), "", []string{"--from", "next"}, LifecycleEnv{})
	if err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), "next.config.js") {
		t.Fatalf("err = %v, want a usage error naming the Next.js configs", err)
	}
	if _, err := os.Stat(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); !os.IsNotExist(err) {
		t.Errorf("a refused init writes no workspace config: %v", err)
	}
}
