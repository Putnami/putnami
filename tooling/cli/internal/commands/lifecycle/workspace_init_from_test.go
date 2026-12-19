package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/jsonutil"
)

const initFromFeature = "cli/init-from-a-monorepo-tool"

func TestInitFromPantsDeclaresThePantsExtensionAndSyncsTheProjects(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-pants", "init-from-pants-declares-the-pants-extension-and-syncs-the-projects")
	assertInitFrom(t, "pants", "pants.toml", "@putnami/pants")
}

func TestInitFromBazelDeclaresTheBazelExtensionAndSyncsTheProjects(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-bazel", "init-from-bazel-declares-the-bazel-extension-and-syncs-the-projects")
	for _, marker := range []string{"MODULE.bazel", "WORKSPACE", "WORKSPACE.bazel"} {
		t.Run(marker, func(t *testing.T) {
			assertInitFrom(t, "bazel", marker, "@putnami/bazel")
		})
	}
}

// assertInitFrom runs putnami init --from tool in a directory that holds the
// marker, and checks that it declares and installs the extension alone, then
// synchronizes the projects.
func assertInitFrom(t *testing.T, tool, marker, extension string) {
	t.Helper()
	dir := t.TempDir()
	stubWorkspaceInitStages(t, "", 0)
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, marker), []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var installed []string
	installExtension = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ string) error {
		installed = append(installed, args...)
		return nil
	}
	origSync := syncInitProjects
	t.Cleanup(func() { syncInitProjects = origSync })
	var synced *wsproto.Config
	syncInitProjects = func(_ context.Context, root string, cfg *wsproto.Config, _ LifecycleEnv) error {
		if root != dir {
			t.Errorf("sync root = %s, want %s", root, dir)
		}
		synced = cfg
		return nil
	}

	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", tool, "--workspace", "shop"}, LifecycleEnv{})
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
	if !slices.Equal(cfg.Extensions, []string{extension}) || len(cfg.Templates) != 0 || len(cfg.Registries) != 0 {
		t.Errorf("workspace config = %s, want %s declared alone", data, extension)
	}
	if !slices.Equal(installed, []string{extension}) {
		t.Errorf("installed = %v, want %s", installed, extension)
	}
	if synced == nil || !slices.Contains(synced.Extensions.Names(), extension) {
		t.Errorf("projects sync ran on %+v, want the workspace that declares %s", synced, extension)
	}
	if !strings.Contains(out, "putnami lint,test,build --impacted") {
		t.Errorf("the summary names the next command:\n%s", out)
	}
}

func TestInitFromRefusesWhatItCannotAdopt(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-pants", "init-from-pants-declares-the-pants-extension-and-syncs-the-projects")
	spectest.Proves(t, initFromFeature, "init-from-bazel", "init-from-bazel-declares-the-bazel-extension-and-syncs-the-projects")
	for name, c := range map[string]struct {
		args      []string
		pantsTOML bool
		want      string
	}{
		"no pants.toml":   {[]string{"--from", "pants"}, false, "holds no pants.toml"},
		"no Bazel root":   {[]string{"--from", "bazel"}, true, "holds no MODULE.bazel, WORKSPACE, WORKSPACE.bazel"},
		"no tool":         {[]string{"--from"}, true, "--from needs a tool (choose: bazel, moon, next, nx, pants, rush, turbo)"},
		"an empty tool":   {[]string{"--from="}, true, "--from needs a tool (choose: bazel, moon, next, nx, pants, rush, turbo)"},
		"an unknown tool": {[]string{"--from", "gradle"}, true, `unknown --from tool "gradle" (choose: bazel, moon, next, nx, pants, rush, turbo)`},
		"a project":       {[]string{"--from", "pants", "--project", "web"}, true, "does not combine with --project"},
		"an extension":    {[]string{"--from", "pants", "--extension", "go"}, true, "does not combine with --project, --project-path, --template or --extension"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if c.pantsTOML {
				if err := os.WriteFile(filepath.Join(dir, "pants.toml"), []byte("[GLOBAL]\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			err := WorkspaceInit(context.Background(), "", c.args, LifecycleEnv{})
			if err == nil || !strings.Contains(err.Error(), c.want) || !errors.Is(err, protocolcli.ErrUsage) {
				t.Fatalf("err = %v, want a usage error with %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); !os.IsNotExist(err) {
				t.Errorf("a refused init writes no workspace config: %v", err)
			}
		})
	}
}

// stubInitFrom stubs the stages of an init --from run: the extension
// install, the sync, the preview and the terminal. It returns what they saw.
type initFromCalls struct {
	installed []string
	synced    *wsproto.Config
	previewed []string
	// declares are the extensions each preview was told --apply declares.
	declares [][]string
	// imports are the import lists each preview was given, nil for none.
	imports [][]string
	// removed are the extensions --apply removed from the lock and the disk.
	removed []string
	// moves makes the stubbed sync move a target: it declares
	// @putnami/typescript, as the import sync of Nx, Turborepo and Rush does.
	moves bool
}

func stubInitFrom(t *testing.T, terminal bool, answer string) *initFromCalls {
	t.Helper()
	stubWorkspaceInitStages(t, "", 0)
	calls := &initFromCalls{}
	installExtension = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ string) error {
		calls.installed = append(calls.installed, args...)
		return nil
	}
	origSync, origPreview, origTerminal, origInput, origRemove := syncInitProjects, previewInitSync, initIsTerminal, initPromptInput, removeInitExtension
	t.Cleanup(func() {
		syncInitProjects, previewInitSync, initIsTerminal, initPromptInput, removeInitExtension = origSync, origPreview, origTerminal, origInput, origRemove
	})
	removeInitExtension = func(_ string, cfg *wsproto.Config, name string) error {
		if cfg != nil && slices.Contains(cfg.Extensions.Names(), name) {
			t.Errorf("removed %s, which the config still declares", name)
		}
		calls.removed = append(calls.removed, name)
		return nil
	}
	syncInitProjects = func(_ context.Context, root string, cfg *wsproto.Config, _ LifecycleEnv) error {
		calls.synced = cfg
		if calls.moves {
			declareTypeScript(t, root)
		}
		return nil
	}
	previewInitSync = func(_ context.Context, _ string, _ *wsproto.Config, mode string, declares, imports []string, _ LifecycleEnv) error {
		calls.previewed = append(calls.previewed, mode)
		calls.declares = append(calls.declares, declares)
		calls.imports = append(calls.imports, imports)
		return nil
	}
	initIsTerminal = func() bool { return terminal }
	initPromptInput = strings.NewReader(answer)
	return calls
}

func nxRepository(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "nx.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readInitConfig(t *testing.T, dir string) initConfig {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	var cfg initConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestInitFromNxDeclaresTheNxExtensionRecordsTheModeAndSyncs(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-nx", "init-from-nx-declares-the-nx-extension-records-the-mode-and-syncs")
	for mode, want := range map[string][]string{
		// The import sync declares @putnami/typescript once a target moves
		// to it, and init installs it after the sync.
		"import":   {"@putnami/nx", "@putnami/typescript"},
		"delegate": {"@putnami/nx"},
	} {
		t.Run(mode, func(t *testing.T) {
			dir := nxRepository(t)
			calls := stubInitFrom(t, false, "")
			calls.moves = mode == "import"
			out, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), "", []string{"--from", "nx", "--mode", mode, "--workspace", "shop"}, LifecycleEnv{})
			})
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			cfg := readInitConfig(t, dir)
			if !slices.Equal(cfg.Extensions, want) || cfg.Options["@putnami/nx"].Mode != mode {
				t.Errorf("workspace config = %+v, want %v and the mode %s", cfg, want, mode)
			}
			if !slices.Equal(calls.installed, want) {
				t.Errorf("installed = %v, want %v", calls.installed, want)
			}
			if calls.synced == nil || !slices.Contains(calls.synced.Extensions.Names(), "@putnami/nx") {
				t.Errorf("projects sync ran on %+v", calls.synced)
			}
			if strings.Contains(out, "No task moves") {
				t.Errorf("a sync that moved a target notes that none moves:\n%s", out)
			}
		})
	}

	// An import that moves no target declares and installs the Nx extension
	// alone, and says that delegate mode gives the same result.
	dir := nxRepository(t)
	calls := stubInitFrom(t, false, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "nx", "--mode", "import", "--workspace", "shop"}, LifecycleEnv{})
	})
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	if cfg := readInitConfig(t, dir); !slices.Equal(cfg.Extensions, []string{"@putnami/nx"}) || !slices.Equal(calls.installed, []string{"@putnami/nx"}) {
		t.Errorf("extensions %v, installed %v, want the Nx extension alone", cfg.Extensions, calls.installed)
	}
	for _, want := range []string{"No task moves to a Putnami extension: every task keeps running through nx, and no language extension was installed.", "putnami init --from nx --mode delegate gives the same result."} {
		if !strings.Contains(out, want) {
			t.Errorf("init prints %q:\n%s", want, out)
		}
	}

	// Without nx.json, init refuses.
	t.Chdir(t.TempDir())
	if err := WorkspaceInit(context.Background(), "", []string{"--from", "nx"}, LifecycleEnv{}); err == nil || !strings.Contains(err.Error(), "holds no nx.json") || !errors.Is(err, protocolcli.ErrUsage) {
		t.Errorf("err = %v, want a usage error naming nx.json", err)
	}
}

func TestInitFromAsksTheModeWithImportPreselected(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-asks-the-mode", "init-from-asks-the-mode-with-import-preselected")
	for name, c := range map[string]struct {
		terminal bool
		answer   string
		args     []string
		want     string
		asked    bool
	}{
		"an empty answer imports":    {true, "\n", nil, "import", true},
		"2 delegates":                {true, "2\n", nil, "delegate", true},
		"a second try":               {true, "maybe\ndelegate\n", nil, "delegate", true},
		"no terminal imports":        {false, "", nil, "import", false},
		"--mode skips the question":  {true, "", []string{"--mode", "delegate"}, "delegate", false},
		"--mode= skips the question": {true, "", []string{"--mode=import"}, "import", false},
		"a closed input imports":     {true, "", nil, "import", true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := nxRepository(t)
			stubInitFrom(t, c.terminal, c.answer)
			out, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), "", append([]string{"--from", "nx"}, c.args...), LifecycleEnv{})
			})
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			if got := readInitConfig(t, dir).Options["@putnami/nx"].Mode; got != c.want {
				t.Errorf("mode = %v, want %s\n%s", got, c.want, out)
			}
			if asked := strings.Contains(out, "1) import"); asked != c.asked {
				t.Errorf("asked = %v, want %v\n%s", asked, c.asked, out)
			}
			if c.asked && !strings.Contains(out, "(default)") {
				t.Errorf("import is preselected:\n%s", out)
			}
		})
	}

	// Pants delegates without a question, and records no mode.
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "pants.toml"), []byte("[GLOBAL]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubInitFrom(t, true, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "pants"}, LifecycleEnv{})
	})
	if err != nil || strings.Contains(out, "1) import") || readInitConfig(t, dir).Options != nil {
		t.Errorf("pants: err %v, options %v\n%s", err, readInitConfig(t, dir).Options, out)
	}

	for name, c := range map[string]struct {
		args   []string
		marker string
		want   string
	}{
		"an unknown mode":      {[]string{"--from", "nx", "--mode", "mirror"}, "nx.json", `--mode "mirror": --from nx adopts in import or delegate`},
		"pants imports":        {[]string{"--from", "pants", "--mode", "import"}, "pants.toml", `--mode "import": --from pants adopts in delegate`},
		"--mode without from":  {[]string{"--mode", "import"}, "nx.json", "give --from <tool>"},
		"--apply without from": {[]string{"--apply"}, "nx.json", "give --from <tool>"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.WriteFile(filepath.Join(dir, c.marker), []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			err := WorkspaceInit(context.Background(), "", c.args, LifecycleEnv{})
			if err == nil || !strings.Contains(err.Error(), c.want) || !errors.Is(err, protocolcli.ErrUsage) {
				t.Fatalf("err = %v, want a usage error with %q", err, c.want)
			}
		})
	}
}

func TestInitFromRerunPreviewsAndWritesOnlyWithApply(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-rerun-shows-a-diff", "init-from-rerun-previews-and-writes-only-with-apply")
	dir := nxRepository(t)
	workspace := `{
  "name": "shop",
  "extensions": [
    "@putnami/nx",
    "@putnami/typescript"
  ],
  "includes": [],
  "options": {
    "@putnami/nx": {
      "mode": "import"
    }
  }
}
`
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(workspace), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without --mode, the recorded mode is previewed; nothing is asked.
	calls := stubInitFrom(t, true, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx"}, LifecycleEnv{})
	})
	if err != nil || !slices.Equal(calls.previewed, []string{"import"}) || calls.synced != nil || strings.Contains(out, "1) import") {
		t.Fatalf("err %v, previewed %v, synced %v\n%s", err, calls.previewed, calls.synced, out)
	}

	// Another mode is previewed with the change of the workspace option, and
	// nothing is written.
	calls = stubInitFrom(t, false, "")
	out, err = captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--mode", "delegate"}, LifecycleEnv{})
	})
	if err != nil || !slices.Equal(calls.previewed, []string{"delegate"}) || calls.synced != nil || len(calls.installed) != 0 {
		t.Fatalf("err %v, calls %+v\n%s", err, calls, out)
	}
	if !strings.Contains(out, `options["@putnami/nx"].mode import → delegate`) || !strings.Contains(out, "putnami init --from nx --mode delegate --apply") {
		t.Errorf("the preview names the mode change and the command that applies it:\n%s", out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); string(data) != workspace {
		t.Errorf("a preview wrote %s", data)
	}

	// --apply records the mode, keeps the rest, and synchronizes.
	calls = stubInitFrom(t, false, "")
	out, err = captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--mode", "delegate", "--apply"}, LifecycleEnv{})
	})
	if err != nil || calls.synced == nil || len(calls.previewed) != 0 {
		t.Fatalf("err %v, calls %+v\n%s", err, calls, out)
	}
	// No putnami.json names @putnami/typescript any more: the extension the
	// import declared leaves.
	cfg := readInitConfig(t, dir)
	if cfg.Options["@putnami/nx"].Mode != "delegate" || !slices.Equal(cfg.Extensions, []string{"@putnami/nx"}) || cfg.Name != "shop" || !slices.Equal(calls.removed, []string{"@putnami/typescript"}) {
		t.Errorf("workspace config = %+v, removed %v", cfg, calls.removed)
	}

	// Back to import from a delegate-only workspace: the sync declares the
	// TypeScript extension once a target moves, and --apply installs it.
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(`{"name": "shop", "extensions": ["@putnami/nx"], "options": {"@putnami/nx": {"mode": "delegate"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	calls = stubInitFrom(t, false, "")
	calls.moves = true
	out, err = captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--mode", "import", "--apply"}, LifecycleEnv{})
	})
	if err != nil || !slices.Equal(calls.installed, []string{"@putnami/typescript"}) {
		t.Fatalf("err %v, installed %v\n%s", err, calls.installed, out)
	}
	if cfg := readInitConfig(t, dir); !slices.Equal(cfg.Extensions, []string{"@putnami/nx", "@putnami/typescript"}) || cfg.Options["@putnami/nx"].Mode != "import" {
		t.Errorf("workspace config = %+v", cfg)
	}
}

func TestInitFromPreviewDeclaresNoLanguageExtensionBeforeTheSync(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-rerun-shows-a-diff", "init-from-rerun-previews-and-writes-only-with-apply")
	dir := nxRepository(t)
	delegateOnly := `{"name": "shop", "extensions": ["@putnami/nx"], "options": {"@putnami/nx": {"mode": "delegate"}}}`
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(delegateOnly), 0o644); err != nil {
		t.Fatal(err)
	}

	// A switch to import previews the sync with no extension declared
	// beforehand: the sync itself declares @putnami/typescript once a target
	// moves, and its preview shows it. Nothing is written.
	calls := stubInitFrom(t, false, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--mode", "import"}, LifecycleEnv{})
	})
	if err != nil || !slices.Equal(calls.previewed, []string{"import"}) || len(calls.declares) != 1 || len(calls.declares[0]) != 0 {
		t.Fatalf("err %v, previewed %v with %v\n%s", err, calls.previewed, calls.declares, out)
	}
	if strings.Contains(out, "extensions + @putnami/typescript") {
		t.Errorf("init declares @putnami/typescript before the sync:\n%s", out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); string(data) != delegateOnly {
		t.Errorf("a preview wrote %s", data)
	}

	// The preview's sync tasks receive the extensions --apply declares as a
	// parameter beside the mode.
	want := map[string]any{"dryRun": true, "mode": "import", "declaredExtensions": []string{"@putnami/nx"}}
	if got := initPreviewParams("import", []string{"@putnami/nx"}, nil); !reflect.DeepEqual(got, want) {
		t.Errorf("preview params = %v, want %v", got, want)
	}
	if got := initPreviewParams("delegate", nil, nil); !reflect.DeepEqual(got, map[string]any{"dryRun": true, "mode": "delegate"}) {
		t.Errorf("a preview that declares nothing passes no extension: %v", got)
	}

	// --apply records the mode, and the sync declares the extension a moved
	// target runs.
	calls = stubInitFrom(t, false, "")
	calls.moves = true
	if out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--mode", "import", "--apply"}, LifecycleEnv{})
	}); err != nil || calls.synced == nil || !slices.Contains(calls.synced.Extensions.Names(), "@putnami/typescript") {
		t.Fatalf("err %v, synced %+v\n%s", err, calls.synced, out)
	}

	// A rerun previews with no extension to declare either.
	calls = stubInitFrom(t, false, "")
	if out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx"}, LifecycleEnv{})
	}); err != nil || len(calls.declares) != 1 || len(calls.declares[0]) != 0 {
		t.Fatalf("err %v, declares %v\n%s", err, calls.declares, out)
	}
}

func TestInitFromApplyKeepsTheObjectFormOfExtensions(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-rerun-shows-a-diff", "init-from-rerun-previews-and-writes-only-with-apply")
	dir := nxRepository(t)
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(`{"name": "shop", "extensions": {"@putnami/nx": "^0.4.0", "@putnami/go": ""}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	calls := stubInitFrom(t, false, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--mode", "import", "--apply"}, LifecycleEnv{})
	})
	if err != nil || len(calls.installed) != 0 {
		t.Fatalf("err %v, installed %v\n%s", err, calls.installed, out)
	}
	data, _ := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename))
	var doc struct {
		Extensions map[string]string `json:"extensions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("extensions lost their object form: %v\n%s", err, data)
	}
	if want := map[string]string{"@putnami/nx": "^0.4.0", "@putnami/go": ""}; !maps.Equal(doc.Extensions, want) {
		t.Errorf("extensions = %v, want %v", doc.Extensions, want)
	}
}

// declareTypeScript stands for an import sync that moves a target to
// @putnami/typescript: it declares the extension, keeping the config's order.
func declareTypeScript(t *testing.T, root string) {
	t.Helper()
	file := filepath.Join(root, wsproto.WorkspaceConfigFilename)
	doc, err := jsonutil.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := doc.Get("extensions")
	extensions, _ := value.([]any)
	if !slices.Contains(extensions, any("@putnami/typescript")) {
		doc.Set("extensions", append(extensions, "@putnami/typescript"))
	}
	if err := jsonutil.WriteFile(file, doc); err != nil {
		t.Fatal(err)
	}
}

func TestInitFromMoonDeclaresTheMoonExtensionAndSyncsTheProjects(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-moon", "init-from-moon-declares-the-moon-extension-and-syncs-the-projects")
	for mode, want := range map[string][]string{
		// The import sync declares the language extension the projects
		// need, and init installs it after the sync.
		"import":   {"@putnami/moon", "@putnami/typescript"},
		"delegate": {"@putnami/moon"},
	} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.MkdirAll(filepath.Join(dir, ".moon"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".moon/workspace.yml"), []byte("projects: ['apps/*']\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			calls := stubInitFrom(t, false, "")
			syncs := 0
			syncInitProjects = func(_ context.Context, root string, cfg *wsproto.Config, _ LifecycleEnv) error {
				syncs++
				calls.synced = cfg
				if readInitConfig(t, root).Options["@putnami/moon"].Mode == "import" {
					declareTypeScript(t, root)
				}
				return nil
			}
			out, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), "", []string{"--from", "moon", "--mode", mode, "--workspace", "shop"}, LifecycleEnv{})
			})
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			cfg := readInitConfig(t, dir)
			if !slices.Equal(cfg.Extensions, want) || cfg.Options["@putnami/moon"].Mode != mode {
				t.Errorf("workspace config = %+v, want %v and the mode %s", cfg, want, mode)
			}
			if !slices.Equal(calls.installed, want) {
				t.Errorf("installed = %v, want %v", calls.installed, want)
			}
			// A second sync lets the new extension's probe answer.
			if wantSyncs := len(want); syncs != wantSyncs {
				t.Errorf("projects sync ran %d times, want %d\n%s", syncs, wantSyncs, out)
			}
		})
	}

	// Without .moon/workspace.yml, init refuses.
	t.Chdir(t.TempDir())
	if err := WorkspaceInit(context.Background(), "", []string{"--from", "moon"}, LifecycleEnv{}); err == nil || !strings.Contains(err.Error(), "holds no .moon/workspace.yml") || !errors.Is(err, protocolcli.ErrUsage) {
		t.Errorf("err = %v, want a usage error naming .moon/workspace.yml", err)
	}
}

func TestInitFromTurboDeclaresTheTurboExtensionAndRecordsTheMode(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-turbo", "init-from-turbo-declares-the-turbo-extension-and-records-the-mode")
	for mode, want := range map[string][]string{
		// The import sync declares @putnami/typescript once a target moves
		// to it, and init installs it after the sync.
		"import":   {"@putnami/turbo", "@putnami/typescript"},
		"delegate": {"@putnami/turbo"},
	} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.WriteFile(filepath.Join(dir, "turbo.json"), []byte(`{"tasks": {"build": {}}}`), 0o644); err != nil {
				t.Fatal(err)
			}
			calls := stubInitFrom(t, false, "")
			calls.moves = mode == "import"
			out, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), "", []string{"--from", "turbo", "--mode", mode, "--workspace", "shop"}, LifecycleEnv{})
			})
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			cfg := readInitConfig(t, dir)
			if !slices.Equal(cfg.Extensions, want) || cfg.Options["@putnami/turbo"].Mode != mode {
				t.Errorf("workspace config = %+v, want %v and the mode %s", cfg, want, mode)
			}
			if !slices.Equal(calls.installed, want) {
				t.Errorf("installed = %v, want %v", calls.installed, want)
			}
			if calls.synced == nil || !slices.Contains(calls.synced.Extensions.Names(), "@putnami/turbo") {
				t.Errorf("projects sync ran on %+v", calls.synced)
			}
		})
	}

	// Without turbo.json, init refuses.
	t.Chdir(t.TempDir())
	if err := WorkspaceInit(context.Background(), "", []string{"--from", "turbo"}, LifecycleEnv{}); err == nil || !strings.Contains(err.Error(), "holds no turbo.json") || !errors.Is(err, protocolcli.ErrUsage) {
		t.Errorf("err = %v, want a usage error naming turbo.json", err)
	}
}

func TestInitFromRushDeclaresTheExtensionsOfTheModeAndSyncsTheProjects(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-rush", "init-from-rush-declares-the-extensions-of-the-mode-and-syncs-the-projects")
	for mode, want := range map[string][]string{
		// The import sync declares @putnami/typescript once a target moves
		// to it, and init installs it after the sync.
		"import":   {"@putnami/rush", "@putnami/typescript"},
		"delegate": {"@putnami/rush"},
	} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.WriteFile(filepath.Join(dir, "rush.json"), []byte(`{"projects": []}`), 0o644); err != nil {
				t.Fatal(err)
			}
			calls := stubInitFrom(t, false, "")
			calls.moves = mode == "import"
			out, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), "", []string{"--from", "rush", "--mode", mode, "--workspace", "shop"}, LifecycleEnv{})
			})
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			cfg := readInitConfig(t, dir)
			if !slices.Equal(cfg.Extensions, want) || cfg.Options["@putnami/rush"].Mode != mode {
				t.Errorf("workspace config = %+v, want %v and the mode %s", cfg, want, mode)
			}
			if !slices.Equal(calls.installed, want) {
				t.Errorf("installed = %v, want %v", calls.installed, want)
			}
			if calls.synced == nil || !slices.Contains(calls.synced.Extensions.Names(), "@putnami/rush") {
				t.Errorf("projects sync ran on %+v", calls.synced)
			}
		})
	}

	// Without a terminal, a Rush adoption imports.
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "rush.json"), []byte(`{"projects": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stubInitFrom(t, false, "")
	if _, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "rush"}, LifecycleEnv{})
	}); err != nil {
		t.Fatal(err)
	}
	if mode := readInitConfig(t, dir).Options["@putnami/rush"].Mode; mode != "import" {
		t.Errorf("mode without a terminal = %q, want import", mode)
	}

	// Without rush.json, init refuses.
	t.Chdir(t.TempDir())
	if err := WorkspaceInit(context.Background(), "", []string{"--from", "rush"}, LifecycleEnv{}); err == nil || !strings.Contains(err.Error(), "holds no rush.json") || !errors.Is(err, protocolcli.ErrUsage) {
		t.Errorf("err = %v, want a usage error naming rush.json", err)
	}
}

func TestInitFromImportAddsProjectsToTheListAndPreviewsWithoutApply(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-import-adds-projects", "init-from-import-adds-projects-to-the-list-and-previews-without-apply")

	// What --import cannot do is a usage error, and nothing is written.
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"without --from":      {[]string{"--import", "/packages/pricing"}, "--mode, --import and --apply adopt a monorepo tool"},
		"a tool without list": {[]string{"--from", "moon", "--import", "/packages/pricing"}, "--from moon keeps no import list"},
		"a delegate-only one": {[]string{"--from", "pants", "--import", "/packages/pricing"}, "--from pants keeps no import list"},
		"no path":             {[]string{"--from", "nx", "--import"}, "--import needs project paths"},
		"a flag after it":     {[]string{"--from", "nx", "--import", "--apply"}, "--import needs project paths"},
		"a flag as a path":    {[]string{"--from", "nx", "--import=--apply"}, `--import "--apply" names no project directory`},
		"a double star":       {[]string{"--from", "nx", "--import", "packages/**"}, `--import "packages/**" uses **, which matches within one path segment only`},
		"an empty path":       {[]string{"--from", "nx", "--import=/a,,/b"}, `--import "" names no project directory`},
		"a path outside":      {[]string{"--from", "nx", "--import", "../elsewhere"}, `--import "../elsewhere" names no project directory`},
		"a malformed glob":    {[]string{"--from", "nx", "--import", "packages/["}, `--import "packages/[" names no project directory`},
		"import mode":         {[]string{"--from", "nx", "--mode", "import", "--import", "/packages/pricing"}, "give --mode delegate"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := nxRepository(t)
			stubInitFrom(t, false, "")
			err := WorkspaceInit(context.Background(), "", c.args, LifecycleEnv{})
			if err == nil || !strings.Contains(err.Error(), c.want) || !errors.Is(err, protocolcli.ErrUsage) {
				t.Fatalf("err = %v, want a usage error with %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); !os.IsNotExist(err) {
				t.Errorf("a refused init writes no workspace config: %v", err)
			}
		})
	}

	// A delegated workspace that does not declare @putnami/typescript yet.
	dir := nxRepository(t)
	delegated := `{"name": "shop", "extensions": ["@putnami/nx"], "options": {"@putnami/nx": {"mode": "delegate"}}}`
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(delegated), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without --apply, the run previews the sync with the list it would
	// record, and writes nothing.
	calls := stubInitFrom(t, false, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--import", "/packages/pricing"}, LifecycleEnv{})
	})
	if err != nil || !slices.Equal(calls.previewed, []string{"delegate"}) || calls.synced != nil || len(calls.installed) != 0 {
		t.Fatalf("err %v, calls %+v\n%s", err, calls, out)
	}
	if !slices.Equal(calls.imports[0], []string{"/packages/pricing"}) || len(calls.declares[0]) != 0 {
		t.Errorf("the preview read imports %v and declares %v", calls.imports, calls.declares)
	}
	for _, want := range []string{
		`options["@putnami/nx"].import + /packages/pricing`,
		"putnami init --from nx --mode delegate --import /packages/pricing --apply",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the preview prints %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, ".mode") {
		t.Errorf("the preview names a mode change that does not happen:\n%s", out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); string(data) != delegated {
		t.Errorf("a preview wrote %s", data)
	}
	// The preview's sync tasks receive the list as their import parameter.
	if got := initPreviewParams("delegate", calls.declares[0], calls.imports[0]); !reflect.DeepEqual(got["import"], []string{"/packages/pricing"}) || got["mode"] != "delegate" {
		t.Errorf("preview params = %v, want the mode and the list", got)
	}

	// --apply records the list and synchronizes; the sync declares
	// @putnami/typescript for the target that moves, and init installs it.
	calls = stubInitFrom(t, false, "")
	calls.moves = true
	out, err = captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--import", "/packages/pricing", "--apply"}, LifecycleEnv{})
	})
	if err != nil || calls.synced == nil || !slices.Equal(calls.installed, []string{"@putnami/typescript"}) {
		t.Fatalf("err %v, calls %+v\n%s", err, calls, out)
	}
	cfg := readInitConfig(t, dir)
	if got := cfg.Options["@putnami/nx"]; got.Mode != "delegate" || !slices.Equal(got.Import, []string{"/packages/pricing"}) {
		t.Errorf("options = %+v", got)
	}
	if !slices.Equal(cfg.Extensions, []string{"@putnami/nx", "@putnami/typescript"}) {
		t.Errorf("extensions = %v", cfg.Extensions)
	}

	// An entry the list holds in another spelling adds nothing; a new one is
	// appended after the recorded ones.
	calls = stubInitFrom(t, false, "")
	out, err = captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--import=packages/pricing,apps/*", "--apply"}, LifecycleEnv{})
	})
	if err != nil || len(calls.installed) != 0 {
		t.Fatalf("err %v, calls %+v\n%s", err, calls, out)
	}
	if got := readInitConfig(t, dir).Options["@putnami/nx"].Import; !slices.Equal(got, []string{"/packages/pricing", "apps/*"}) {
		t.Errorf("import = %v, want the recorded entry then the new one", got)
	}
	if strings.Contains(out, "import + packages/pricing") || !strings.Contains(out, "import + apps/*") {
		t.Errorf("the run lists what it adds:\n%s", out)
	}

	// A rerun without --import previews with the recorded list.
	calls = stubInitFrom(t, false, "")
	if out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "nx"}, LifecycleEnv{})
	}); err != nil || len(calls.imports) != 1 || calls.imports[0] != nil {
		t.Fatalf("err %v, imports %v\n%s", err, calls.imports, out)
	}

	// A workspace in import mode refuses --import.
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(`{"name": "shop", "extensions": ["@putnami/nx", "@putnami/typescript"], "options": {"@putnami/nx": {"mode": "import"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stubInitFrom(t, false, "")
	if err := WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--import", "/packages/pricing"}, LifecycleEnv{}); err == nil || !strings.Contains(err.Error(), "adopts in import mode") || !errors.Is(err, protocolcli.ErrUsage) {
		t.Errorf("err = %v, want a usage error naming import mode", err)
	}

	// A new workspace from Turborepo: --import alone adopts in delegate
	// mode and records the list; the sync declares @putnami/typescript.
	turbo := t.TempDir()
	t.Chdir(turbo)
	if err := os.WriteFile(filepath.Join(turbo, "turbo.json"), []byte(`{"tasks": {"build": {}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	calls = stubInitFrom(t, true, "")
	calls.moves = true
	out, err = captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "turbo", "--import", "/packages/pricing", "--workspace", "shop"}, LifecycleEnv{})
	})
	if err != nil || strings.Contains(out, "1) import") {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	cfg = readInitConfig(t, turbo)
	if got := cfg.Options["@putnami/turbo"]; got.Mode != "delegate" || !slices.Equal(got.Import, []string{"/packages/pricing"}) {
		t.Errorf("options = %+v", got)
	}
	if want := []string{"@putnami/turbo", "@putnami/typescript"}; !slices.Equal(cfg.Extensions, want) || !slices.Equal(calls.installed, want) {
		t.Errorf("extensions %v, installed %v, want %v", cfg.Extensions, calls.installed, want)
	}
}

func TestALeaveOfImportRemovesTheExtensionsNoProjectNames(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-leaving-import-removes-its-extensions", "a-switch-to-delegate-removes-the-extensions-no-project-names")
	dir := t.TempDir()
	t.Chdir(dir)
	for file, content := range map[string]string{
		".moon/workspace.yml":           "projects: ['apps/*']\n",
		wsproto.WorkspaceConfigFilename: `{"name": "shop", "extensions": {"@putnami/moon": "", "@putnami/go": "", "@putnami/typescript": "^0.3.0"}, "options": {"@putnami/moon": {"mode": "import"}}}`,
		// After the sync, a project the team owns still runs Go.
		"tools/gen/putnami.json":      `{"extensions": ["@putnami/go"]}`,
		"node_modules/x/putnami.json": `{"extensions": ["@putnami/typescript"]}`,
		"apps/web/putnami.json":       `{"extensions": ["@putnami/moon"]}`,
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// The preview names each candidate, and writes nothing.
	calls := stubInitFrom(t, false, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "moon", "--mode", "delegate"}, LifecycleEnv{})
	})
	if err != nil || len(calls.removed) != 0 {
		t.Fatalf("err %v, removed %v\n%s", err, calls.removed, out)
	}
	for _, e := range []string{"@putnami/go", "@putnami/typescript"} {
		if !strings.Contains(out, "extensions - "+e+", unless a putnami.json still names it") {
			t.Errorf("the preview names %s:\n%s", e, out)
		}
	}

	calls = stubInitFrom(t, false, "")
	out, err = captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "moon", "--mode", "delegate", "--apply"}, LifecycleEnv{})
	})
	if err != nil {
		t.Fatalf("err %v\n%s", err, out)
	}
	if !slices.Equal(calls.removed, []string{"@putnami/typescript"}) || !strings.Contains(out, "@putnami/go stays declared") {
		t.Errorf("removed %v\n%s", calls.removed, out)
	}
	data, _ := os.ReadFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename))
	var doc struct {
		Extensions map[string]string `json:"extensions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || !maps.Equal(doc.Extensions, map[string]string{"@putnami/moon": "", "@putnami/go": ""}) {
		t.Errorf("extensions = %v (%v)\n%s", doc.Extensions, err, data)
	}

	// A workspace that records no mode imported: it leaves import too.
	calls = stubInitFrom(t, false, "")
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(`{"name": "shop", "extensions": ["@putnami/moon", "@putnami/typescript"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "moon", "--mode", "delegate", "--apply"}, LifecycleEnv{})
	}); err != nil || !slices.Equal(calls.removed, []string{"@putnami/typescript"}) {
		t.Errorf("a workspace that records no mode imported: err %v, removed %v", err, calls.removed)
	}
	if err := os.WriteFile(filepath.Join(dir, wsproto.WorkspaceConfigFilename), []byte(`{"name": "shop", "extensions": ["@putnami/moon", "@putnami/typescript"], "options": {"@putnami/moon": {"mode": "delegate"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	calls = stubInitFrom(t, false, "")
	if _, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), dir, []string{"--from", "moon", "--mode", "delegate", "--apply"}, LifecycleEnv{})
	}); err != nil || len(calls.removed) != 0 {
		t.Errorf("a workspace already delegated removes nothing: err %v, removed %v", err, calls.removed)
	}
}

func TestNamedExtensionsResolvesAPathEntryByItsManifest(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-leaving-import-removes-its-extensions", "a-switch-to-delegate-removes-the-extensions-no-project-names")
	dir := t.TempDir()
	for file, content := range map[string]string{
		"exts/ts/putnami.extension.json": `{"name": "@putnami/typescript"}`,
		"apps/api/putnami.json":          `{"extensions": ["/exts/ts"]}`,
		".hidden/putnami.json":           `{"extensions": ["@putnami/go"]}`,
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	named, err := namedExtensions(dir)
	if err != nil || !named["@putnami/typescript"] || named["@putnami/go"] {
		t.Errorf("named = %v, %v; want the path entry's name and nothing under a hidden directory", named, err)
	}
}

// TestInitFromCompletesTheRepositorysGitignore: an adopted repository has its
// own .gitignore, and init --from adds the directories every Putnami run
// writes to it, once, and says so. A rerun with --apply adds nothing more.
func TestInitFromCompletesTheRepositorysGitignore(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-completes-the-gitignore", "init-from-adds-putnami-and-gen-to-the-repository-gitignore-once")
	dir := nxRepository(t)
	gitignorePath := filepath.Join(dir, ".gitignore")
	if err := os.WriteFile(gitignorePath, []byte("node_modules\ndist\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := "node_modules\ndist\n\n# Putnami\n.putnami/\n.gen/\n"

	stubInitFrom(t, false, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "nx", "--mode", "delegate", "--workspace", "shop"}, LifecycleEnv{})
	})
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	if data, _ := os.ReadFile(gitignorePath); string(data) != want {
		t.Errorf(".gitignore = %q, want %q", data, want)
	}
	if !strings.Contains(out, ".gitignore lists .putnami/ and .gen/") {
		t.Errorf("init does not say what it added to .gitignore:\n%s", out)
	}

	// A rerun with --apply on the adopted workspace completes the file too,
	// and a further one adds nothing.
	if err := os.WriteFile(gitignorePath, []byte("node_modules\ndist\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, says := range []bool{true, false} {
		stubInitFrom(t, false, "")
		out, err = captureStdout(t, func() error {
			return WorkspaceInit(context.Background(), dir, []string{"--from", "nx", "--mode", "delegate", "--apply"}, LifecycleEnv{})
		})
		if err != nil {
			t.Fatalf("rerun %d: %v\n%s", i+1, err, out)
		}
		if data, _ := os.ReadFile(gitignorePath); string(data) != want {
			t.Errorf("after rerun %d, .gitignore = %q, want %q", i+1, data, want)
		}
		if got := strings.Contains(out, ".gitignore lists .putnami/ and .gen/"); got != says {
			t.Errorf("rerun %d reports the .gitignore change: %v, want %v\n%s", i+1, got, says, out)
		}
	}
}

// TestInitFromAddsOnlyWhatTheGitignoreDoesNotIgnore: a line that already
// ignores .putnami under another spelling keeps init --from from adding it
// again, and every line of the team's file stays as it was.
func TestInitFromAddsOnlyWhatTheGitignoreDoesNotIgnore(t *testing.T) {
	spectest.Proves(t, initFromFeature, "init-from-completes-the-gitignore", "init-from-adds-putnami-and-gen-to-the-repository-gitignore-once")
	dir := nxRepository(t)
	gitignorePath := filepath.Join(dir, ".gitignore")
	if err := os.WriteFile(gitignorePath, []byte("node_modules\n/.putnami\n# build output\ndist"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := "node_modules\n/.putnami\n# build output\ndist\n\n# Putnami\n.gen/\n"

	stubInitFrom(t, false, "")
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "nx", "--mode", "delegate", "--workspace", "shop"}, LifecycleEnv{})
	})
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	if data, _ := os.ReadFile(gitignorePath); string(data) != want {
		t.Errorf(".gitignore = %q, want %q", data, want)
	}
	if !strings.Contains(out, ".gitignore lists .gen/") || strings.Contains(out, "lists .putnami/") {
		t.Errorf("init does not say it added .gen/ alone:\n%s", out)
	}
}
