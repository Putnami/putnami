package test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// These tests pin the test identity: the manifest test-exec keys on names
// what the project's test binaries link from outside the project, by the
// content IDs of its packages and the versions of its modules.

// identityGoMod is the go.mod of the project of identityProject: it requires
// the workspace module example.com/dep and the external module
// example.com/ext.
const identityGoMod = "module example.com/a\n\ngo 1.25.7\n\nrequire (\n\texample.com/dep v0.0.0\n\texample.com/ext v1.2.0\n)\n"

// identityModules is what `go list -m` answers for the requirements of
// identityGoMod: dep is a workspace module, ext is selected at v1.3.0.
const identityModules = `{"Path": "example.com/dep", "Main": true}` + "\n" +
	`{"Path": "example.com/ext", "Version": "v1.3.0"}` + "\n"

// identityFixture is the listing of ../dep/...: the module example.com/dep
// with two packages, dep and dep/sub, which import fmt, unsafe and a package
// of example.com/ext.
func identityFixture() []listedPackage {
	ext := &listedModule{Path: "example.com/ext", Version: "v1.3.0"}
	dep := &listedModule{Path: "example.com/dep", Main: true}
	return []listedPackage{
		{ImportPath: "fmt", BuildID: "fmtAction/fmtContent", DepOnly: true, Standard: true},
		{ImportPath: "unsafe", DepOnly: true, Standard: true},
		{ImportPath: "example.com/ext/e", BuildID: "eAction/eContent", DepOnly: true, Module: ext},
		{ImportPath: "example.com/dep", BuildID: "depAction/depContent", GoFiles: []string{"dep.go"}, Module: dep},
		{ImportPath: "example.com/dep/sub", BuildID: "subAction/subContent", GoFiles: []string{"sub.go"}, Module: dep},
	}
}

// identityFixturePackages are the content IDs of identityFixture.
var identityFixturePackages = map[string]string{
	"fmt": "fmtContent", "unsafe": "", "example.com/ext/e": "eContent",
	"example.com/dep": "depContent", "example.com/dep/sub": "subContent",
}

// encodeListing prints entries as `go list -json` does: one object after the
// other.
func encodeListing(t *testing.T, entries []listedPackage) string {
	t.Helper()
	var b strings.Builder
	for _, entry := range entries {
		data, err := json.MarshalIndent(entry, "", "\t")
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

// identityGo answers the go commands of the identity and of a solo test run:
// `go env -json`, the module listing (go list -m), the identity listing,
// which it records, the module package listing, and `go test`, which it
// records and passes.
type identityGo struct {
	listing    string
	listingErr error
	modules    string
	listings   [][]string
	moduleArgs [][]string
	tests      [][]string
	envs       int
	// packages counts the module package listings, go list ./...
	packages int
}

func (g *identityGo) install(t *testing.T) {
	t.Helper()
	if g.modules == "" {
		g.modules = identityModules
	}
	mockGoCommandRaw(t, func(_ string, args []string, dir string, _ []string) ([]byte, error) {
		switch {
		case args[0] == "env":
			g.envs++
			return []byte(`{"GOARCH": "amd64", "GOOS": "linux", "GOVERSION": "go1.26.9"}` + "\n"), nil
		case args[0] == "list" && slices.Contains(args, "-m"):
			g.moduleArgs = append(g.moduleArgs, slices.Clone(args))
			return []byte(g.modules), nil
		case args[0] == "list" && slices.Contains(args, "-export"):
			g.listings = append(g.listings, slices.Clone(args))
			return []byte(g.listing), g.listingErr
		case args[0] == "list":
			g.packages++
			return []byte("example.com/" + filepath.Base(dir) + "\nexample.com/" + filepath.Base(dir) + "/x\n"), nil
		case args[0] == "test":
			g.tests = append(g.tests, slices.Clone(args))
			return []byte(testEvent("pass", "example.com/"+filepath.Base(dir), "", "") + "\n"), nil
		}
		return nil, fmt.Errorf("unexpected go %v", args)
	})
}

// identityProject lays out a workspace of the project a, whose go.mod holds
// identityGoMod, its Go dependency dep and its TypeScript dependency web, and
// returns a job context for a with params, its command output under a fresh
// directory.
func identityProject(t *testing.T, params pctx.Params) *pctx.Context {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "a")
	for _, d := range []string{dir, filepath.Join(root, "dep"), filepath.Join(root, "web")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, filepath.Join(dir, "go.mod"), identityGoMod)
	mustWrite(t, filepath.Join(root, "dep", "go.mod"), "module example.com/dep\n\ngo 1.25.7\n")
	mustWrite(t, filepath.Join(root, "web", "package.json"), "{}\n")
	if params == nil {
		params = pctx.Params{}
	}
	return &pctx.Context{
		WorkspaceRoot: root,
		OutputPath:    filepath.Join(t.TempDir(), "~test"),
		Project: pctx.Project{Name: "a", Path: "a", FullPath: dir, DependencyClosure: []pctx.ProjectRef{
			{ID: "a", Name: "a", Path: "a", FullPath: dir, Dependencies: []string{"dep", "web"}},
			{ID: "dep", Name: "dep", Path: "dep", FullPath: filepath.Join(root, "dep")},
			{ID: "web", Name: "web", Path: "web", FullPath: filepath.Join(root, "web")},
		}},
		Params: params,
	}
}

// runIdentity runs the identity job and returns its manifest's bytes.
func runIdentity(t *testing.T, ctx *pctx.Context) []byte {
	t.Helper()
	return runIdentityAs(t, ctx, "OK")
}

func decodeIdentity(t *testing.T, data []byte) IdentityManifest {
	t.Helper()
	var manifest IdentityManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("decode manifest %s: %v", data, err)
	}
	return manifest
}

func TestIdentityManifestNamesTheDependencyClosureByItsContentIDs(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "task-inputs", "the-identity-names-the-dependency-closure-by-its-content-ids")
	g := &identityGo{listing: encodeListing(t, identityFixture())}
	g.install(t)
	data := runIdentity(t, identityProject(t, nil))

	if !strings.HasSuffix(string(data), "}\n") {
		t.Fatalf("manifest %q does not end with a newline", data)
	}
	manifest := decodeIdentity(t, data)
	if manifest.Version != 2 || manifest.Go != "go1.26.9" || manifest.GOOS != "linux" || manifest.GOARCH != "amd64" {
		t.Fatalf("manifest header = %+v, want version 2 and the toolchain go env names", manifest)
	}
	if len(manifest.Flags) != 0 || manifest.Unresolved != "" {
		t.Fatalf("manifest = %+v, want no compile flag without race and a resolved identity", manifest)
	}
	if !mapsEqual(manifest.Packages, identityFixturePackages) {
		t.Fatalf("manifest packages = %v, want %v", manifest.Packages, identityFixturePackages)
	}
	// The workspace module is named by its packages; the external module by
	// the version the build selects, not the one go.mod requires.
	if want := map[string]string{"example.com/ext": "v1.3.0"}; !mapsEqual(manifest.Modules, want) {
		t.Fatalf("manifest modules = %v, want %v", manifest.Modules, want)
	}

	if len(g.moduleArgs) != 1 || !slices.Equal(g.moduleArgs[0][len(g.moduleArgs[0])-2:], []string{"example.com/dep", "example.com/ext"}) {
		t.Fatalf("module listings = %q, want one over the go.mod requirements", g.moduleArgs)
	}
	if len(g.listings) != 1 {
		t.Fatalf("identity listings = %q, want one", g.listings)
	}
	args := g.listings[0]
	for _, flag := range []string{"-e", "-trimpath", "-buildvcs=false", "-export", "-deps"} {
		if !slices.Contains(args, flag) {
			t.Errorf("identity listing %q lacks %s", args, flag)
		}
	}
	// The Go dependency alone: neither the project's own packages nor its
	// tests, which test-exec keys on as files, nor the TypeScript dependency.
	if slices.Contains(args, "-test") || slices.Contains(args, "./...") || args[len(args)-1] != "../dep/..." {
		t.Errorf("identity listing %q, want it to select ../dep/... alone, without -test", args)
	}
}

// TestIdentityIsIndependentOfListingOrderAndActionIDs pins what moves the
// manifest: a content ID of a listed package, and nothing else. The order go
// list prints in and the action ID half of a build ID leave it unchanged; a
// dependency's content ID moves it.
func TestIdentityIsIndependentOfListingOrderAndActionIDs(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "task-inputs", "the-identity-names-what-the-binaries-compile-to")
	base := identityFixture()
	shuffled := slices.Clone(base)
	slices.Reverse(shuffled)
	for i := range shuffled {
		if action, content, ok := strings.Cut(shuffled[i].BuildID, "/"); ok {
			shuffled[i].BuildID = "other" + action + "/" + content
		}
	}
	edited := identityFixture()
	for i := range edited {
		if edited[i].ImportPath == "example.com/dep/sub" {
			edited[i].BuildID = "subAction/subEdited"
		}
	}

	manifests := map[string][]byte{}
	for name, listing := range map[string][]listedPackage{"base": base, "shuffled": shuffled, "edited": edited} {
		g := &identityGo{listing: encodeListing(t, listing)}
		g.install(t)
		manifests[name] = runIdentity(t, identityProject(t, nil))
	}
	if string(manifests["shuffled"]) != string(manifests["base"]) {
		t.Fatalf("a reordered listing with other action IDs changed the manifest:\n%s\nvs\n%s", manifests["shuffled"], manifests["base"])
	}
	if string(manifests["edited"]) == string(manifests["base"]) {
		t.Fatalf("a dependency's new content ID left the manifest unchanged:\n%s", manifests["edited"])
	}
}

// TestIdentityListsWithTheCompileFlagsOfTheTestRun pins the flags the
// identity lists with: -race, which changes the compile of every package,
// when the run passes it, and no coverage flag, which instruments only the
// project's own packages. The test run still compiles with its coverage
// flags, and two runs share an identity exactly when they share -race.
func TestIdentityListsWithTheCompileFlagsOfTheTestRun(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "task-inputs", "the-identity-lists-with-the-compile-flags-of-the-run")
	t.Setenv(envDatabaseTestBindings, "")
	cases := []struct {
		name   string
		params pctx.Params
		listed []string
		tested []string
	}{
		{name: "default", tested: []string{"-cover", "-coverpkg", "example.com/a,example.com/a/x"}},
		{name: "coverage off", params: pctx.Params{"coverage": json.RawMessage("false")}},
		{name: "atomic", params: pctx.Params{"covermode": json.RawMessage(`"atomic"`)},
			tested: []string{"-cover", "-coverpkg", "example.com/a,example.com/a/x", "-covermode", "atomic"}},
		{name: "race", params: pctx.Params{"race": json.RawMessage("true")}, listed: []string{"-race"},
			tested: []string{"-cover", "-coverpkg", "example.com/a,example.com/a/x", "-race"}},
		{name: "race without coverage", params: pctx.Params{"race": json.RawMessage("true"), "coverage": json.RawMessage("false")},
			listed: []string{"-race"}, tested: []string{"-race"}},
	}

	identities := map[string]string{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := &identityGo{listing: encodeListing(t, identityFixture())}
			g.install(t)
			ctx := identityProject(t, tc.params)
			manifest := runIdentity(t, ctx)
			if _, _, err := Run(ctx, jsonl.New(), nil); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(g.listings) != 1 || len(g.tests) != 1 {
				t.Fatalf("listings %q, test runs %q, want one of each", g.listings, g.tests)
			}
			if listed := compileFlagsOf(g.listings[0]); !slices.Equal(listed, tc.listed) {
				t.Fatalf("identity listing compile flags = %q, want %q", listed, tc.listed)
			}
			if tested := compileFlagsOf(g.tests[0]); !slices.Equal(tested, tc.tested) {
				t.Fatalf("go test compile flags = %q, want %q", tested, tc.tested)
			}
			if got := decodeIdentity(t, manifest).Flags; !slices.Equal(got, tc.listed) && !(len(got) == 0 && len(tc.listed) == 0) {
				t.Fatalf("manifest flags = %q, want %q", got, tc.listed)
			}
			identities[tc.name] = string(manifest)
		})
	}
	for _, a := range cases {
		for _, b := range cases {
			sameFlags := slices.Equal(a.listed, b.listed)
			if sameIdentity := identities[a.name] == identities[b.name]; sameFlags != sameIdentity {
				t.Errorf("runs %q and %q: same listing flags %t, same identity %t", a.name, b.name, sameFlags, sameIdentity)
			}
		}
	}
}

// TestBatchMemberCompilesWithTheIdentityFlags pins the batch half: a member's
// `go test` passes -race exactly when the identity lists with it.
func TestBatchMemberCompilesWithTheIdentityFlags(t *testing.T) {
	for _, race := range []bool{false, true} {
		options := batchOptions{coverage: true, covermode: "count", race: race, useJSON: true}
		args := batchTestArgs(options, t.TempDir(), "member.out", []string{"example.com/a"}, []string{"./a/..."})
		listed := compileFlagsOf(identityListArgs(binaryFlags{race: options.race}, []string{"../dep/..."}))
		if slices.Contains(compileFlagsOf(args), "-race") != slices.Contains(listed, "-race") || slices.Contains(listed, "-cover") {
			t.Fatalf("race %t: batch member compile flags = %q, identity listing flags = %q", race, compileFlagsOf(args), listed)
		}
	}
}

// compileFlagsOf extracts the compile flags of a `go test` or `go list`
// command line: coverage, -coverpkg with its value, -covermode with its value
// and -race. -coverprofile and every run flag are left out.
func compileFlagsOf(args []string) []string {
	var flags []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-cover", "-race":
			flags = append(flags, args[i])
		case "-coverpkg", "-covermode":
			if i+1 < len(args) {
				flags = append(flags, args[i], args[i+1])
				i++
			}
		}
	}
	return flags
}

// TestIdentityOfABrokenClosureIsUnresolved pins the fail-closed direction: a
// dependency package that does not compile has no content ID, a module the
// build cannot select has no version, and a dependency that imports the
// project compiles against sources the identity does not key on. Each leaves
// the manifest with a value no other run draws: the test run executes under a
// key of its own and reports the failure, and the job reports a skip, which
// the engine does not store.
func TestIdentityOfABrokenClosureIsUnresolved(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "task-inputs", "a-broken-closure-leaves-the-identity-unresolved")
	original := identityNonce
	identityNonce = func() (string, error) { return "drawn", nil }
	t.Cleanup(func() { identityNonce = original })

	unresolved := func(name string, g *identityGo) {
		t.Helper()
		g.install(t)
		if manifest := decodeIdentity(t, runIdentityAs(t, identityProject(t, nil), "SKIP")); manifest.Unresolved != "drawn" {
			t.Errorf("%s: manifest = %+v, want it unresolved with the drawn value", name, manifest)
		}
	}
	edit := func(edit func(*listedPackage)) string {
		listing := identityFixture()
		for i := range listing {
			edit(&listing[i])
		}
		return encodeListing(t, listing)
	}

	unresolved("a dependency that does not compile", &identityGo{listing: edit(func(p *listedPackage) {
		if p.ImportPath == "example.com/dep/sub" {
			p.BuildID, p.Error = "", &listedError{Err: "sub.go:3:9: undefined: x"}
		}
	})})
	unresolved("a dependency that imports one that does not compile", &identityGo{listing: edit(func(p *listedPackage) {
		if p.ImportPath == "example.com/dep" {
			p.BuildID, p.DepsErrors = "", []*listedError{{Err: "sub.go:3:9: undefined: x"}}
		}
	})})
	unresolved("a dependency that imports the project", &identityGo{listing: encodeListing(t, append(identityFixture(),
		listedPackage{ImportPath: "example.com/a", BuildID: "aAction/aContent", DepOnly: true, Module: &listedModule{Path: "example.com/a", Main: true}}))})
	unresolved("a listing that fails", &identityGo{listing: "go: go.mod:3: unknown directive: bogus\n", listingErr: errors.New("exit status 1")})
	unresolved("a module the build cannot select", &identityGo{listing: encodeListing(t, identityFixture()),
		modules: `{"Path": "example.com/dep", "Main": true}` + "\n" + `{"Path": "example.com/ext", "Error": {"Err": "not found"}}` + "\n"})
}

// TestATestOnlyPackageLeavesTheIdentityResolved: a dependency's package that
// holds tests alone has no Go file to compile, and go list reports it with an
// error. It builds nothing and nothing links it, so it has no entry and
// leaves the identity resolved.
func TestATestOnlyPackageLeavesTheIdentityResolved(t *testing.T) {
	listing := append(identityFixture(), listedPackage{ImportPath: "example.com/dep/scripts",
		Module: &listedModule{Path: "example.com/dep", Main: true}, Error: &listedError{Err: "no non-test Go files in /work/dep/scripts"}})
	g := &identityGo{listing: encodeListing(t, listing)}
	g.install(t)
	manifest := decodeIdentity(t, runIdentity(t, identityProject(t, nil)))
	if !mapsEqual(manifest.Packages, identityFixturePackages) {
		t.Fatalf("packages = %v, want no entry for a package that builds nothing", manifest.Packages)
	}
}

// TestAProjectWithoutDependenciesListsNoPackage: a project whose go.mod
// requires nothing and that has no Go dependency asks the toolchain its
// version and platform, and lists nothing: its own packages are test-exec's
// inputs.
func TestAProjectWithoutDependenciesListsNoPackage(t *testing.T) {
	g := &identityGo{}
	g.install(t)
	ctx := identityProject(t, nil)
	ctx.Project.DependencyClosure = ctx.Project.DependencyClosure[:1]
	ctx.Project.DependencyClosure[0].Dependencies = nil
	mustWrite(t, filepath.Join(ctx.Project.FullPath, "go.mod"), "module example.com/a\n\ngo 1.25.7\n")
	manifest := decodeIdentity(t, runIdentity(t, ctx))
	if g.envs != 1 || len(g.moduleArgs) != 0 || len(g.listings) != 0 {
		t.Fatalf("go env %d, module listings %q, package listings %q, want go env alone", g.envs, g.moduleArgs, g.listings)
	}
	if manifest.Unresolved != "" || len(manifest.Packages) != 0 || len(manifest.Modules) != 0 {
		t.Fatalf("manifest = %+v, want it resolved and empty", manifest)
	}
}

// TestALocallyReplacedModuleIsNamedByItsPackages: a module go.mod replaces
// with a local directory has no version that names its sources, so the
// listing names its packages; a module replaced with another version is named
// by it.
func TestALocallyReplacedModuleIsNamedByItsPackages(t *testing.T) {
	g := &identityGo{
		listing: encodeListing(t, identityFixture()),
		modules: `{"Path": "example.com/dep", "Main": true}` + "\n" +
			`{"Path": "example.com/ext", "Version": "v1.2.0", "Replace": {"Path": "../ext"}}` + "\n" +
			`{"Path": "example.com/fork", "Version": "v1.0.0", "Replace": {"Path": "example.com/other", "Version": "v1.1.0"}}` + "\n",
	}
	g.install(t)
	manifest := decodeIdentity(t, runIdentity(t, identityProject(t, nil)))
	if args := g.listings[0]; !slices.Equal(args[len(args)-2:], []string{"../dep/...", "example.com/ext/..."}) {
		t.Fatalf("identity listing %q, want the dependency and the locally replaced module", args)
	}
	if want := map[string]string{"example.com/fork": "example.com/other@v1.1.0"}; !mapsEqual(manifest.Modules, want) {
		t.Fatalf("manifest modules = %v, want %v", manifest.Modules, want)
	}
}

// TestAReplacedModuleWhosePathHoldsTheProjectResolves: the pattern of a
// replaced module whose path is a prefix of the project's module path also
// matches the project's packages. Those are no dependency, and the manifest
// resolves without them; an own package a dependency imports does not.
func TestAReplacedModuleWhosePathHoldsTheProjectResolves(t *testing.T) {
	own := listedPackage{ImportPath: "example.com/a", GoFiles: []string{"a.go"},
		BuildID: "action/own", Module: &listedModule{Path: "example.com/a"}}
	for _, depOnly := range []bool{false, true} {
		own.DepOnly = depOnly
		g := &identityGo{listing: encodeListing(t, append(identityFixture(), own))}
		g.install(t)
		status := "OK"
		if depOnly {
			status = "SKIP"
		}
		manifest := decodeIdentity(t, runIdentityAs(t, identityProject(t, nil), status))
		if _, ok := manifest.Packages["example.com/a"]; ok {
			t.Fatalf("depOnly %v: manifest names the project's own package: %v", depOnly, manifest.Packages)
		}
	}
}

// TestAContextThatDoesNotNameTheDependenciesDoesNotResolve: a missing list
// of dependencies means that nobody said, not that there is none.
func TestAContextThatDoesNotNameTheDependenciesDoesNotResolve(t *testing.T) {
	for name, edit := range map[string]func(*pctx.Context){
		"no closure":         func(ctx *pctx.Context) { ctx.Project.DependencyClosure = nil },
		"no project member":  func(ctx *pctx.Context) { ctx.Project.DependencyClosure = ctx.Project.DependencyClosure[1:] },
		"no dependency list": func(ctx *pctx.Context) { ctx.Project.DependencyClosure[0].Dependencies = nil },
	} {
		t.Run(name, func(t *testing.T) {
			g := &identityGo{listing: encodeListing(t, identityFixture())}
			g.install(t)
			ctx := identityProject(t, nil)
			edit(ctx)
			if manifest := decodeIdentity(t, runIdentityAs(t, ctx, "SKIP")); manifest.Unresolved == "" {
				t.Fatalf("manifest = %+v, want it unresolved", manifest)
			}
		})
	}
}

func TestIdentitySkipsAProjectWithoutGoMod(t *testing.T) {
	g := &identityGo{}
	g.install(t)
	ctx := identityProject(t, nil)
	if err := os.Remove(filepath.Join(ctx.Project.FullPath, "go.mod")); err != nil {
		t.Fatal(err)
	}
	status, _, err := RunIdentity(ctx, jsonl.New(), nil)
	if err != nil || status != "SKIP" {
		t.Fatalf("RunIdentity status=%q err=%v, want SKIP as test-exec", status, err)
	}
	if _, err := os.Stat(filepath.Join(ctx.OutputPath, IdentityManifestFile)); !os.IsNotExist(err) {
		t.Fatalf("a skipped identity wrote a manifest: %v", err)
	}
	if len(g.listings) != 0 || g.envs != 0 {
		t.Fatalf("a skipped identity listed %q", g.listings)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if other, ok := b[key]; !ok || other != value {
			return false
		}
	}
	return true
}

// TestTheTestRunListsItsCoveredPackages pins that a solo test run lists the
// module's packages itself, once: the identity no longer names them.
func TestTheTestRunListsItsCoveredPackages(t *testing.T) {
	t.Setenv(envDatabaseTestBindings, "")
	g := &identityGo{listing: encodeListing(t, identityFixture())}
	g.install(t)
	ctx := identityProject(t, nil)
	runIdentity(t, ctx)
	if g.packages != 0 {
		t.Fatalf("the identity listed the module's packages %d times, want none", g.packages)
	}
	if _, _, err := Run(ctx, jsonl.New(), nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"-cover", "-coverpkg", "example.com/a,example.com/a/x"}
	if g.packages != 1 || len(g.tests) != 1 || !slices.Equal(compileFlagsOf(g.tests[0]), want) {
		t.Fatalf("package listings %d, go test runs %q, want one of each, with the compile flags %q", g.packages, g.tests, want)
	}
}

// TestABatchMemberListsItsCoveredPackages pins the batch half: a member lists
// its packages once, in its own directory.
func TestABatchMemberListsItsCoveredPackages(t *testing.T) {
	t.Setenv(envDatabaseTestBindings, "")
	listings := 0
	mockGoCommandRaw(t, func(_ string, args []string, _ string, _ []string) ([]byte, error) {
		if args[0] == "list" {
			listings++
			return []byte("example.com/a\nexample.com/a/x\n"), nil
		}
		return nil, fmt.Errorf("unexpected go %v", args)
	})
	root := t.TempDir()
	dir := filepath.Join(root, "a")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.com/a\n\ngo 1.25.7\n")
	ref := pctx.ProjectRef{ID: "a", Name: "a", Path: "a", FullPath: dir, OutputPath: filepath.Join(root, "out", "a")}
	project, diagnostic := prepareBatchProject(&pctx.Context{WorkspaceRoot: root, Params: pctx.Params{}}, ref,
		batchOptions{coverage: true, useJSON: true}, "go")
	if diagnostic != nil {
		t.Fatalf("prepareBatchProject: %+v", diagnostic)
	}
	if want := []string{"example.com/a", "example.com/a/x"}; !slices.Equal(project.packages, want) || listings != 1 {
		t.Fatalf("member packages = %q after %d listings, want %q after one", project.packages, listings, want)
	}
}
