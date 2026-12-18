package workspaceclient

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func TestFormatterInputsPreferTheProjectConfigAndFollowExtends(t *testing.T) {
	root := t.TempDir()
	writeWorkspaceFile(t, root, "biome.json", `{"formatter":{"useEditorconfig":true}}`)
	writeWorkspaceFile(t, root, ".editorconfig", "root = true\n")

	// No project configuration: the workspace configuration and the EditorConfig
	// beside it are the inputs.
	got, err := FormatterInputs(root, "services/catalog")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".editorconfig", "biome.json"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("workspace-configured inputs = %v, want %v", got, want)
	}

	// A project configuration wins, and the EditorConfig that counts is the one
	// beside the winning configuration, because Biome runs from its directory.
	writeWorkspaceFile(t, root, "services/catalog/biome.json", `{"extends":["../shared/biome.json"]}`)
	writeWorkspaceFile(t, root, "services/catalog/.editorconfig", "indent_size = 4\n")
	writeWorkspaceFile(t, root, "services/shared/biome.json", `{"formatter":{"lineWidth":100}}`)
	got, err = FormatterInputs(root, "services/catalog")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"services/catalog/.editorconfig", "services/catalog/biome.json", "services/shared/biome.json"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("project-configured inputs = %v, want %v", got, want)
	}
}

func TestFormatterInputsRefuseAnUndeclarableExtends(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "formatter-inputs-are-cache-keyed", "an-undeclarable-formatter-input-fails-instead-of-being-skipped")
	root := t.TempDir()
	for _, test := range []struct {
		extends, want string
	}{
		{"@acme/biome-config", "package specifier"},
		{"../outside/biome.json", "outside the workspace"},
		{"/etc/biome.json", "outside the workspace"},
		{"./missing.json", "not a workspace file"},
	} {
		writeWorkspaceFile(t, root, "biome.json", `{"extends":["`+test.extends+`"]}`)
		if _, err := FormatterInputs(root, "."); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("extends %q error = %v, want one naming %q", test.extends, err, test.want)
		}
		// The generation guard fails on the same chain instead of running the
		// emitter with an input no key reads.
		if err := RequireKeyedFormatterInputs(root, "."); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("guard error for extends %q = %v, want one naming %q", test.extends, err, test.want)
		}
	}
}

// A workspace configuration that extends the Biome configuration an installed
// extension ships resolves to its path under .putnami/bin/extensions, through
// the link the CLI installs there, and a key glob folds it.
func TestFormatterInputsReachAnInstalledExtensionConfiguration(t *testing.T) {
	spectest.Proves(t, clientgenFeature, "formatter-inputs-are-cache-keyed", "an-installed-extension-configuration-keys-the-typescript-target")
	root := t.TempDir()
	writeWorkspaceFile(t, root, ".putnami/extensions/@putnami-typescript/0.6.0/config/biome.json", `{"formatter":{"lineWidth":120}}`)
	if err := os.MkdirAll(filepath.Join(root, ".putnami", "bin", "extensions"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".putnami", "bin", "extensions", "putnami-typescript")
	if err := os.Symlink(filepath.Join("..", "..", "extensions", "@putnami-typescript", "0.6.0"), link); err != nil {
		t.Skipf("this host cannot create the link an installed extension uses: %v", err)
	}
	const installed = ".putnami/bin/extensions/putnami-typescript/config/biome.json"
	writeWorkspaceFile(t, root, "biome.json", `{"extends":["./`+installed+`"]}`)

	got, err := FormatterInputs(root, "clients/catalog-ts")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{installed, "biome.json"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("inputs = %v, want %v", got, want)
	}
	for _, input := range got {
		if !formatterInputKeyed(input, "clients/catalog-ts") {
			t.Errorf("no formatter key glob folds %q", input)
		}
	}
	if err := RequireKeyedFormatterInputs(root, "clients/catalog-ts"); err != nil {
		t.Fatalf("the guard refuses a keyed chain: %v", err)
	}
}

// The guard refuses a chain that reaches a workspace file no key glob folds,
// and names that file, before the emitter runs.
func TestGenerationRefusesAFormatterInputTheKeyDoesNotFold(t *testing.T) {
	root := t.TempDir()
	writeWorkspaceFile(t, root, "clients/web/biome.json", `{"extends":["../shared/biome.json"]}`)
	writeWorkspaceFile(t, root, "clients/shared/biome.json", `{"formatter":{"lineWidth":100}}`)

	err := RequireKeyedFormatterInputs(root, "clients/web")
	if err == nil || !strings.Contains(err.Error(), "clients/shared/biome.json") || !strings.Contains(err.Error(), "does not fold") {
		t.Fatalf("guard error = %v, want one naming clients/shared/biome.json", err)
	}
	err = GenerateTypeScript(root, TypeScriptGeneration{Project: filepath.Join(root, "clients", "web")})
	if err == nil || !strings.Contains(err.Error(), "clients/shared/biome.json") {
		t.Fatalf("generation error = %v, want the guard's refusal", err)
	}
	if err := requireKeyedProjectFormatterInputs(root, filepath.Join(filepath.Dir(root), "elsewhere")); err == nil ||
		!strings.Contains(err.Error(), "outside the workspace") {
		t.Fatalf("outside-project error = %v", err)
	}
}

func TestFormatterKeyPatternsAreCopies(t *testing.T) {
	projectFiles, workspaceFiles := FormatterKeyPatterns()
	projectFiles[0], workspaceFiles[0] = "changed", "changed"
	again, againWorkspace := FormatterKeyPatterns()
	if again[0] == "changed" || againWorkspace[0] == "changed" {
		t.Fatal("FormatterKeyPatterns returns the guard's own slices")
	}
}

func TestFormatterInputsReadABiomeJSONC(t *testing.T) {
	root := t.TempDir()
	writeWorkspaceFile(t, root, "biome.jsonc", "{\n  // the migrated rules\n  \"formatter\": { \"lineWidth\": 100 },\n}\n")

	// The workspace's biome.jsonc is the input the emitter formats with.
	got, err := FormatterInputs(root, "clients/web")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"biome.jsonc"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("workspace inputs = %v, want %v", got, want)
	}

	// A project biome.jsonc wins, its comments and trailing commas parse, and
	// its extends chain is followed and keyed.
	writeWorkspaceFile(t, root, "clients/web/biome.jsonc", "{\n  /* the client's rules */\n  \"extends\": [\"../../biome.jsonc\"],\n}\n")
	got, err = FormatterInputs(root, "clients/web")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"biome.jsonc", "clients/web/biome.jsonc"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("project inputs = %v, want %v", got, want)
	}
	if err := RequireKeyedFormatterInputs(root, "clients/web"); err != nil {
		t.Fatalf("a biome.jsonc input is not keyed: %v", err)
	}

	// Beside a biome.json, the biome.json wins, as in Biome.
	writeWorkspaceFile(t, root, "clients/web/biome.json", `{"formatter":{"lineWidth":80}}`)
	got, err = FormatterInputs(root, "clients/web")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"clients/web/biome.json"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("inputs with both files = %v, want %v", got, want)
	}
}
