package main

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	extension "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

const feature = "tooling/development-verbs"

// extensionRoot is the directory of the extension this command is the
// runtime of, and repositoryRoot the workspace that holds it.
var (
	extensionRoot  = filepath.Join("..", "..")
	repositoryRoot = filepath.Join(extensionRoot, "..", "..")
)

// languageManifests are the manifests of the extensions that run the
// development verbs. Each is a declared test input of this project.
var languageManifests = []string{
	filepath.Join("go", "extension", extension.ManifestFilename),
	filepath.Join("typescript", "extension", extension.ManifestFilename),
	filepath.Join("python", "extension", extension.ManifestFilename),
}

// verbPresentation is what help shows for one development verb: its
// description, its one-letter aliases and the commands
// `putnami help <verb>` suggests.
type verbPresentation struct {
	name        string
	description string
	aliases     []string
	related     []string
}

// presentation is the development verbs in help order. The core CLI declares
// none of them, so this extension is the only place they are described.
var presentation = []verbPresentation{
	{name: "build", description: "Compile or transpile project sources into runnable or distributable outputs.", aliases: []string{"b"}, related: []string{"test", "lint", "serve"}},
	{name: "test", description: "Run the project's tests, emitting test counts and coverage metrics.", aliases: []string{"t"}, related: []string{"build", "lint"}},
	{name: "lint", description: "Check code for style and correctness findings, emitting per-issue diagnostics.", aliases: []string{"l"}, related: []string{"build", "test", "format"}},
	{name: "serve", description: "Run the project's dev server until interrupted.", aliases: []string{"s"}, related: []string{"build", "run"}},
	{name: "run", description: "Execute the project once and exit.", related: []string{"build", "serve"}},
	{name: "format", description: "Rewrite sources into canonical formatting.", aliases: []string{"f"}, related: []string{"lint"}},
	{name: "package", description: "Assemble distributable artifacts for the project's publish channels.", related: []string{"build", "publish"}},
	{name: "publish", description: "Push packaged artifacts to registries.", aliases: []string{"p", "P"}, related: []string{"build", "test", "package"}},
	{name: "deploy", description: "Converge a cloud environment on the workload's aggregated infra manifest.", aliases: []string{"d", "D"}, related: []string{"build", "package", "publish"}},
	{name: "generate", description: "Run code generators.", related: []string{"build"}},
	{name: "validate", description: "Check the project against its declared specs, contracts and compatibility rules.", related: []string{"lint", "test", "build"}},
}

func readManifest(t *testing.T) *extension.Manifest {
	t.Helper()
	return readManifestAt(t, filepath.Join(extensionRoot, extension.ManifestFilename))
}

// readManifestAt parses the manifest at path strictly, as the package-time
// gate and `putnami extensions validate` do.
func readManifestAt(t *testing.T, path string) *extension.Manifest {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	manifest, diags := extension.ParseManifest(data)
	if manifest == nil || diag.HasErrors(diags) {
		t.Fatalf("%s does not parse strictly: %v", path, diags)
	}
	return manifest
}

// TestTheManifestDeclaresTheElevenVerbsInOrder holds the shipped manifest to
// the eleven development verbs in help order, and to nothing that runs
// beyond the version, compose and qualify commands and the version pin check.
func TestTheManifestDeclaresTheElevenVerbsInOrder(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "eleven-ordered-verbs", "the-manifest-declares-the-eleven-verbs-in-order")
	manifest := readManifest(t)
	if manifest.Name != extensionName {
		t.Fatalf("manifest name %q, runtime answers as %q", manifest.Name, extensionName)
	}
	names := make([]string, 0, len(manifest.Verbs))
	for _, verb := range manifest.Verbs {
		names = append(names, verb.Name)
	}
	want := make([]string, 0, len(presentation))
	for _, verb := range presentation {
		want = append(want, verb.name)
	}
	if !slices.Equal(names, want) {
		t.Fatalf("verbs %v, want %v", names, want)
	}
	runtimeCommands := append(slices.Clone(versionCommands), workloadCommands...)
	commands := slices.Sorted(slices.Values(append(slices.Clone(runtimeCommands), "validate")))
	if got := slices.Sorted(maps.Keys(manifest.Commands)); !slices.Equal(got, commands) {
		t.Errorf("commands %v, want only the version and qualify commands, serve-up and validate %v", got, commands)
	}
	tasks := slices.Sorted(slices.Values(append(slices.Clone(runtimeCommands), "version-pins-validate")))
	if got := slices.Sorted(maps.Keys(manifest.Tasks)); !slices.Equal(got, tasks) {
		t.Errorf("tasks %v, want only the version and qualify tasks, serve-up and the version pin check %v", got, tasks)
	}
	if got := slices.Sorted(maps.Keys(manifest.CommandGroups)); !slices.Equal(got, []string{"qualify", "version"}) {
		t.Errorf("command groups %v, want only qualify and version", got)
	}
	if len(manifest.Providers) != 0 || manifest.AgentContent != nil || manifest.Hooks != nil {
		t.Errorf("the manifest declares providers %v, agent content %+v or hooks %+v", manifest.Providers, manifest.AgentContent, manifest.Hooks)
	}
	if len(manifest.ExtensionDeps.List) != 0 {
		t.Errorf("the manifest names extension dependencies %v", manifest.ExtensionDeps.List)
	}
}

// TestTheManifestPassesStrictValidationAtContract33 runs the verdict of the
// package-time gate on the source manifest, and holds its claimed contract to
// the one the packager stamps: the verb supervisor contract, which the serve
// verb requires once it names serve-up.
func TestTheManifestPassesStrictValidationAtContract33(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "eleven-ordered-verbs", "the-manifest-passes-strict-validation-at-contract-33")
	manifest := readManifest(t)
	if errs := diag.Errors(extension.FullValidateManifest(manifest)); len(errs) > 0 {
		t.Fatalf("the manifest fails the package-time validation: %v", errs)
	}
	if !extension.DeclaresContractSurface(manifest) {
		t.Fatal("the vocabulary does not count as contract surface")
	}
	if got, want := manifest.CLIContract, extension.RequiredCLIContract(manifest); got != want || got != protocolcli.VerbSupervisorContract {
		t.Errorf("cliContract %d, want %d, the verb supervisor contract the packager stamps (%d)",
			got, protocolcli.VerbSupervisorContract, want)
	}
}

// TestEachVerbDeclaresItsPresentation pins what help prints for each verb:
// its description, aliases and related commands.
func TestEachVerbDeclaresItsPresentation(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "eleven-ordered-verbs", "each-verb-declares-its-presentation")
	verbs := readManifest(t).Verbs
	if len(verbs) != len(presentation) {
		t.Fatalf("%d verbs, want %d", len(verbs), len(presentation))
	}
	for i, want := range presentation {
		got := verbs[i]
		if got.Description != want.description {
			t.Errorf("%s description %q, want %q", want.name, got.Description, want.description)
		}
		if !slices.Equal(got.Aliases, want.aliases) {
			t.Errorf("%s aliases %v, want %v", want.name, got.Aliases, want.aliases)
		}
		if !slices.Equal(got.Related, want.related) {
			t.Errorf("%s related %v, want %v", want.name, got.Related, want.related)
		}
	}
}

// defaultTraits are the traits each verb gives the jobs that declare none.
// The core gives a job no trait, so these are the only defaults a workspace
// has. Generate declares none.
var defaultTraits = map[string]extension.CommandTraits{
	"build":    {Kind: extension.CommandKindFiles},
	"test":     {Kind: extension.CommandKindVerification},
	"lint":     {Kind: extension.CommandKindDiagnostics},
	"serve":    {RequiresRunnable: true, Workload: extension.WorkloadServe},
	"run":      {RequiresRunnable: true, Workload: extension.WorkloadOnce},
	"format":   {RewritesSources: true},
	"package":  {InjectPublishChannels: true},
	"publish":  {InjectPublishChannels: true, SideEffects: extension.SideEffectsRegistry},
	"deploy":   {SideEffects: extension.SideEffectsCloud, ConsumesReleaseSet: true},
	"validate": {Kind: extension.CommandKindCriteria},
}

// TestEachVerbDeclaresItsDefaultTraits pins each verb's default traits whole,
// side effects included, and that a verb without any declares no traits
// object.
func TestEachVerbDeclaresItsDefaultTraits(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "dev-is-the-sole-declarer", "each-verb-declares-its-default-traits")
	verbs := readManifest(t).Verbs
	if len(verbs) != len(presentation) {
		t.Fatalf("%d verbs, want %d", len(verbs), len(presentation))
	}
	for _, verb := range verbs {
		var got extension.CommandTraits
		if verb.Traits != nil {
			got = *verb.Traits
		}
		if want := defaultTraits[verb.Name]; got != want {
			t.Errorf("%s default traits %+v, want %+v", verb.Name, got, want)
		}
		if declares := got != (extension.CommandTraits{}); declares != (verb.Traits != nil) {
			t.Errorf("%s declares an empty traits object", verb.Name)
		}
	}
}

// TestEachLanguageExtensionNamesTheDevExtension pins the dependency that
// brings the vocabulary to every workspace that installs a language
// extension: an empty constraint, under a contract that covers it.
func TestEachLanguageExtensionNamesTheDevExtension(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "language-extensions-depend", "each-language-extension-names-the-dev-extension")
	for _, rel := range languageManifests {
		t.Run(filepath.ToSlash(rel), func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(repositoryRoot, rel)
			manifest := readManifestAt(t, path)
			constraint, named := manifest.ExtensionDeps.List[extensionName]
			if !named || constraint != "" {
				t.Fatalf("extensionDependencies %v, want %s with an empty constraint", manifest.ExtensionDeps.List, extensionName)
			}
			if manifest.CLIContract < protocolcli.ExtensionDependenciesContract {
				t.Errorf("cliContract %d, want at least %d for the dependency", manifest.CLIContract, protocolcli.ExtensionDependenciesContract)
			}
			if err := extension.CheckDependencyContract(path, manifest); err != nil {
				t.Error(err)
			}
		})
	}
}

// versionPinFiles is the pins port of version-pins-validate: every file that
// holds a pin, named by its own file name, never a glob such as `**/*.json`.
var versionPinFiles = []string{
	"putnami.workspace.json",
	"putnami.lock.json",
	"go.work",
	"package.json",
	"**/package.json",
	"**/go.mod",
	"!**/.gen/**",
}

// TestTheVersionPinCheckRunsOnceAndKeysTheFilesThatHoldPins pins how validate
// reaches the version pin check: one workspace-once step, whose task runs the
// validate version-pins job of the runtime. Its pins port names each file that
// holds a pin, and the task keys the extension pins of putnami.workspace.json
// and putnami.lock.json, since they are what it compares.
func TestTheVersionPinCheckRunsOnceAndKeysTheFilesThatHoldPins(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, feature, "version-pins-agree", "aligned-and-source-pins-pass")
	manifest := readManifest(t)
	command, found := manifest.Commands["validate"]
	if !found {
		t.Fatal("the manifest declares no validate command")
	}
	if command.Activation != "workspace-once" {
		t.Errorf("validate activation = %q, want workspace-once", command.Activation)
	}
	if len(command.Run) != 1 || command.Run[0].ID != "version-pins" || command.Run[0].Task != "version-pins-validate" {
		t.Fatalf("validate pipeline = %+v, want the one version-pins step", command.Run)
	}
	task, found := manifest.Tasks["version-pins-validate"]
	if !found {
		t.Fatal("the manifest declares no version-pins-validate task")
	}
	if !slices.Equal(task.Args, []string{"validate", "version-pins"}) {
		t.Errorf("args = %v, want the validate version-pins job", task.Args)
	}
	want := map[string]extension.TaskInputPort{
		// The project side names the root's manifest only so that it is not
		// empty: an empty side keys every file under the root.
		"root":           {From: "project", Files: []string{"putnami.workspace.json"}},
		"candidateFiles": {From: "runtime"},
		"pins":           {From: "workspace", Files: versionPinFiles},
	}
	if !reflect.DeepEqual(task.Inputs, want) {
		t.Errorf("inputs = %+v, want %+v", task.Inputs, want)
	}
	if task.ReadsNoExtensionPin() {
		t.Error("version-pins-validate declares extensionPins none, but it compares the extension pins: a moved pin would replay a stale verdict")
	}
	if !task.Cache.IsEnabled() || !task.Cache.NoOutput {
		t.Errorf("cache = %+v, want enabled with noOutput: the key holds every file the task reads", task.Cache)
	}
}
