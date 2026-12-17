package configextract

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"

	protocfg "go.putnami.dev/protocol/config"
	"go.putnami.dev/protocol/features/spectest"
)

// writeTree writes files under root, creating their directories.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// withModuleProxy runs the locator's go commands against a module proxy
// directory and a module cache of the test's own, so no test reaches the
// network or the machine's module cache. extra adds GOFLAGS.
func withModuleProxy(t *testing.T, proxy string, extra string) {
	t.Helper()
	cache := t.TempDir()
	previous := goCommandEnv
	t.Cleanup(func() { goCommandEnv = previous })
	goCommandEnv = func(projectPath, goBinary string) []string {
		env := previous(projectPath, goBinary)
		return append(env,
			"GOPROXY=file://"+filepath.ToSlash(proxy),
			"GOSUMDB=off",
			"GONOSUMDB=*",
			"GOPRIVATE=",
			"GOMODCACHE="+cache,
			"GOFLAGS=-modcacherw "+extra,
		)
	}
}

// publish writes a module version into a file-based module proxy.
func publish(t *testing.T, proxy, path, version string, files map[string]string) {
	t.Helper()
	src := t.TempDir()
	writeTree(t, src, files)
	escaped, err := module.EscapePath(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(proxy, filepath.FromSlash(escaped), "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	zipFile, err := os.Create(filepath.Join(dir, version+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	if err := modzip.CreateFromDir(zipFile, module.Version{Path: path, Version: version}, src); err != nil {
		t.Fatal(err)
	}
	if err := zipFile.Close(); err != nil {
		t.Fatal(err)
	}
	writeTree(t, dir, map[string]string{
		version + ".mod":  files["go.mod"],
		version + ".info": `{"Version":"` + version + `","Time":"2026-01-01T00:00:00Z"}`,
	})
	list, _ := os.ReadFile(filepath.Join(dir, "list"))
	if err := os.WriteFile(filepath.Join(dir, "list"), append(list, []byte(version+"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// serverModule is a module other than the project's. Its config type uses a
// type of its own package and a type of a third module imported without an
// alias, whose package name differs from its import path. A file outside the
// fixed build platform and an ignored file declare decoys.
var serverModule = map[string]string{
	"go.mod": "module example.com/server\n\ngo 1.21\n\nrequire example.com/tls v1.0.0\n",
	"server.go": `package server

import (
	"time"

	"example.com/tls"
)

// Config is the server block.
type Config struct {
	Port     int           ` + "`json:\"port\" default:\"8080\" env:\"PORT\"`" + `
	Timeout  time.Duration ` + "`json:\"timeout\" default:\"30s\"`" + `
	Token    string        ` + "`json:\"token\" sensitive:\"true\"`" + `
	DevKey   string        ` + "`json:\"devKey\" default:\"dev\" productionUnsafeDefault:\"true\"`" + `
	Limits   Limits        ` + "`json:\"limits\"`" + `
	TLS      tlsconf.Settings ` + "`json:\"tls\"`" + `
	internal string
}
`,
	"limits_linux.go": `package server

type Limits struct {
	MaxBody int64 ` + "`json:\"maxBody\"`" + `
}
`,
	"a_windows.go": `package server

type Limits struct {
	Windows string ` + "`json:\"windows\"`" + `
}
`,
	"ignored.go": `//go:build ignore

package server

type Limits struct {
	Wrong string ` + "`json:\"wrong\"`" + `
}
`,
	"server_test.go": `package server

type Config struct{ Test string }
`,
}

// tlsModule declares package tlsconf at import path example.com/tls.
var tlsModule = map[string]string{
	"go.mod": "module example.com/tls\n\ngo 1.21\n",
	"tls.go": `package tlsconf

type Settings struct {
	KeyFile string ` + "`json:\"keyFile\" sensitive:\"true\"`" + `
}
`,
}

const appSource = `package main

import (
	"go.putnami.dev/config"
	"example.com/server"
)

var Cfg = config.Config[server.Config]("server")
`

// assertServerBlock checks that the server block lists the fields of a type
// declared in another module, with its sensitivity, and that the write policy
// refuses a member outside the type and a sensitive member, and accepts the
// others.
func assertServerBlock(t *testing.T, blocks []protocfg.Block) {
	t.Helper()
	if len(blocks) != 1 || blocks[0].Path != "server" {
		t.Fatalf("blocks = %+v, want the server block", blocks)
	}
	fields := blocks[0].Fields
	want := []string{"port", "timeout", "token", "devKey", "limits", "tls"}
	if len(fields) != len(want) {
		t.Fatalf("server fields = %+v, want %v", fields, want)
	}
	for i, name := range want {
		if fields[i].Name != name {
			t.Fatalf("server field %d = %q, want %q", i, fields[i].Name, name)
		}
	}
	if port := fields[0]; port.Type != protocfg.FieldTypeInt || port.Default != "8080" || port.Env != "PORT" {
		t.Errorf("port = %+v", port)
	}
	if timeout := fields[1]; timeout.Type != protocfg.FieldTypeDuration {
		t.Errorf("timeout = %+v, want a duration", timeout)
	}
	if token := fields[2]; !token.Sensitive {
		t.Errorf("token = %+v, want sensitive", token)
	}
	if devKey := fields[3]; !devKey.ProductionUnsafeDefault {
		t.Errorf("devKey = %+v, want productionUnsafeDefault", devKey)
	}
	if limits := fields[4]; limits.Type != protocfg.FieldTypeObject || len(limits.Fields) != 1 || limits.Fields[0].Name != "maxBody" {
		t.Errorf("limits = %+v, want the maxBody field the linux/amd64 build reads", limits)
	}
	tls := fields[5]
	if tls.Type != protocfg.FieldTypeObject || len(tls.Fields) != 1 || tls.Fields[0].Name != "keyFile" || !tls.Fields[0].Sensitive {
		t.Errorf("tls = %+v, want the sensitive keyFile of a third module", tls)
	}

	manifest := &protocfg.SchemaManifest{AppName: "app", Configs: blocks}
	write := func(values map[string]any) []string {
		var codes []string
		for _, d := range protocfg.ValidateConfigEntryAgainstSchema(&protocfg.ConfigEntry{Path: "server", Values: values}, manifest) {
			codes = append(codes, d.Code)
		}
		return codes
	}
	if codes := write(map[string]any{"port": 9090, "timeout": "5s", "limits": map[string]any{"maxBody": 10}}); len(codes) != 0 {
		t.Errorf("a write of the type's members was refused: %v", codes)
	}
	if codes := write(map[string]any{"notAField": true}); len(codes) == 0 {
		t.Error("a member outside the type was accepted")
	}
	if codes := write(map[string]any{"token": "plaintext"}); len(codes) == 0 {
		t.Error("a sensitive member was accepted as plaintext")
	}
	if codes := write(map[string]any{"tls": map[string]any{"keyFile": "plaintext"}}); len(codes) == 0 {
		t.Error("a nested sensitive member of a third module was accepted as plaintext")
	}
}

func replacedWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTree(t, filepath.Join(root, "libs", "server"), serverModule)
	writeTree(t, filepath.Join(root, "libs", "tls"), tlsModule)
	project := filepath.Join(root, "apps", "app")
	writeTree(t, project, map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.21\n\nrequire (\n\texample.com/server v1.0.0\n\texample.com/tls v1.0.0\n)\n\n" +
			"replace (\n\texample.com/server => ../../libs/server\n\texample.com/tls => ../../libs/tls\n)\n",
		"main.go": appSource,
	})
	return project
}

func TestExtractFromProject_TypeOfAWorkspaceModuleThroughReplace(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "types-of-other-modules", "the-go-extension-resolves-types-of-other-modules")
	withModuleProxy(t, t.TempDir(), "")

	blocks, err := extractFromProject(replacedWorkspace(t))
	if err != nil {
		t.Fatal(err)
	}
	assertServerBlock(t, blocks)
}

// The go.work that governs the project wins over an inherited GOWORK=off, as
// it does for the extension's builds, and its own replace directives apply.
func TestExtractFromProject_TypeOfAModuleTheGoWorkUsesOrReplaces(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "types-of-other-modules", "the-go-extension-resolves-types-of-other-modules")
	withModuleProxy(t, t.TempDir(), "")
	t.Setenv("GOWORK", "off")
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.work": "go 1.21\n\nuse (\n\t./apps/app\n\t./libs/server\n)\n\nreplace example.com/tls => ./libs/tls\n",
	})
	writeTree(t, filepath.Join(root, "libs", "server"), serverModule)
	writeTree(t, filepath.Join(root, "libs", "tls"), tlsModule)
	writeTree(t, filepath.Join(root, "apps", "app"), map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.21\n",
		"main.go": appSource,
	})

	blocks, err := extractFromProject(filepath.Join(root, "apps", "app"))
	if err != nil {
		t.Fatal(err)
	}
	assertServerBlock(t, blocks)
}

// A required module the module cache lacks is downloaded, at the version a
// versioned replace selects.
func TestExtractFromProject_TypeOfARequiredModuleIsDownloaded(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "types-of-other-modules", "the-go-extension-resolves-types-of-other-modules")
	proxy := t.TempDir()
	publish(t, proxy, "example.com/tls", "v1.0.0", tlsModule)
	publish(t, proxy, "example.com/server", "v1.0.0", map[string]string{
		"go.mod":    "module example.com/server\n\ngo 1.21\n",
		"server.go": "package server\n\ntype Config struct {\n\tOld string `json:\"old\"`\n}\n",
	})
	publish(t, proxy, "example.com/server", "v1.2.0", serverModule)
	withModuleProxy(t, proxy, "-mod=mod")
	project := writeProject(t, map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.21\n\nrequire example.com/server v1.0.0\n\n" +
			"replace example.com/server v1.0.0 => example.com/server v1.2.0\n",
		"main.go": appSource,
	})

	blocks, err := extractFromProject(project)
	if err != nil {
		t.Fatal(err)
	}
	assertServerBlock(t, blocks)
}

// A module of the build list whose sources cannot be downloaded fails the
// extraction, rather than leave the block opaque.
func TestExtractFromProject_AnUndownloadableModuleFailsTheExtraction(t *testing.T) {
	proxy := t.TempDir()
	publish(t, proxy, "example.com/server", "v1.2.0", serverModule)
	publish(t, proxy, "example.com/tls", "v1.0.0", tlsModule)
	// The proxy answers the module's go.mod, so the build list resolves, but
	// not its sources.
	if err := os.Remove(filepath.Join(proxy, "example.com", "server", "@v", "v1.2.0.zip")); err != nil {
		t.Fatal(err)
	}
	withModuleProxy(t, proxy, "-mod=mod")
	project := writeProject(t, map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.21\n\nrequire example.com/server v1.2.0\n",
		"main.go": appSource,
	})

	_, err := extractFromProject(project)
	if err == nil || !strings.Contains(err.Error(), "example.com/server") {
		t.Fatalf("err = %v, want a failure that names example.com/server", err)
	}
}

// A standard library type stays an opaque object.
func TestExtractFromProject_StandardLibraryTypeStaysOpaque(t *testing.T) {
	withModuleProxy(t, t.TempDir(), "")
	project := writeProject(t, map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.21\n",
		"main.go": `package main

import (
	"net/url"

	"go.putnami.dev/config"
)

type App struct {
	Endpoint url.URL ` + "`json:\"endpoint\"`" + `
}

var Cfg = config.Config[App]("app")
`,
	})

	blocks, err := extractFromProject(project)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, ok := findField(blocks[0].Fields, "endpoint")
	if !ok || endpoint.Type != protocfg.FieldTypeObject || endpoint.Fields != nil {
		t.Fatalf("endpoint = %+v, want an opaque object", endpoint)
	}
}

// A workspace module whose path has no dot, as `putnami projects create`
// writes it, is a module like any other, not the standard library.
func TestExtractFromProject_TypeOfAModuleWithADotlessPath(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "types-of-other-modules", "the-go-extension-resolves-types-of-other-modules")
	withModuleProxy(t, t.TempDir(), "")
	root := t.TempDir()
	writeTree(t, filepath.Join(root, "libs", "my_lib"), map[string]string{
		"go.mod": "module my_lib\n\ngo 1.21\n",
		"lib.go": "package my_lib\n\ntype Settings struct {\n\tSecret string `json:\"secret\" sensitive:\"true\"`\n}\n",
	})
	project := filepath.Join(root, "apps", "my_app")
	writeTree(t, project, map[string]string{
		"go.mod": "module my_app\n\ngo 1.21\n\nrequire my_lib v0.0.0\n\nreplace my_lib => ../../libs/my_lib\n",
		"main.go": `package main

import (
	"go.putnami.dev/config"
	"my_lib"
)

var Cfg = config.Config[my_lib.Settings]("lib")
`,
	})

	blocks, err := extractFromProject(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 || len(blocks[0].Fields) != 1 || !blocks[0].Fields[0].Sensitive {
		t.Fatalf("blocks = %+v, want the sensitive secret of my_lib", blocks)
	}
}

// A vendored project reads the type from its vendor directory.
func TestExtractFromProject_TypeOfAVendoredModule(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "types-of-other-modules", "the-go-extension-resolves-types-of-other-modules")
	withModuleProxy(t, t.TempDir(), "")
	files := map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.21\n\nrequire (\n\texample.com/server v1.2.0\n\texample.com/tls v1.0.0\n)\n",
		"main.go": appSource,
		"vendor/modules.txt": "# example.com/server v1.2.0\n## explicit; go 1.21\nexample.com/server\n" +
			"# example.com/tls v1.0.0\n## explicit; go 1.21\nexample.com/tls\n",
	}
	for name, content := range serverModule {
		if name != "go.mod" && !strings.HasSuffix(name, "_test.go") {
			files["vendor/example.com/server/"+name] = content
		}
	}
	files["vendor/example.com/tls/tls.go"] = tlsModule["tls.go"]
	project := writeProject(t, files)

	blocks, err := extractFromProject(project)
	if err != nil {
		t.Fatal(err)
	}
	assertServerBlock(t, blocks)
}

// A module nested under the project's module path is another module: its type
// is read from its own directory.
func TestExtractFromProject_TypeOfAModuleNestedUnderTheProjectPath(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "types-of-other-modules", "the-go-extension-resolves-types-of-other-modules")
	withModuleProxy(t, t.TempDir(), "")
	project := writeProject(t, map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.21\n\nrequire example.com/app/sub v0.0.0\n\nreplace example.com/app/sub => ./sub\n",
		"main.go": `package main

import (
	"go.putnami.dev/config"
	"example.com/app/sub"
)

var Cfg = config.Config[sub.Settings]("sub")
`,
		"sub/go.mod": "module example.com/app/sub\n\ngo 1.21\n",
		"sub/sub.go": "package sub\n\ntype Settings struct {\n\tSecret string `json:\"secret\" sensitive:\"true\"`\n}\n",
	})

	blocks, err := extractFromProject(project)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 || len(blocks[0].Fields) != 1 || !blocks[0].Fields[0].Sensitive {
		t.Fatalf("blocks = %+v, want the sensitive secret of the nested module", blocks)
	}
}

// A non-primitive map key in a type of another module names the block that
// uses the type and the file that registers it.
func TestExtractFromProject_MapKeyErrorInAnotherModuleNamesTheBlock(t *testing.T) {
	withModuleProxy(t, t.TempDir(), "")
	root := t.TempDir()
	writeTree(t, filepath.Join(root, "libs", "server"), map[string]string{
		"go.mod":    "module example.com/server\n\ngo 1.21\n",
		"server.go": "package server\n\ntype Key struct{ A string }\n\ntype Config struct {\n\tBad map[Key]string `json:\"bad\"`\n}\n",
	})
	project := filepath.Join(root, "apps", "app")
	writeTree(t, project, map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.21\n\nrequire example.com/server v1.0.0\n\nreplace example.com/server => ../../libs/server\n",
		"main.go": appSource,
	})

	_, err := extractFromProject(project)
	if err == nil || !strings.Contains(err.Error(), "map key type") || !strings.Contains(err.Error(), `config block "server"`) {
		t.Fatalf("err = %v, want a map key failure that names the server block", err)
	}
}

func TestWriteArtifacts_TypeOfAnotherModuleIsDeterministic(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "types-of-other-modules", "the-go-extension-resolves-types-of-other-modules")
	withModuleProxy(t, t.TempDir(), "")
	project := replacedWorkspace(t)

	var previous [2][]byte
	for run := 0; run < 3; run++ {
		result, ok, err := WriteArtifacts(project, "app", "0.0.0", DefaultOutputPath)
		if err != nil || !ok {
			t.Fatalf("WriteArtifacts = %v, %v", ok, err)
		}
		var current [2][]byte
		for i, path := range []string{result.SchemaPath, result.JSONSchemaPath} {
			if current[i], err = os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
		}
		if run > 0 && (!bytes.Equal(current[0], previous[0]) || !bytes.Equal(current[1], previous[1])) {
			t.Fatalf("run %d wrote different schema bytes", run)
		}
		previous = current
	}
	if !bytes.Contains(previous[0], []byte(`"maxBody"`)) || bytes.Contains(previous[0], []byte(`"wrong"`)) || bytes.Contains(previous[0], []byte(`"windows"`)) {
		t.Fatalf("schema/config.json does not list the type's fields:\n%s", previous[0])
	}
}

// A package go list locates with an error, such as no file for the platform,
// is read from its directory; one it cannot locate fails.
func TestModuleLocator_ReadsALocatedPackageDespiteItsError(t *testing.T) {
	dir := t.TempDir()
	loc := &moduleLocator{projectModule: "example.com/app", command: func(args ...string) ([]byte, error) {
		switch args[len(args)-1] {
		case "example.com/linuxonly":
			return []byte(`{"Dir":"` + filepath.ToSlash(dir) + `","Error":{"Err":"build constraints exclude all Go files"}}`), nil
		case "example.com/app/missing":
			return []byte(`{"Module":{"Path":"example.com/app","Main":true},"Error":{"Err":"no Go files"}}`), nil
		default:
			return []byte(`{"Error":{"Err":"cannot find module providing package"}}`), nil
		}
	}}
	if got, ok, err := loc.packageDir("example.com/linuxonly"); err != nil || !ok || got != filepath.ToSlash(dir) {
		t.Errorf("linuxonly = %q, %v, %v; want its directory", got, ok, err)
	}
	if _, ok, err := loc.packageDir("example.com/app/missing"); err != nil || ok {
		t.Errorf("a package of the project's own module = %v, %v; want not found and no error", ok, err)
	}
	if _, _, err := loc.packageDir("example.com/gone"); err == nil || !strings.Contains(err.Error(), "cannot find module") {
		t.Errorf("an unlocated package = %v; want the go command's error", err)
	}
}

// The go commands of the locator select files for buildContext's platform,
// whatever the host is.
func TestGoCommandEnv_PinsTheBuildPlatform(t *testing.T) {
	t.Setenv("GOOS", "darwin")
	t.Setenv("GOARCH", "arm64")
	t.Setenv("CGO_ENABLED", "1")
	// os/exec keeps the last value of a repeated variable.
	last := map[string]string{}
	for _, entry := range goCommandEnv(t.TempDir(), "go") {
		if name, value, ok := strings.Cut(entry, "="); ok {
			last[name] = value
		}
	}
	for name, want := range map[string]string{"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "0"} {
		if last[name] != want {
			t.Errorf("goCommandEnv sets %s=%q, want %q", name, last[name], want)
		}
	}
}

// A GOFLAGS that enables the race detector, which needs cgo, does not stop
// the locator, whose platform turns cgo off.
func TestExtractFromProject_RaceInGOFLAGS(t *testing.T) {
	withModuleProxy(t, t.TempDir(), "-race")

	blocks, err := extractFromProject(replacedWorkspace(t))
	if err != nil {
		t.Fatal(err)
	}
	assertServerBlock(t, blocks)
}

// A package name the file's imports do not spell is matched through their
// package clauses, never through the "C" or "unsafe" pseudo-packages.
func TestImportByPackageName_SkipsPseudoPackages(t *testing.T) {
	lib := t.TempDir()
	writeTree(t, lib, map[string]string{"lib.go": "package tlsconf\n\ntype Settings struct{ KeyFile string }\n"})
	var listed []string
	reg := newTypeRegistry(t.TempDir(), "example.com/app")
	reg.modules = &moduleLocator{projectModule: "example.com/app", command: func(args ...string) ([]byte, error) {
		path := args[len(args)-1]
		listed = append(listed, path)
		return []byte(`{"Dir":"` + filepath.ToSlash(lib) + `"}`), nil
	}}
	pf := &parsedFile{unaliased: []string{"C", "unsafe", "example.com/tls"}}
	if path, ok := reg.importByPackageName(pf, "tlsconf"); !ok || path != "example.com/tls" {
		t.Fatalf("importByPackageName = %q, %v; want example.com/tls", path, ok)
	}
	if len(listed) != 1 || listed[0] != "example.com/tls" {
		t.Errorf("go list ran for %v, want example.com/tls alone", listed)
	}
}
