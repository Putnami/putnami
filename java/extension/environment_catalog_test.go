package java

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/stacks"
	"go.putnami.dev/tooling/stacks/stackstest"
)

const manifestFile = "putnami.extension.json"

// environmentFeature is the feature of the environment Java tasks run with.
const environmentFeature = "java/java-environment"

// servers leaves the credentials of a Maven settings.xml out of its digest.
var servers = []proto.MachineFileExclude{{Kind: proto.MachineFileExcludeXML, Match: []string{"settings/servers"}}}

// inventory is everything Maven, Gradle and the JDK read of the environment.
var inventory = stackstest.Inventory{
	Catalog: proto.EnvironmentCatalog{
		Variables: map[string]proto.EnvironmentVariable{
			"MAVEN_ARGS": {Class: "setting", File: ".mvn/maven.config", Entry: "one Maven option per line"},
			// The JVM options a person sets for a machine, its memory, its
			// certificate store or its proxy, are machine values.
			"MAVEN_OPTS":                   {Class: "machine"},
			"GRADLE_OPTS":                  {Class: "machine"},
			"JAVA_OPTS":                    {Class: "machine"},
			"JAVA_TOOL_OPTIONS":            {Class: "machine"},
			"JDK_JAVA_OPTIONS":             {Class: "machine"},
			"_JAVA_OPTIONS":                {Class: "machine"},
			"JAVA_HOME":                    {Class: "machine"},
			"MAVEN_HOME":                   {Class: "machine"},
			"M2_HOME":                      {Class: "machine"},
			"ANDROID_HOME":                 {Class: "machine"},
			"ANDROID_SDK_ROOT":             {Class: "machine"},
			"ANDROID_NDK_HOME":             {Class: "machine"},
			"SDKMAN_DIR":                   {Class: "machine"},
			"JENV_VERSION":                 {Class: "machine"},
			"ASDF_*_VERSION":               {Class: "machine"},
			"ASDF_DATA_DIR":                {Class: "machine"},
			"ASDF_DIR":                     {Class: "machine"},
			"MISE_*":                       {Class: "machine"},
			"MAVEN_REPO_LOCAL":             {Class: "location", Evidence: "Maven's local repository holds artifacts by coordinate; the registry configuration that fills it is keyed."},
			"ORG_GRADLE_PROJECT_*Username": {Class: "credential"},
			"ORG_GRADLE_PROJECT_*Password": {Class: "credential"},
			"SSH_AUTH_SOCK":                {Class: "credential"},
			// A test or a package step that talks to Docker reads its daemon.
			"DOCKER_HOST":       {Class: "machine"},
			"DOCKER_CONTEXT":    {Class: "machine"},
			"DOCKER_CERT_PATH":  {Class: "machine"},
			"DOCKER_TLS_VERIFY": {Class: "machine"},
			"TESTCONTAINERS_*":  {Class: "machine"},
			"DOCKER_CONFIG":     {Class: "credential"},
			"GIT_ASKPASS":       {Class: "credential"},
		},
		MachineFiles: []proto.MachineFile{
			{Path: "{home}/.m2/settings.xml", Exclude: servers},
			{Path: "{env:MAVEN_HOME}/conf/settings.xml", Default: "/usr/share/maven/conf/settings.xml", Exclude: servers},
			{Path: "/etc/maven/settings.xml", Exclude: servers},
			{Path: "{home}/.m2/toolchains.xml"},
			{Path: "{env:MAVEN_HOME}/conf/toolchains.xml", Default: "/usr/share/maven/conf/toolchains.xml"},
			{Path: "{home}/.m2/extensions.xml"},
			{Path: "{ancestors}/.mvn/maven.config"},
			{Path: "{ancestors}/.mvn/jvm.config"},
			{Path: "{ancestors}/.mvn/extensions.xml"},
			{Path: "{ancestors}/settings.gradle"},
			{Path: "{ancestors}/settings.gradle.kts"},
			{Path: "{ancestors}/.editorconfig"},
			{Path: "{home}/.tool-versions"},
			{Path: "{ancestors}/.tool-versions"},
			{Path: "{ancestors}/.java-version"},
		},
		Fixed:     map[string]string{"MAVEN_SKIP_RC": "1", "GRADLE_USER_HOME": "{workspaceRoot}/.putnami/gradle"},
		PathTools: []string{"javac", "java", "mvn", "git"},
		Sources: map[string]proto.EnvironmentSource{
			"maven":  {Verifies: "none"},
			"gradle": {Lockfiles: []string{"gradle.lockfile", "settings-gradle.lockfile", "gradle/dependency-locks/*.lockfile"}, Verifies: "none"},
		},
	},
	// The extension sets the JDK it selects and the Android SDK it provides.
	SetByExtension: []string{"PATH"},
	// A Gradle project property other than a repository credential belongs
	// in gradle.properties; a variable a settings.xml or a build script reads
	// reaches a task only as a declared capability.
	NotCataloged: []string{"ORG_GRADLE_PROJECT_version", "ORG_GRADLE_PROJECT_signingKey", "MAVEN_REPO_TOKEN"},
}

// javaTasks are the cached tasks that run Maven or Gradle.
var javaTasks = []string{"build-run", "lint-run", "package-docker", "test-run"}

func TestTheCatalogMatchesTheInventory(t *testing.T) {
	spectest.Proves(t, environmentFeature, "environment-catalog", "the-catalog-matches-the-inventory")
	stackstest.CheckInventory(t, manifestFile, inventory)
	for _, task := range javaTasks {
		if decl := stackstest.ReadManifest(t, manifestFile).Tasks[task].Declares; decl == nil || !slices.Contains(decl.Effects, "network") {
			t.Errorf("%s runs Maven or Gradle and declares no network effect, so a credential would never reach it", task)
		}
	}
}

func TestEachSettingReKeysExactlyItsTasks(t *testing.T) {
	spectest.Proves(t, environmentFeature, "settings-re-key-the-tasks-that-run-them", "each-setting-re-keys-exactly-its-tasks")
	// The one setting of the catalog, MAVEN_ARGS, is written in
	// .mvn/maven.config: no task reads an option setting, and the native files
	// the tools read are inputs of every task that runs them.
	if got := stackstest.SettingTasks(t, manifestFile); len(got) != 0 {
		t.Errorf("setting tasks = %v, want none", got)
	}
	for _, file := range []string{".mvn/maven.config", ".mvn/jvm.config", "gradle.properties"} {
		if got := stackstest.TasksReading(t, manifestFile, file); !slices.Equal(got, javaTasks) {
			t.Errorf("the tasks that read %s = %v, want %v", file, got, javaTasks)
		}
	}
}

func TestMavenTasksKeyTheirSettingsXMLWithoutServers(t *testing.T) {
	spectest.Proves(t, environmentFeature, "unlocked-sources-are-keyed", "a-settings-xml-mirror-re-keys-maven-tasks")
	spectest.Proves(t, environmentFeature, "unlocked-sources-are-keyed", "a-servers-change-keeps-the-key")
	catalog := stackstest.ReadManifest(t, manifestFile).Environment
	settings := 0
	for _, file := range catalog.MachineFiles {
		if filepath.Base(file.Path) != "settings.xml" {
			continue
		}
		settings++
		// The mirrors, profiles and repositories of the file stay in its
		// digest; only its servers, which hold the credentials, are out.
		if !reflect.DeepEqual(file.Exclude, servers) {
			t.Errorf("%s leaves %+v out of its digest, want its servers alone", file.Path, file.Exclude)
		}
	}
	if settings != 3 {
		t.Errorf("the catalog names %d settings.xml files, want the user's, the installation's and /etc/maven's", settings)
	}
	if catalog.Sources["maven"].Verifies != proto.SourceVerifiesNone {
		t.Errorf("Maven pins no content, so its registry configuration is keyed: %+v", catalog.Sources["maven"])
	}
	for _, file := range []string{"pom.xml", "*/pom.xml"} {
		if got := stackstest.TasksReading(t, manifestFile, file); !slices.Equal(got, javaTasks) {
			t.Errorf("the tasks that read the repositories of %s = %v, want %v", file, got, javaTasks)
		}
	}
}

func TestGradleTasksKeyTheirRepositories(t *testing.T) {
	spectest.Proves(t, environmentFeature, "unlocked-sources-are-keyed", "a-gradle-repository-change-re-keys-gradle-tasks")
	for _, file := range []string{"settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts", "gradle/*.versions.toml"} {
		if got := stackstest.TasksReading(t, manifestFile, file); !slices.Equal(got, javaTasks) {
			t.Errorf("the tasks that read the repositories of %s = %v, want %v", file, got, javaTasks)
		}
	}
	catalog := stackstest.ReadManifest(t, manifestFile).Environment
	if catalog.Fixed["GRADLE_USER_HOME"] != "{workspaceRoot}/.putnami/gradle" {
		t.Errorf("Gradle reads no user init script that would add a repository: GRADLE_USER_HOME = %q", catalog.Fixed["GRADLE_USER_HOME"])
	}
}

func TestTheJDKCheckReadsJavaHome(t *testing.T) {
	spectest.Proves(t, environmentFeature, "the-jdk-check-reads-java-home", "javac-of-java-home-is-the-checked-javac")
	tc := stack(t).Profile.Toolchain
	home := t.TempDir()
	stackstest.WriteFile(t, home, "bin/javac", "#!/bin/sh\necho 'javac 21.0.5' >&2\n")
	bin := t.TempDir()
	stackstest.WriteFile(t, bin, "javac", "#!/bin/sh\necho 'javac 17.0.2' >&2\n")
	for _, f := range []string{filepath.Join(home, "bin", "javac"), filepath.Join(bin, "javac")} {
		if err := os.Chmod(f, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	expected := stacks.Expected{Version: "21.0.5", Source: ".java-version"}
	got, err := tc.Select(context.Background(), bin, expected, []string{"PATH=" + bin, "JAVA_HOME=" + home})
	if err != nil || got.Verdict.Fail {
		t.Fatalf("the check reads the javac of JAVA_HOME, which Maven and Gradle run: %+v %v", got, err)
	}
	if path, ok := stacks.LookPathIn(got.Env, "javac"); !ok || path != filepath.Join(home, "bin", "javac") {
		t.Errorf("the steps find the javac of JAVA_HOME first: %s", path)
	}
}

func TestAnInheritedMavenArgsNamesMavenConfig(t *testing.T) {
	spectest.Proves(t, environmentFeature, "inherited-settings-are-refused", "an-inherited-maven-args-names-maven-config")
	catalog := stackstest.ReadManifest(t, manifestFile).Environment
	stackstest.CheckRefusal(t, catalog, "MAVEN_ARGS", ".mvn/maven.config", "JAVA_HOME", "MAVEN_OPTS", "JAVA_TOOL_OPTIONS")
}
