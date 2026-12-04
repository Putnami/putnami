package publication

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/cli/model/workspace"
	ciproto "go.putnami.dev/protocol/ci"
	distribution "go.putnami.dev/protocol/distribution"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/releaseset"
)

// frameworksPolicy is the putnami.ci.json distribution section of a
// repository that opted into recording member frameworks (protocols/distribution ADR 0008).
func frameworksPolicy() *ciproto.Distribution {
	return &ciproto.Distribution{Namespace: "putnami", MemberFrameworks: true}
}

// frameworkWorkspace is attributionWorkspace with each project at its own
// directory, so the framework reader finds the image project's manifests.
func frameworkWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	ws := attributionWorkspace(t)
	for _, project := range ws.Projects {
		project.Path = strings.TrimPrefix(project.ID, "/")
	}
	return ws
}

// writeFrameworkFile writes content at rel under root, creating its directory.
func writeFrameworkFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeInstalledPackage writes a package.json named name at version in dir, with
// dependencies.
func writeInstalledPackage(t *testing.T, root, dir, name, version string, dependencies ...string) {
	t.Helper()
	deps := make(map[string]string, len(dependencies))
	for _, dependency := range dependencies {
		deps[dependency] = "*"
	}
	data, err := json.Marshal(struct {
		Name         string            `json:"name"`
		Version      string            `json:"version"`
		Dependencies map[string]string `json:"dependencies"`
	}{Name: name, Version: version, Dependencies: deps})
	if err != nil {
		t.Fatal(err)
	}
	writeFrameworkFile(t, root, dir+"/package.json", string(data))
}

// useReleaseFrameworks replaces the framework reader for one test and counts
// the projects it reads.
func useReleaseFrameworks(t *testing.T, read func(root, dir string) map[string]string) *[]string {
	t.Helper()
	previous := readReleaseFrameworks
	var reads []string
	readReleaseFrameworks = func(root, dir string) map[string]string {
		reads = append(reads, dir)
		return read(root, dir)
	}
	t.Cleanup(func() { readReleaseFrameworks = previous })
	return &reads
}

// releaseFrameworkSet runs one publication of ws through the provider fake
// and returns the set it released.
func releaseFrameworkSet(t *testing.T, options ReleaseSetOptions, ws *workspace.Workspace, heads map[string]*distribution.ChannelHead) (*ReleaseSetRun, *distribution.ReleaseSet) {
	t.Helper()
	provider := &fakeReleaseSetProvider{heads: heads}
	useReleaseSetProviderFake(t, provider)
	run, err := prepareReleaseSet(t, options, ws, ws.Projects, providerDiscovery())
	if err != nil || run == nil {
		t.Fatalf("prepare release set = %+v, %v", run, err)
	}
	results := publishedResults(run.plan, digestFor('d'))
	run.Finalizer(context.Background())(results)
	if result := results[releaseSetResultKey]; result == nil || result.Status != "success" || provider.releaseRequest == nil {
		t.Fatalf("release = %+v", result)
	}
	return run, &provider.releaseRequest.ReleaseSet
}

func releasedMember(t *testing.T, set *distribution.ReleaseSet, ecosystem distribution.Ecosystem, coordinate string) distribution.ReleaseSetMember {
	t.Helper()
	for _, member := range set.Members {
		if member.Ecosystem == ecosystem && member.Coordinate == coordinate {
			return member
		}
	}
	t.Fatalf("released set carries no %s/%s", ecosystem, coordinate)
	return distribution.ReleaseSetMember{}
}

// TestReleaseSetFrameworksAreOffUntilTheRepositoryOptsIn pins the rollout
// contract of protocols/distribution ADR 0008: without
// `distribution.memberFrameworks`, the commit reads no module graph and the
// released set carries no frameworks, whatever other provenance is declared.
func TestReleaseSetFrameworksAreOffUntilTheRepositoryOptsIn(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set-frameworks-opt-in", "default-set-carries-no-frameworks")
	for _, policy := range []*ciproto.Distribution{nil, {Namespace: "putnami"}, {Namespace: "putnami", MemberAttribution: true, MemberSourceTree: true}} {
		ws := frameworkWorkspace(t)
		useReleaseSetProvenance(t, nil)
		reads := useReleaseFrameworks(t, func(string, string) map[string]string {
			return map[string]string{"go.putnami.dev/app": "v0.6.0"}
		})
		options := releaseSetAllOptions()
		options.Policy = policy
		run, set := releaseFrameworkSet(t, options, ws, emptyHead("canary"))
		if len(*reads) != 0 || len(run.frameworkProjects) != 0 {
			t.Fatalf("policy %+v: read the module graph of %v without the opt-in", policy, *reads)
		}
		data, err := json.Marshal(set)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"frameworks"`) {
			t.Fatalf("policy %+v: the released set carries frameworks without the opt-in:\n%s", policy, data)
		}
		planJSON, err := json.Marshal(releaseset.ClonePlan(run.plan))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(planJSON), `"frameworks"`) {
			t.Fatalf("policy %+v: the plan carries frameworks:\n%s", policy, planJSON)
		}
	}
}

// TestReleaseSetRecordsTheGoFrameworksOfARepublishedImage is the opted-in
// half, on a real go.mod under a go.work: the republished image member
// records each go.putnami.dev/ module its go.mod requires, at the version the
// workspace build selects, the highest any used module requires, after the
// go.work replaces and the used modules' own. The library member records none
// because it is not an image, and the plan itself carries no frameworks: the
// commit records them.
func TestReleaseSetRecordsTheGoFrameworksOfARepublishedImage(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set-frameworks-opt-in", "opted-in-image-member-records-its-go-frameworks")
	ws := frameworkWorkspace(t)
	useReleaseSetProvenance(t, nil)
	writeFrameworkFile(t, ws.Root, "apps/service/go.mod", `module example.com/service

go 1.25

require (
	go.putnami.dev/app v0.6.0
	go.putnami.dev/database v0.5.9 // indirect
	go.putnami.dev/protocol/ci v0.2.0
	go.putnami.dev/web v0.6.0
	golang.org/x/mod v0.36.0
)

replace go.putnami.dev/protocol/ci v0.2.0 => go.putnami.dev/protocol/ci v0.2.1
`)
	// Another module of the go.work requires a higher app, and builds web
	// from a directory: the workspace build uses both.
	writeFrameworkFile(t, ws.Root, "apps/other/go.mod", `module example.com/other

go 1.25

require (
	go.putnami.dev/app v0.6.2
	go.putnami.dev/web v0.6.0
)

replace go.putnami.dev/web => ../../web
`)
	// A go.work replace wins over the modules' own.
	writeFrameworkFile(t, ws.Root, "go.work", "go 1.25\n\nuse (\n\t./apps/service\n\t./apps/other\n)\n\nreplace go.putnami.dev/database => go.putnami.dev/database v0.6.0\n")
	options := releaseSetAllOptions()
	options.Policy = frameworksPolicy()
	run, set := releaseFrameworkSet(t, options, ws, emptyHead("canary"))
	for _, member := range run.plan.Members {
		if len(member.Frameworks) != 0 {
			t.Fatalf("planned member %+v carries frameworks", member)
		}
	}
	want := map[string]string{"go.putnami.dev/app": "v0.6.2", "go.putnami.dev/database": "v0.6.0", "go.putnami.dev/protocol/ci": "v0.2.1"}
	if image := releasedMember(t, set, "oci", "putnami/service"); !maps.Equal(image.Frameworks, want) {
		t.Fatalf("released image frameworks = %v, want %v", image.Frameworks, want)
	}
	if library := releasedMember(t, set, "npm", "@putnami/web"); len(library.Frameworks) != 0 {
		t.Fatalf("released library records frameworks %v; only an image does", library.Frameworks)
	}
	if _, diagnostics := distribution.DeriveReleaseSetRef(set); len(diagnostics) != 0 {
		t.Fatalf("released set with frameworks = %v", diagnostics)
	}
}

// TestReleaseSetRecordsTheInstalledNPMFrameworksOfAnImage reads a real
// node_modules: the image records each @putnami/ package its package.json
// resolves to an installed copy, transitively through a workspace link. When
// the image holds two copies of one package, it records the lower version,
// since a framework floor holds only when every copy meets it.
func TestReleaseSetRecordsTheInstalledNPMFrameworksOfAnImage(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set-frameworks-opt-in", "opted-in-image-member-records-its-installed-npm-frameworks")
	ws := frameworkWorkspace(t)
	useReleaseSetProvenance(t, nil)
	root := ws.Root
	writeInstalledPackage(t, root, "apps/service", "service", "1.1.0", "@putnami/web", "@putnami/database", "@putnami/client", "left-pad", "router-old")
	// An alias installs a framework package under another name: its copy
	// counts under the package's own name.
	writeInstalledPackage(t, root, "node_modules/router-old", "@putnami/router", "0.4.0")
	// The workspace library links to its source, which depends on installed
	// packages.
	writeInstalledPackage(t, root, "typescript/framework/web", "@putnami/web", "1.1.0", "@putnami/application")
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "@putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "typescript", "framework", "web"), filepath.Join(root, "node_modules", "@putnami", "web")); err != nil {
		t.Fatal(err)
	}
	writeInstalledPackage(t, root, "node_modules/@putnami/application", "@putnami/application", "0.6.0", "@putnami/database")
	// Two copies of the database: the project resolves the nested 0.6.0, the
	// application the root 0.5.0.
	writeInstalledPackage(t, root, "node_modules/@putnami/database", "@putnami/database", "0.5.0")
	writeInstalledPackage(t, root, "apps/service/node_modules/@putnami/database", "@putnami/database", "0.6.0")
	writeInstalledPackage(t, root, "node_modules/left-pad", "left-pad", "1.3.0", "@example/items-client")
	// A package of another scope, such as a generated client, holds its own
	// older copy of a framework package: the image runs it too.
	writeInstalledPackage(t, root, "node_modules/@example/items-client", "@example/items-client", "1.0.0", "@putnami/client")
	writeInstalledPackage(t, root, "node_modules/@example/items-client/node_modules/@putnami/client", "@putnami/client", "0.5.0")
	writeInstalledPackage(t, root, "apps/service/node_modules/@putnami/client", "@putnami/client", "0.6.0")

	options := releaseSetAllOptions()
	options.Policy = frameworksPolicy()
	_, set := releaseFrameworkSet(t, options, ws, emptyHead("canary"))
	want := map[string]string{"@putnami/application": "0.6.0", "@putnami/client": "0.5.0", "@putnami/database": "0.5.0", "@putnami/router": "0.4.0"}
	if image := releasedMember(t, set, "oci", "putnami/service"); !maps.Equal(image.Frameworks, want) {
		t.Fatalf("released image frameworks = %v, want %v", image.Frameworks, want)
	}
	for _, test := range []struct {
		copies []string
		want   string
		ok     bool
	}{
		{[]string{"0.6.0"}, "0.6.0", true},
		{[]string{"0.6.0", "0.6.0"}, "0.6.0", true},
		{[]string{"0.6.0", "0.5.1", "0.7.0"}, "0.5.1", true},
		{[]string{"0.6.0", "0.6.0-canary.3"}, "0.6.0-canary.3", true},
		{[]string{"0.6.0", "next"}, "", false},
	} {
		if got, ok := lowestPackageVersion(test.copies); got != test.want || ok != test.ok {
			t.Errorf("lowestPackageVersion(%v) = %q, %v; want %q, %v", test.copies, got, ok, test.want, test.ok)
		}
	}
}

// TestReleaseSetFrameworksBuiltFromSourceRecordNoVersion pins what records
// nothing, without failing: a module a go.work uses from a directory, a replace
// to a local path or to another module, a workspace link, a graph that names no
// framework, an entry outside the protocol bounds, and more entries than the
// protocol admits.
func TestReleaseSetFrameworksBuiltFromSourceRecordNoVersion(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set-frameworks-opt-in", "a-framework-built-from-source-records-no-version")
	root := t.TempDir()
	dir := filepath.Join(root, "apps", "service")
	writeFrameworkFile(t, root, "apps/service/go.mod", `module example.com/service

go 1.25

require (
	go.putnami.dev/app v0.6.0
	go.putnami.dev/database v0.6.0
	go.putnami.dev/fork v0.6.0
	go.putnami.dev/protocol/ci v0.2.0
)

replace go.putnami.dev/database => ../../go/database

replace go.putnami.dev/fork => example.com/fork v0.6.0
`)
	writeFrameworkFile(t, root, "go/app/go.mod", "module go.putnami.dev/app\n\ngo 1.25\n")
	writeFrameworkFile(t, root, "go.work", "go 1.25\n\nuse (\n\t./apps/service\n\t./go/app\n)\n")
	writeInstalledPackage(t, root, "apps/service", "service", "1.1.0", "@putnami/web", "@putnami/missing")
	writeInstalledPackage(t, root, "typescript/web", "@putnami/web", "0.6.0")
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "@putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "typescript", "web"), filepath.Join(root, "node_modules", "@putnami", "web")); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"go.putnami.dev/protocol/ci": "v0.2.0"}
	if got := readProjectFrameworks(root, dir); !maps.Equal(got, want) {
		t.Fatalf("frameworks = %v, want only the published %v", got, want)
	}

	// A project with no manifest, or an unreadable one, records nothing.
	if got := readProjectFrameworks(root, t.TempDir()); len(got) != 0 {
		t.Fatalf("a project without manifests = %v", got)
	}
	broken := t.TempDir()
	writeFrameworkFile(t, broken, "go.mod", "module (\n")
	writeFrameworkFile(t, broken, "package.json", "{")
	if got := readProjectFrameworks(broken, broken); len(got) != 0 {
		t.Fatalf("unreadable manifests = %v", got)
	}
	// An unreadable go.work governs nothing.
	badWork := t.TempDir()
	writeFrameworkFile(t, badWork, "go.work", "use (\n")
	writeFrameworkFile(t, badWork, "go.mod", "module example.com/service\n\nrequire go.putnami.dev/app v0.6.0\n")
	if got := readProjectFrameworks(badWork, badWork); got["go.putnami.dev/app"] != "v0.6.0" {
		t.Fatalf("a project under an unreadable go.work = %v", got)
	}

	// An entry outside the protocol bounds is dropped; the others stay.
	if recordableFramework("go.putnami.dev/app", "v0.6.0\n") || recordableFramework("", "v0.6.0") ||
		recordableFramework(strings.Repeat("a", distribution.MaxFrameworkNameBytes+1), "v0.6.0") ||
		recordableFramework("go.putnami.dev/app", strings.Repeat("1", distribution.MaxVersionBytes+1)) ||
		!recordableFramework("go.putnami.dev/app", "v0.6.0") {
		t.Fatal("recordableFramework does not hold an entry to the protocol bounds")
	}

	// No framework, or more than the protocol admits, records no field.
	tooMany := make(map[string]string, distribution.MaxFrameworksPerMember+1)
	for index := range distribution.MaxFrameworksPerMember + 1 {
		tooMany[fmt.Sprintf("@putnami/package-%03d", index)] = "0.6.0"
	}
	for _, frameworks := range []map[string]string{nil, {}, tooMany} {
		useReleaseFrameworks(t, func(string, string) map[string]string { return frameworks })
		set := &distribution.ReleaseSet{Members: []distribution.ReleaseSetMember{{Ecosystem: "oci", Coordinate: "putnami/service"}}}
		recordReleaseFrameworks(set, root, map[string]string{releaseset.MemberKey("oci", "putnami/service"): dir})
		if set.Members[0].Frameworks != nil {
			t.Fatalf("%d frameworks recorded %v; want no field", len(frameworks), set.Members[0].Frameworks)
		}
	}
}

// TestReleaseSetInheritedAndReusedMembersKeepTheirFrameworks pins that the
// frameworks are the artifact's record: an unchanged image keeps its head's
// whether or not the repository still opts in, its project is not read again,
// and a member reused from another channel keeps that channel's record.
func TestReleaseSetInheritedAndReusedMembersKeepTheirFrameworks(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "release-set-frameworks-opt-in", "inherited-and-reused-members-keep-their-frameworks")
	ws := frameworkWorkspace(t)
	useReleaseSetProvenance(t, nil)
	recorded := map[string]string{"go.putnami.dev/database": "v0.6.0"}
	useReleaseFrameworks(t, func(string, string) map[string]string { return maps.Clone(recorded) })
	first := releaseSetAllOptions()
	first.Policy = frameworksPolicy()
	_, released := releaseFrameworkSet(t, first, ws, emptyHead("canary"))
	head := &distribution.ChannelHead{Generation: 1, ReleaseSet: distribution.NormalizeReleaseSet(released)}
	refreshHeadRef(t, head)

	// Only the library moved: the image is inherited.
	useReleaseSetProvenance(t, map[string]string{"/typescript/framework/web": digestFor('9')})
	for _, policy := range []*ciproto.Distribution{frameworksPolicy(), {Namespace: "putnami"}} {
		reads := useReleaseFrameworks(t, func(string, string) map[string]string {
			return map[string]string{"go.putnami.dev/database": "v9.9.9"}
		})
		options := releaseSetRequest()
		options.Policy = policy
		run, set := releaseFrameworkSet(t, options, ws, map[string]*distribution.ChannelHead{"canary": head})
		planned, ok := run.plan.Member("oci", "putnami/service")
		if !ok || planned.Selected || !maps.Equal(planned.Frameworks, recorded) {
			t.Fatalf("policy %+v: inherited image = %+v, %v; want the head's frameworks", policy, planned, ok)
		}
		if err := releaseset.ValidatePlan(run.plan); err != nil {
			t.Fatalf("policy %+v: plan with inherited frameworks = %v", policy, err)
		}
		if len(*reads) != 0 {
			t.Fatalf("policy %+v: read the module graph of %v for an inherited image", policy, *reads)
		}
		if image := releasedMember(t, set, "oci", "putnami/service"); !maps.Equal(image.Frameworks, recorded) {
			t.Fatalf("policy %+v: released image frameworks = %v, want %v", policy, image.Frameworks, recorded)
		}
	}

	// A member reused from pr-7 keeps pr-7's record.
	reuseWS, upstream, downstream := releaseSetWorkspace(t)
	useReleaseSetProvenance(t, map[string]string{downstream.ID: digestFor('9')})
	reads := useReleaseFrameworks(t, func(string, string) map[string]string {
		return map[string]string{"@putnami/database": "9.9.9"}
	})
	heads := releaseSetHead(t)
	published := pullRequestDownstream()
	published.Frameworks = map[string]string{"@putnami/database": "0.6.0"}
	heads["pr-7"] = reuseChannelHead(t, headRecord(t, heads["canary"], upstream.Name), published)
	options := releaseSetRequest()
	options.ReuseChannel, options.ReuseSourceRevision = "pr-7", reuseTestRevision
	options.Policy = frameworksPolicy()
	run, set := releaseFrameworkSet(t, options, reuseWS, heads)
	if planned, ok := run.plan.Member("npm", downstream.Name); !ok || !maps.Equal(planned.Frameworks, published.Frameworks) {
		t.Fatalf("reused downstream = %+v, %v; want pr-7's frameworks", planned, ok)
	}
	if got := releasedMember(t, set, "npm", downstream.Name); !maps.Equal(got.Frameworks, published.Frameworks) {
		t.Fatalf("released reused downstream frameworks = %v, want %v", got.Frameworks, published.Frameworks)
	}
	if len(*reads) != 0 {
		t.Fatalf("read the module graph of %v for a reused member", *reads)
	}
}

// TestReleaseFrameworkProjectsSelectsRepublishedImagesOnly pins which members
// the commit reads: a selected image, not a library, and never an image whose
// project the workspace does not hold.
func TestReleaseFrameworkProjectsSelectsRepublishedImagesOnly(t *testing.T) {
	ws := frameworkWorkspace(t)
	useReleaseSetProvenance(t, nil)
	options := releaseSetAllOptions()
	options.Policy = frameworksPolicy()
	run := prepareReleaseSetWithHead(t, options, ws, emptyHead("canary"))
	want := map[string]string{releaseset.MemberKey("oci", "putnami/service"): filepath.Join(ws.Root, "apps", "service")}
	if !maps.Equal(run.frameworkProjects, want) {
		t.Fatalf("framework projects = %v, want %v", run.frameworkProjects, want)
	}
	if got := releaseFrameworkProjects(run.plan, map[string]*releaseCandidate{}, ws.Root); len(got) != 0 {
		t.Fatalf("framework projects without candidates = %v", got)
	}
	if releaseMemberFrameworks(nil) || releaseMemberFrameworks(&ciproto.Distribution{}) || !releaseMemberFrameworks(frameworksPolicy()) {
		t.Fatal("releaseMemberFrameworks does not follow distribution.memberFrameworks")
	}
	// A project outside the workspace root resolves up to the filesystem root.
	if insideRoot(ws.Root, filepath.Dir(ws.Root)) || !insideRoot(ws.Root, ws.Root) {
		t.Fatal("insideRoot misplaces the workspace root")
	}
}
