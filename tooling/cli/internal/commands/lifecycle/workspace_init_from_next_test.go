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
