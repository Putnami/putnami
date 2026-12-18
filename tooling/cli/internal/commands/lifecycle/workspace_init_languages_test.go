package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/commandmeta"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

const initLanguageFeature = "cli/init-a-language"

// initLanguagesIndexComment is the $comment of the generated index.
const initLanguagesIndexComment = "Generated from the workspace adapter of every extension the root putnami.workspace.json declares by path whose manifest declares workspace.language. Do not edit: PUTNAMI_UPDATE_INIT_LANGUAGES=1 ./putnamiw test --projects @putnami/cli --run InitLanguages --no-cache --no-enforce-coverage rewrites it."

// initRepositoryRoot is the root of this repository: the directory above
// this file that holds putnami.workspace.json.
func initRepositoryRoot(t *testing.T) string {
	t.Helper()
	repotest.Reads(t)
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, wsproto.WorkspaceConfigFilename)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("putnami.workspace.json not found above " + file)
		}
		dir = parent
	}
}

// repositoryExtensionDirs maps the name of every extension the root declares
// by path to its directory.
func repositoryExtensionDirs(t *testing.T, root string) map[string]string {
	t.Helper()
	cfg := wsproto.Load(root)
	dirs := map[string]string{}
	for _, entry := range cfg.Extensions.Names() {
		if !strings.HasPrefix(entry, "/") {
			continue
		}
		dir := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(entry, "/")))
		data, err := os.ReadFile(filepath.Join(dir, "putnami.extension.json"))
		if err != nil {
			continue
		}
		var manifest struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &manifest); err != nil {
			t.Fatalf("%s: %v", entry, err)
		}
		dirs[manifest.Name] = dir
	}
	return dirs
}

// TestInitLanguagesFollowTheExtensionManifests is the drift gate of the
// embedded language index: it rebuilds the index from the manifest
// of every extension the root declares by path and fails when the committed
// file differs. PUTNAMI_UPDATE_INIT_LANGUAGES=1 rewrites the file.
func TestInitLanguagesFollowTheExtensionManifests(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, initLanguageFeature, "languages-come-from-the-extensions", "the-language-index-follows-the-extension-manifests")
	root := initRepositoryRoot(t)
	index := initLanguageIndex{Comment: initLanguagesIndexComment}
	for name, dir := range repositoryExtensionDirs(t, root) {
		data, err := os.ReadFile(filepath.Join(dir, "putnami.extension.json"))
		if err != nil {
			t.Fatal(err)
		}
		var manifest struct {
			Workspace *struct {
				Language string   `json:"language"`
				Markers  []string `json:"markers"`
				Excludes []string `json:"excludes"`
			} `json:"workspace"`
		}
		if err := json.Unmarshal(data, &manifest); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if manifest.Workspace == nil || manifest.Workspace.Language == "" {
			continue
		}
		index.Languages = append(index.Languages, initLanguage{
			Language:  manifest.Workspace.Language,
			Extension: name,
			Markers:   manifest.Workspace.Markers,
			Excludes:  manifest.Workspace.Excludes,
		})
	}
	sort.Slice(index.Languages, func(i, j int) bool { return index.Languages[i].Language < index.Languages[j].Language })
	if len(index.Languages) < 10 {
		t.Fatalf("the root declares %d language extensions, want at least the ten Putnami runs", len(index.Languages))
	}
	want, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if os.Getenv("PUTNAMI_UPDATE_INIT_LANGUAGES") == "1" {
		if err := os.WriteFile(filepath.Join(filepath.Dir(initThisFile(t)), "init_languages.json"), want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !bytes.Equal(initLanguagesJSON, want) {
		t.Errorf("init_languages.json drifted from the extension manifests. Regenerate it with:\n"+
			"  PUTNAMI_UPDATE_INIT_LANGUAGES=1 ./putnamiw test --projects @putnami/cli --run InitLanguages --no-cache --no-enforce-coverage\nwant:\n%s", want)
	}
}

func initThisFile(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return file
}

// Each starter names a language of the index, the language's extension, and
// a template that sits next to that extension and names it.
func TestInitStartersNameTheirExtension(t *testing.T) {
	repotest.Require(t)
	spectest.Proves(t, initLanguageFeature, "languages-come-from-the-extensions", "each-starter-template-names-its-extension")
	root := initRepositoryRoot(t)
	dirs := repositoryExtensionDirs(t, root)
	if len(initStarters) == 0 {
		t.Fatal("no starter, so this check proves nothing")
	}
	for name, starter := range initStarters {
		language, ok := findInitLanguage(name)
		if !ok || language.Language != name {
			t.Errorf("starter %q names no language of the index", name)
			continue
		}
		if starter.packageName != language.Extension || len(starter.templates) == 0 || starter.template != starter.templates[0] {
			t.Errorf("starter %q = %+v, want the extension %s and templates, the default first", name, starter, language.Extension)
			continue
		}
		dir, ok := dirs[starter.packageName]
		if !ok {
			t.Errorf("starter %q: the root declares no %s by path", name, starter.packageName)
			continue
		}
		shipped := shippedTemplates(t, filepath.Join(filepath.Dir(dir), "templates"), starter.packageName)
		if got := slices.Sorted(slices.Values(starter.templates)); !slices.Equal(got, shipped) {
			t.Errorf("starter %q offers the templates %v, want every template next to %s: %v", name, got, starter.packageName, shipped)
		}
	}
}

// shippedTemplates returns, sorted, the names of the templates under dir
// whose manifest names extension; a manifest's name is its directory's.
func shippedTemplates(t *testing.T, dir, extension string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name(), "putnami.template.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var template struct {
			Name      string `json:"name"`
			Extension string `json:"extension"`
		}
		if err := json.Unmarshal(data, &template); err != nil {
			t.Fatal(err)
		}
		if template.Name != entry.Name() || template.Extension != extension {
			t.Errorf("template %s names %q for %q, want %q for %q", entry.Name(), template.Name, template.Extension, entry.Name(), extension)
			continue
		}
		names = append(names, template.Name)
	}
	sort.Strings(names)
	return names
}

// putnami init --help describes --template with the templates of each
// starter, the default first, as initTemplateHelp lists them.
func TestInitTemplateHelpListsTheStarterTemplates(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-takes-a-template", "init-help-lists-the-templates-of-each-starter")
	command, ok := commandmeta.Lookup("workspace init")
	if !ok {
		t.Fatal("the catalog has no workspace init")
	}
	for _, flag := range command.Flags {
		if flag.Long != "--template" {
			continue
		}
		if want := initTemplateHelp(); flag.Description != want {
			t.Errorf("--template description = %q, want %q", flag.Description, want)
		}
		return
	}
	t.Fatal("putnami init --help describes no --template")
}

// --template renders that template of the first language instead of its
// default; without it TypeScript renders typescript-web.
func TestInitTemplateRendersThatTemplateOfTheFirstLanguage(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-takes-a-template", "template-renders-that-template-of-the-first-language")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"the TypeScript default", []string{"--project", "api"}, "typescript-web"},
		{"a TypeScript server", []string{"--project", "api", "--template", "typescript-server"}, "typescript-server"},
		{"a Go library", []string{"--extension", "go", "--project", "api", "--template=go-library"}, "go-library"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			stubInitFrom(t, false, "")
			var templates, created []string
			installInitTemplate = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ string) error {
				templates = append(templates, args...)
				return nil
			}
			createInitProject = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ LifecycleEnv) error {
				created = args
				return nil
			}
			out, err := runInit(t, tc.args...)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			cfg := readInitConfig(t, dir)
			if !slices.Equal(cfg.Templates, []string{tc.want}) || !slices.Equal(templates, []string{tc.want}) || !slices.Equal(created, []string{"api", "--template", tc.want}) {
				t.Errorf("templates %v, installed %v, created %v: want %s", cfg.Templates, templates, created, tc.want)
			}
		})
	}
}

// A template the first language does not ship, --template without --project
// and --template with --from are usage errors raised before anything is
// written.
func TestInitRefusesAnUnknownTemplate(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-takes-a-template", "an-unknown-template-is-refused-before-anything-is-written")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"another language's template", []string{"--extension", "ts", "--project", "api", "--template", "go-server"},
			`--template "go-server" is a go template, and the first --extension language is typescript: give --extension go`},
		{"no template", []string{"--project", "api", "--template", "typescript-cli"},
			`--template "typescript-cli" is no typescript template (choose: typescript-web, typescript-web-database, typescript-server, typescript-library)`},
		{"no project", []string{"--extension", "go", "--template", "go-library"}, "--template names the template of the project init creates: give its name, as in putnami init my-app --template go-library"},
		{"from a monorepo tool", []string{"--from", "nx", "--template", "typescript-web"}, "does not combine with --project, --project-path, --template or --extension"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			stubInitFrom(t, false, "")
			_, err := runInit(t, tc.args...)
			if err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a usage error with %q", err, tc.want)
			}
			assertNothingWritten(t, dir)
		})
	}
}

// When the installers the project setup ran fail, the project exists: init
// stops before its ready summary and names the install, not a create to run
// again.
func TestInitReportsTheInstallersTheProjectSetupRan(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"init-reports-the-installers-the-project-setup-ran")
	dir := t.TempDir()
	t.Chdir(dir)
	stubInitFrom(t, false, "")
	failure := errors.New("resolve the workspace build list")
	createInitProject = func(context.Context, string, *wsproto.Config, []string, LifecycleEnv) error {
		return initInstallError{err: failure}
	}
	out, err := runInit(t, "--extension", "go", "--project", "api")
	if !errors.Is(err, failure) || protocolcli.SuggestedNext(err) != "putnami deps install" {
		t.Fatalf("WorkspaceInit = %v (next %q), want the install failure and putnami deps install", err, protocolcli.SuggestedNext(err))
	}
	if !strings.Contains(err.Error(), "install workspace dependencies after creating api") {
		t.Errorf("err = %v, want it to name the install after creating api", err)
	}
	if strings.Contains(out, "Workspace ready") {
		t.Errorf("a failed install printed the ready summary:\n%s", out)
	}
}

// writeMarkers writes an empty file at each workspace-relative path under dir.
func writeMarkers(t *testing.T, dir string, paths ...string) {
	t.Helper()
	for _, rel := range paths {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// assertNothingWritten fails when init wrote any file of a new workspace.
func assertNothingWritten(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{wsproto.WorkspaceConfigFilename, "README.md", ".gitignore", ".gitattributes", "AGENTS.md"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("init wrote %s (stat error: %v), want nothing written", name, err)
		}
	}
}

// sameNames reports whether two name lists hold the same names, in any order.
func sameNames(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func runInit(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", append([]string{"--workspace", "shop"}, args...), LifecycleEnv{})
	})
}

func TestInitExtensionTakesEveryLanguageAndAList(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "every-language", "extension-takes-every-language-and-a-list")
	for _, language := range initLanguages {
		t.Run(language.Language, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			calls := stubInitFrom(t, false, "")
			out, err := runInit(t, "--extension", language.Language)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			cfg := readInitConfig(t, dir)
			if !slices.Equal(cfg.Extensions, []string{language.Extension}) || !slices.Equal(calls.installed, []string{language.Extension}) {
				t.Errorf("declared %v, installed %v, want %s", cfg.Extensions, calls.installed, language.Extension)
			}
		})
	}
	for value, want := range map[string][]string{
		"rust,java,rust":   {"@putnami/rust", "@putnami/java"},
		"ts, py":           {"@putnami/typescript", "@putnami/python"},
		"typescript,ts,go": {"@putnami/typescript", "@putnami/go"},
		"swift,dart,dotnet,ruby,php": {
			"@putnami/swift", "@putnami/dart", "@putnami/dotnet", "@putnami/ruby", "@putnami/php",
		},
	} {
		t.Run(value, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			calls := stubInitFrom(t, false, "")
			out, err := runInit(t, "--extension", value)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			if cfg := readInitConfig(t, dir); !slices.Equal(cfg.Extensions, want) || !slices.Equal(calls.installed, want) {
				t.Errorf("declared %v, installed %v, want %v", cfg.Extensions, calls.installed, want)
			}
			if !strings.Contains(out, "Extension: "+strings.Join(want, ", ")) {
				t.Errorf("the summary names the extensions:\n%s", out)
			}
		})
	}
}

func TestInitRefusesAnUnknownLanguageBeforeWritingAnything(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "every-language", "an-unknown-language-is-refused-before-anything-is-written")
	for value, want := range map[string]string{
		"kotlin":  `unknown language "kotlin" for --extension (choose: dart, dotnet, go, java, php, python, ruby, rust, swift, typescript; ts and py name typescript and python)`,
		"rust,":   `--extension "rust," names an empty language`,
		",go":     `--extension ",go" names an empty language`,
		"":        "--extension needs a language (choose: dart, dotnet",
		"Rust":    `unknown language "Rust"`,
		"go,java": "",
	} {
		t.Run(value, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			stubInitFrom(t, false, "")
			_, err := runInit(t, "--extension", value)
			if want == "" {
				if err != nil {
					t.Fatalf("WorkspaceInit: %v", err)
				}
				return
			}
			if err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want a usage error with %q", err, want)
			}
			assertNothingWritten(t, dir)
		})
	}
}

func TestInitAdoptsTheLanguagesTheRepositoryHolds(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-adopts-what-it-finds", "a-language-whose-markers-the-directory-holds-is-synchronized")
	dir := t.TempDir()
	t.Chdir(dir)
	writeMarkers(t, dir, "Cargo.toml", "crates/api/Cargo.toml", "services/billing/pom.xml")
	calls := stubInitFrom(t, false, "")
	// The sync records the members the markers make, which the summary names.
	recordSync := syncInitProjects
	syncInitProjects = func(ctx context.Context, root string, cfg *wsproto.Config, env LifecycleEnv) error {
		if err := recordSync(ctx, root, cfg, env); err != nil {
			return err
		}
		return updateConfigMembership(root, nil, []string{"crates/api", "services/billing"})
	}
	out, err := runInit(t, "--extension", "rust,java,go")
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	want := []string{"@putnami/rust", "@putnami/java", "@putnami/go"}
	if cfg := readInitConfig(t, dir); !slices.Equal(cfg.Extensions, want) || !slices.Equal(calls.installed, want) {
		t.Errorf("declared %v, installed %v, want %v", cfg.Extensions, calls.installed, want)
	}
	if calls.synced == nil || !sameNames(calls.synced.Extensions.Names(), want) {
		t.Fatalf("projects sync ran on %+v, want the workspace that declares %v", calls.synced, want)
	}
	for _, line := range []string{"Synchronizing the rust and java projects", "putnami projects list", "putnami lint,test,build --impacted"} {
		if !strings.Contains(out, line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
}

func TestInitInstallsALanguageWithoutMarkersAndSynchronizesNothing(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-adopts-what-it-finds", "a-language-without-markers-is-installed-and-not-synchronized")
	for value, next := range map[string]string{
		"rust":  "putnami projects sync    # once the repository holds a Cargo.toml",
		"go":    "putnami projects create my-app --template go-server",
		"swift": "putnami projects sync    # once the repository holds a Package.swift",
	} {
		t.Run(value, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			writeMarkers(t, dir, "docs/index.md")
			calls := stubInitFrom(t, false, "")
			out, err := runInit(t, "--extension", value)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			if calls.synced != nil || len(calls.installed) != 1 {
				t.Errorf("installed %v, synced %v: want one install and no sync", calls.installed, calls.synced != nil)
			}
			if !strings.Contains(out, next) {
				t.Errorf("the summary lacks %q:\n%s", next, out)
			}
		})
	}
}

// A sync failure stops init before its ready summary and names the command
// that retries it.
func TestInitAdoptionSyncFailureNamesProjectsSync(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-adopts-what-it-finds", "a-language-whose-markers-the-directory-holds-is-synchronized")
	dir := t.TempDir()
	t.Chdir(dir)
	writeMarkers(t, dir, "composer.json")
	failure := stubWorkspaceInitStages(t, "sync", 0)
	out, err := runInit(t, "--extension", "php")
	if !errors.Is(err, failure) || protocolcli.SuggestedNext(err) != "putnami projects sync" {
		t.Fatalf("WorkspaceInit = %v (next %q), want the sync failure and putnami projects sync", err, protocolcli.SuggestedNext(err))
	}
	if strings.Contains(out, "Workspace ready") {
		t.Errorf("a failed sync printed the ready summary:\n%s", out)
	}
}

func TestInitProjectTakesTheStarterOfTheFirstLanguage(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "project-needs-a-starter", "a-project-takes-the-starter-of-the-first-language")
	dir := t.TempDir()
	t.Chdir(dir)
	calls := stubInitFrom(t, false, "")
	var templates, created []string
	installInitTemplate = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ string) error {
		templates = append(templates, args...)
		return nil
	}
	createInitProject = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ LifecycleEnv) error {
		created = args
		return nil
	}
	out, err := runInit(t, "--extension", "go,rust,ts", "--project", "api")
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	cfg := readInitConfig(t, dir)
	if !slices.Equal(cfg.Templates, []string{"go-server"}) || !slices.Equal(templates, []string{"go-server"}) || !slices.Equal(created, []string{"api", "--template", "go-server"}) {
		t.Errorf("templates %v, installed %v, created %v: want the go-server starter", cfg.Templates, templates, created)
	}
	if want := []string{"@putnami/go", "@putnami/rust", "@putnami/typescript"}; !slices.Equal(calls.installed, want) {
		t.Errorf("installed %v, want %v", calls.installed, want)
	}
	if got := registriesOf(t, dir)["npm"]; got != `{"scopes":{"@putnami":"https://npm.putnami.dev"}}` {
		t.Errorf("registries.npm = %s: a declared language that has a starter declares its registries", got)
	}
	if calls.synced != nil {
		t.Errorf("the starter's own files made init synchronize; it adopts only what it found")
	}
}

func TestInitRefusesAProjectForALanguageWithoutAStarter(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "project-needs-a-starter", "a-language-without-a-starter-refuses-a-project")
	for _, value := range []string{"rust", "java,go", "dotnet"} {
		t.Run(value, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			stubInitFrom(t, false, "")
			_, err := runInit(t, "--extension", value, "--project", "app")
			first := strings.Split(value, ",")[0]
			want := "and " + first + " ships none (languages with a starter: go, python, typescript)"
			if err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want a usage error with %q", err, want)
			}
			assertNothingWritten(t, dir)
		})
	}
}

func TestInitAsksWhichDetectedLanguagesToDeclare(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-proposes-what-it-detects", "a-terminal-asks-with-every-detected-language-preselected")
	for answer, want := range map[string][]string{
		"\n":                {"@putnami/rust", "@putnami/typescript"},
		"":                  {"@putnami/rust", "@putnami/typescript"},
		"2\n":               {"@putnami/typescript"},
		"rust\n":            {"@putnami/rust"},
		"9\n1, 2\n":         {"@putnami/rust", "@putnami/typescript"},
		"1 go\n":            {"@putnami/rust", "@putnami/go"},
		"kotlin\nts,rust\n": {"@putnami/typescript", "@putnami/rust"},
	} {
		t.Run(strings.ReplaceAll(answer, "\n", "⏎"), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			writeMarkers(t, dir, "web/package.json", "Cargo.toml")
			calls := stubInitFrom(t, true, answer)
			out, err := runInit(t)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			if !strings.Contains(out, "1) rust") || !strings.Contains(out, "at the root") ||
				!strings.Contains(out, "2) typescript") || !strings.Contains(out, "in web") || !strings.Contains(out, "Languages [1,2]: ") {
				t.Errorf("the question lists each detected language, all preselected:\n%s", out)
			}
			if cfg := readInitConfig(t, dir); !slices.Equal(cfg.Extensions, want) {
				t.Errorf("declared %v, want %v", cfg.Extensions, want)
			}
			if calls.synced == nil {
				t.Errorf("init did not synchronize the languages it found")
			}
		})
	}
}

func TestInitAsksAtMostThreeTimes(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-proposes-what-it-detects", "a-terminal-asks-with-every-detected-language-preselected")
	detected := []initDetection{{language: mustInitLanguage(t, "rust"), dir: "."}}
	var out bytes.Buffer
	_, err := askInitLanguages(detected, strings.NewReader("x\ny\nz\n"), &out)
	if err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), "rerun with --extension rust") {
		t.Fatalf("err = %v, want a usage error naming --extension rust", err)
	}
	if _, err := askInitLanguages(detected, strings.NewReader("x"), &out); err == nil {
		t.Fatal("an unreadable last answer chose a language")
	}
}

func mustInitLanguage(t *testing.T, name string) initLanguage {
	t.Helper()
	language, ok := findInitLanguage(name)
	if !ok {
		t.Fatalf("no language %q in the index", name)
	}
	return language
}

func TestInitWithoutATerminalDeclaresNothingAndNamesTheCommand(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-proposes-what-it-detects", "without-a-terminal-init-writes-nothing-and-names-the-command")
	dir := t.TempDir()
	t.Chdir(dir)
	writeMarkers(t, dir, "src/App/App.csproj", "pyproject.toml")
	calls := stubInitFrom(t, false, "")
	_, err := runInit(t)
	if err == nil || !errors.Is(err, protocolcli.ErrUsage) ||
		!strings.Contains(err.Error(), "holds the markers of dotnet in src/App, python at the root: without a terminal init cannot ask") {
		t.Fatalf("err = %v, want a usage error that names the detected languages", err)
	}
	if next := protocolcli.SuggestedNext(err); next != "putnami init --extension dotnet,python" {
		t.Errorf("next = %q, want putnami init --extension dotnet,python", next)
	}
	if len(calls.installed) != 0 {
		t.Errorf("installed %v, want nothing", calls.installed)
	}
	assertNothingWritten(t, dir)
}

func TestInitWithoutAMarkerDeclaresTypeScript(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-proposes-what-it-detects", "a-directory-without-a-marker-declares-typescript")
	for name, c := range map[string]struct {
		markers []string
		args    []string
	}{
		"no marker":                            {markers: []string{"README.md", "docs/guide.md"}},
		"a project without --extension":        {markers: []string{"Cargo.toml"}, args: []string{"--project", "web"}},
		"a marker under an excluded directory": {markers: []string{"node_modules/dep/Cargo.toml", ".putnami/cache/go.mod"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			writeMarkers(t, dir, c.markers...)
			calls := stubInitFrom(t, true, "")
			out, err := runInit(t, c.args...)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			if strings.Contains(out, "Languages [") {
				t.Errorf("init asked without a reason:\n%s", out)
			}
			if cfg := readInitConfig(t, dir); !slices.Equal(cfg.Extensions, []string{"@putnami/typescript"}) || calls.synced != nil {
				t.Errorf("declared %v, synced %v, want typescript alone and no sync", cfg.Extensions, calls.synced != nil)
			}
		})
	}
}

func TestInitPointsAMonorepoToolAtFrom(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "monorepo-tool-hint", "a-monorepo-tool-marker-names-init-from-and-writes-nothing")
	for marker, tool := range map[string]string{
		"nx.json":             "nx",
		"turbo.json":          "turbo",
		"rush.json":           "rush",
		".moon/workspace.yml": "moon",
		"pants.toml":          "pants",
		"MODULE.bazel":        "bazel",
	} {
		t.Run(tool, func(t *testing.T) {
			for _, terminal := range []bool{true, false} {
				dir := t.TempDir()
				t.Chdir(dir)
				writeMarkers(t, dir, marker, "package.json", "go.mod")
				calls := stubInitFrom(t, terminal, "\n")
				_, err := runInit(t)
				if err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), marker+" ("+tool+")") {
					t.Fatalf("terminal %v: err = %v, want a usage error naming %s", terminal, err, marker)
				}
				if next := protocolcli.SuggestedNext(err); next != "putnami init --from "+tool {
					t.Errorf("next = %q, want putnami init --from %s", next, tool)
				}
				if len(calls.installed) != 0 {
					t.Errorf("installed %v, want nothing", calls.installed)
				}
				assertNothingWritten(t, dir)
			}
		})
	}

	// An explicit --extension is the user's choice: the marker does not stop it.
	dir := t.TempDir()
	t.Chdir(dir)
	writeMarkers(t, dir, "nx.json", "package.json")
	calls := stubInitFrom(t, false, "")
	if out, err := runInit(t, "--extension", "ts"); err != nil || !slices.Equal(calls.installed, []string{"@putnami/typescript"}) {
		t.Fatalf("WorkspaceInit = %v, installed %v\n%s", err, calls.installed, out)
	}
}

// A library project, which putnami serve cannot run, gets the gate alone as
// init's next step; any other project also gets putnami serve.
func TestInitNextStepsServeNoLibrary(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-takes-a-template", "a-library-project-names-no-serve")
	dir := t.TempDir()
	writeRawFile(t, filepath.Join(dir, "lib", wsproto.ConfigFilename), `{"name":"lib","type":"library"}`)
	writeRawFile(t, filepath.Join(dir, "api", wsproto.ConfigFilename), `{"name":"api"}`)
	if !initProjectIsLibrary(filepath.Join(dir, "lib")) || initProjectIsLibrary(filepath.Join(dir, "api")) || initProjectIsLibrary(filepath.Join(dir, "none")) {
		t.Fatal("initProjectIsLibrary reads no library type from putnami.json")
	}
	for _, step := range initNextSteps(dir, "lib", true, false, "", "") {
		if strings.Contains(step, "serve") {
			t.Errorf("next steps of a library name %q", step)
		}
	}
	if steps := initNextSteps(dir, "api", false, false, "", ""); !slices.Contains(steps, "putnami serve api") {
		t.Errorf("next steps of a service = %v, want putnami serve api", steps)
	}
}

// init's create returns the failure of the installers the project setup ran
// as an initInstallError, and a create failure as it is.
func TestInitCreateReportsTheSetupInstallers(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"init-reports-the-installers-the-project-setup-ran")
	installs := errors.New("resolve the workspace build list")
	var installErr initInstallError
	if err := initCreateError(createdProject{name: "api", installErr: installs}, nil); !errors.As(err, &installErr) || !errors.Is(err, installs) {
		t.Errorf("installers failed: err = %v, want an initInstallError wrapping %v", err, installs)
	}
	create := errors.New("template not found")
	if err := initCreateError(createdProject{installErr: installs}, create); !errors.Is(err, create) {
		t.Errorf("create failed: err = %v, want %v", err, create)
	}
	if err := initCreateError(createdProject{name: "api"}, nil); err != nil {
		t.Errorf("create succeeded: err = %v, want nil", err)
	}
}

// A workspace init created without a project names the project to create from
// the language's default template, then the command that serves it: the path a
// new user follows from an empty directory ends on a served project.
func TestInitNextStepsOfAWorkspaceWithoutAProjectServeIt(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "an-empty-workspace-names-its-first-project", "bare-init-names-a-project-and-serve")
	got := initNextSteps(t.TempDir(), "", false, false, "typescript-server", "")
	want := []string{"putnami projects create my-app --template typescript-server", "putnami serve my-app"}
	if !slices.Equal(got, want) {
		t.Errorf("next steps of a workspace without a project = %q, want %q", got, want)
	}
}

// putnami init <project> names the project as --project does, and renders the
// language's default starter; the same name given both ways is one project.
func TestInitTakesTheProjectAsAnArgument(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "project-needs-a-starter", "an-argument-names-the-project")
	for _, args := range [][]string{{"webapp"}, {"webapp", "--project", "webapp"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			stubInitFrom(t, false, "")
			var created []string
			installInitTemplate = func(context.Context, string, *wsproto.Config, []string, string) error { return nil }
			createInitProject = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ LifecycleEnv) error {
				created = args
				return nil
			}
			out, err := runInit(t, args...)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			if want := []string{"webapp", "--template", "typescript-web"}; !slices.Equal(created, want) {
				t.Errorf("created %v, want %v", created, want)
			}
			if !strings.Contains(out, "putnami serve webapp") {
				t.Errorf("init does not name putnami serve webapp next:\n%s", out)
			}
		})
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"api", "web"}, `init creates one project, and "api web" name several`},
		{[]string{"api", "--project", "web"}, `init was given two project names, "api" and --project "web"`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			stubInitFrom(t, false, "")
			if _, err := runInit(t, tc.args...); err == nil || !errors.Is(err, protocolcli.ErrUsage) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a usage error with %q", err, tc.want)
			}
			assertNothingWritten(t, dir)
		})
	}
}

// A full template name declares its language without --extension, and a short
// name names the template of that kind of the first language.
func TestInitTemplateNameDeclaresItsLanguage(t *testing.T) {
	spectest.Proves(t, initLanguageFeature, "init-takes-a-template", "a-template-name-declares-its-language")
	for _, tc := range []struct {
		name      string
		args      []string
		template  string
		extension string
	}{
		{"a full Go name", []string{"api", "--template", "go-server"}, "go-server", "@putnami/go"},
		{"a short TypeScript name", []string{"api", "--template", "server"}, "typescript-server", "@putnami/typescript"},
		{"a short TypeScript name with a hyphen", []string{"api", "--template", "web-database"}, "typescript-web-database", "@putnami/typescript"},
		{"a short name of the first language", []string{"--extension", "go", "api", "--template", "library"}, "go-library", "@putnami/go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			calls := stubInitFrom(t, false, "")
			var created []string
			installInitTemplate = func(context.Context, string, *wsproto.Config, []string, string) error { return nil }
			createInitProject = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ LifecycleEnv) error {
				created = args
				return nil
			}
			out, err := runInit(t, tc.args...)
			if err != nil {
				t.Fatalf("WorkspaceInit: %v\n%s", err, out)
			}
			if want := []string{"api", "--template", tc.template}; !slices.Equal(created, want) {
				t.Errorf("created %v, want %v", created, want)
			}
			if want := []string{tc.extension}; !slices.Equal(calls.installed, want) {
				t.Errorf("installed %v, want %v", calls.installed, want)
			}
		})
	}
}
