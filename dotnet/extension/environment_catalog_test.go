package dotnet

import (
	"reflect"
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks/stackstest"
)

const manifestFile = "putnami.extension.json"

// msbuildProperties are the MSBuild properties a workspace writes in
// Directory.Build.props.
var msbuildProperties = []string{
	"Configuration", "Platform", "TreatWarningsAsErrors", "WarningsAsErrors", "NoWarn", "WarningLevel",
	"ContinuousIntegrationBuild", "Deterministic", "Optimize", "DebugType", "DebugSymbols", "DefineConstants",
	"LangVersion", "Nullable", "TargetFramework", "TargetFrameworks", "RuntimeIdentifier", "RuntimeIdentifiers",
	"Version", "VersionPrefix", "VersionSuffix", "AssemblyVersion", "FileVersion", "InformationalVersion",
	"SourceRevisionId", "AnalysisLevel", "AnalysisMode", "EnforceCodeStyleInBuild", "GenerateDocumentationFile",
	"RestoreLockedMode", "RestorePackagesWithLockFile", "NuGetLockFilePath", "RestoreSources",
	"RestoreAdditionalProjectSources", "OutputPath", "BaseOutputPath", "BaseIntermediateOutputPath",
	"IntermediateOutputPath", "MSBuildTreatWarningsAsErrors",
}

// nugetCredentials leaves the credentials of a NuGet.Config out of its digest.
var nugetCredentials = []proto.MachineFileExclude{{Kind: proto.MachineFileExcludeXML, Match: []string{"configuration/packageSourceCredentials", "configuration/apikeys"}}}

func variables() map[string]proto.EnvironmentVariable {
	out := map[string]proto.EnvironmentVariable{
		"DOTNET_ROLL_FORWARD":               {Class: "setting"},
		"DOTNET_ROLL_FORWARD_TO_PRERELEASE": {Class: "setting"},
		"DOTNET_ENVIRONMENT":                {Class: "setting"},
		"ASPNETCORE_ENVIRONMENT":            {Class: "setting"},
		"DOTNET_ROOT":                       {Class: "machine"},
		"DOTNET_HOST_PATH":                  {Class: "machine"},
		"MSBuildSDKsPath":                   {Class: "machine"},
		"MSBuildExtensionsPath":             {Class: "machine"},
		"MSBUILD_EXE_PATH":                  {Class: "machine"},
		"DOTNET_MSBUILD_SDK_RESOLVER_*":     {Class: "machine"},
		"NUGET_PLUGIN_PATHS":                {Class: "machine"},
		"ASDF_*_VERSION":                    {Class: "machine"},
		"ASDF_DATA_DIR":                     {Class: "machine"},
		"ASDF_DIR":                          {Class: "machine"},
		"MISE_*":                            {Class: "machine"},
		"DOTNET_CLI_TELEMETRY_OPTOUT":       {Class: "location", Evidence: "Telemetry only."},
		"DOTNET_NOLOGO":                     {Class: "location", Evidence: "Banner text only."},
		"DOTNET_SKIP_FIRST_TIME_EXPERIENCE": {Class: "location", Evidence: "First-run messages only."},
		"DOTNET_CLI_UI_LANGUAGE":            {Class: "location", Evidence: "Message language only; the extension reads TRX and coverage files."},
		"DOTNET_CLI_HOME":                   {Class: "location", Evidence: "Locates the CLI's first-run marker and tool caches."},
		"DOTNET_PROCESSOR_COUNT":            {Class: "location", Evidence: "A CPU budget the stack core sets: timing only."},
		"DOTNET_GC*":                        {Class: "machine"},
		"DOTNET_gc*":                        {Class: "machine"},
		"DOTNET_Tiered*":                    {Class: "machine"},
		"NUGET_PACKAGES":                    {Class: "location", Evidence: "The global packages folder holds packages by id and version; packages.lock.json verifies their content hash, and an unlocked project keys its registry configuration."},
		"NUGET_HTTP_CACHE_PATH":             {Class: "location", Evidence: "An HTTP cache of what the sources serve."},
		"NUGET_PLUGINS_CACHE_PATH":          {Class: "location", Evidence: "A cache of credential plugin answers."},
		"NUGET_SCRATCH":                     {Class: "location", Evidence: "Temporary files."},
		"MSBUILDDISABLENODEREUSE":           {Class: "location", Evidence: "Node reuse changes timing only."},
		"MSBUILDNOINPROCNODE":               {Class: "location", Evidence: "Node placement changes timing only."},
		"NUGET_CERT_REVOCATION_MODE":        {Class: "source", Evidence: "packages.lock.json records the content hash of every package and restore refuses a mismatch; a project without it keys its NuGet.Config files."},
		"NuGetPackageSourceCredentials_*":   {Class: "credential"},
		"VSS_NUGET_EXTERNAL_FEED_ENDPOINTS": {Class: "credential"},
		"VSS_NUGET_ACCESSTOKEN":             {Class: "credential"},
		"SSH_AUTH_SOCK":                     {Class: "credential"},
		// A test or a package step that talks to Docker reads its daemon.
		"DOCKER_HOST":       {Class: "machine"},
		"DOCKER_CONTEXT":    {Class: "machine"},
		"DOCKER_CERT_PATH":  {Class: "machine"},
		"DOCKER_TLS_VERIFY": {Class: "machine"},
		"TESTCONTAINERS_*":  {Class: "machine"},
		"DOCKER_CONFIG":     {Class: "credential"},
	}
	for _, name := range msbuildProperties {
		out[name] = proto.EnvironmentVariable{Class: "setting", File: "Directory.Build.props", Entry: "<PropertyGroup><" + name + ">"}
	}
	return out
}

// inventory is everything the dotnet CLI, MSBuild and NuGet read of the
// environment.
var inventory = stackstest.Inventory{
	Catalog: proto.EnvironmentCatalog{
		Variables: variables(),
		MachineFiles: []proto.MachineFile{
			{Path: "{home}/.nuget/NuGet/NuGet.Config", Exclude: nugetCredentials},
			{Path: "{env:NUGET_COMMON_APPLICATION_DATA}/NuGet/Config/NuGet.Config", Default: "/etc/opt/NuGet/Config/NuGet.Config", Exclude: nugetCredentials},
			{Path: "{ancestors}/NuGet.Config", Exclude: nugetCredentials},
			{Path: "{ancestors}/NuGet.config", Exclude: nugetCredentials},
			{Path: "{ancestors}/nuget.config", Exclude: nugetCredentials},
			{Path: "{ancestors}/Directory.Build.props"},
			{Path: "{ancestors}/Directory.Build.targets"},
			{Path: "{ancestors}/Directory.Build.rsp"},
			{Path: "{ancestors}/Directory.Packages.props"},
			{Path: "{ancestors}/global.json"},
			{Path: "{ancestors}/.editorconfig"},
			{Path: "{home}/.tool-versions"},
		},
		PathTools: []string{"dotnet", "git"},
		Sources:   map[string]proto.EnvironmentSource{"nuget": {Lockfiles: []string{"packages.lock.json"}, Verifies: "bytes"}},
	},
	// MSBuild reads every variable as a property: a variable the catalog
	// leaves out never reaches a cached task.
	NotCataloged: []string{"BuildNumber", "MyCustomProperty", "DOTNET_CLI_TELEMETRY_SESSIONID"},
}

// dotnetTasks are the cached tasks that run dotnet.
var dotnetTasks = []string{"build-run", "lint-run", "package-docker", "test-run"}

func TestTheCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, feature, "environment-catalog", "the-catalog-matches-the-inventory")
	stackstest.CheckInventory(t, manifestFile, inventory)
	for _, task := range dotnetTasks {
		if decl := stackstest.ReadManifest(t, manifestFile).Tasks[task].Declares; decl == nil || !slices.Contains(decl.Effects, "network") {
			t.Errorf("%s runs dotnet and declares no network effect, so a credential would never reach it", task)
		}
	}
}

func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, feature, "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	want := map[string][]string{
		"DOTNET_ROLL_FORWARD":               dotnetTasks,
		"DOTNET_ROLL_FORWARD_TO_PRERELEASE": dotnetTasks,
		"DOTNET_ENVIRONMENT":                {"test-run"},
		"ASPNETCORE_ENVIRONMENT":            {"test-run"},
	}
	if got := stackstest.SettingTasks(t, manifestFile); !reflect.DeepEqual(got, want) {
		t.Errorf("setting tasks = %v, want %v", got, want)
	}
	if got := stackstest.TasksReading(t, manifestFile, "**/Directory.Build.props"); !slices.Equal(got, dotnetTasks) {
		t.Errorf("the tasks that read Directory.Build.props = %v, want %v", got, dotnetTasks)
	}
}

func TestAnUnlockedProjectKeysItsNuGetConfig(t *testing.T) {
	spectest.Proves(t, feature, "unlocked-sources-are-keyed", "a-nuget-config-source-re-keys-an-unlocked-project")
	for _, file := range []string{"**/NuGet.Config", "**/NuGet.config", "**/nuget.config"} {
		if got := stackstest.TasksReading(t, manifestFile, file); !slices.Equal(got, dotnetTasks) {
			t.Errorf("the tasks that read the sources of %s = %v, want %v", file, got, dotnetTasks)
		}
	}
	nugetConfigs := 0
	for _, file := range stackstest.ReadManifest(t, manifestFile).Environment.MachineFiles {
		if !slices.Contains([]string{"NuGet.Config", "NuGet.config", "nuget.config"}, lastSegment(file.Path)) {
			continue
		}
		nugetConfigs++
		// The package sources stay in the file's digest; only the
		// credentials and API keys are out.
		if !reflect.DeepEqual(file.Exclude, nugetCredentials) {
			t.Errorf("%s leaves %+v out of its digest, want its credentials alone", file.Path, file.Exclude)
		}
	}
	if nugetConfigs != 5 {
		t.Errorf("the catalog names %d NuGet.Config files, want the user's, the machine's and the three spellings above the workspace", nugetConfigs)
	}
}

func lastSegment(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

func TestAnInheritedConfigurationNamesDirectoryBuildProps(t *testing.T) {
	spectest.Proves(t, feature, "inherited-settings-are-refused", "an-inherited-configuration-names-directory-build-props")
	catalog := stackstest.ReadManifest(t, manifestFile).Environment
	stackstest.CheckRefusal(t, catalog, "Configuration", "Directory.Build.props", "DOTNET_ROOT", "DOTNET_gcServer")
}
