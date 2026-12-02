package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

const releaseSetRequirement = "deps-add-joins-the-release-set"

const (
	canaryVersion = "0.6.0-20261202135414-f27a0099"
	latestVersion = "0.6.0-20261201120308-a9aaf0cb"
	nextCanary    = "0.6.0-20261202160000-0badc0de"
)

// canaryRoot is a Bun root whose catalog init seeded on the canary channel:
// exact versions of one release set.
const canaryRoot = "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"workspaces\": [\n    \"apps/*\"\n  ],\n  \"catalog\": {\n    \"@putnami/application\": \"" + canaryVersion + "\",\n    \"@putnami/web\": \"" + canaryVersion + "\"\n  }\n}\n"

// addDatabaseToCanary runs a deps add of @putnami/database, named without a
// version, in a workspace init seeded on canary, against versions, and
// returns the root package.json, the registry lookups and the messages.
func addDatabaseToCanary(t *testing.T, versions map[string]string) (string, []string, []string) {
	t.Helper()
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          canaryRoot,
		"bun.lock":              "{}",
		"apps/web/package.json": "{\n  \"name\": \"web\",\n  \"dependencies\": {\n    \"@putnami/web\": \"catalog:\"\n  }\n}\n",
	}, depsEditAdd, []depsEditEntry{{Project: "web", Path: "apps/web", Modules: []string{"@putnami/database"}}}, false)
	asked := stubRegistry(t, versions)
	stubBun(t)
	recordCalls(t)
	emit := jsonl.New()
	var messages []string
	emit.Observe(func(m string) { messages = append(messages, m) })
	if status, _, err := runDepsEdit(ctx, emit, nil); err != nil || status != "OK" {
		t.Fatalf("runDepsEdit = %q, %v; want OK", status, err)
	}
	return readFile(t, filepath.Join(dir, "package.json")), *asked, messages
}

// An init on the canary channel, then a deps add of a @putnami/* package
// named without a version: the new entry is the canary version, exact as the
// entries init seeded, not latest's.
func TestAnAddResolvesOnTheChannelOfTheCatalog(t *testing.T) {
	spectest.Proves(t, depsEditFeature, releaseSetRequirement, "an-add-resolves-on-the-channel-of-the-catalog")
	root, asked, _ := addDatabaseToCanary(t, map[string]string{
		"@putnami/application@latest": latestVersion,
		"@putnami/application@canary": canaryVersion,
		"@putnami/web@latest":         latestVersion,
		"@putnami/web@canary":         canaryVersion,
		"@putnami/database@latest":    latestVersion,
		"@putnami/database@canary":    canaryVersion,
	})
	if !strings.Contains(root, `"@putnami/database": "`+canaryVersion+`"`) {
		t.Fatalf("the catalog does not hold the canary version of @putnami/database:\n%s", root)
	}
	if !slices.Equal(asked, []string{"@putnami/database@canary"}) {
		t.Fatalf("registry lookups = %v; want the canary dist-tag only", asked)
	}
}

// A member the canary set reused keeps a version latest names too: the
// channel is the dist-tag that names the most entries, canary, not latest.
func TestAReusedMemberDoesNotSteerTheChannel(t *testing.T) {
	spectest.Proves(t, depsEditFeature, releaseSetRequirement, "a-reused-member-does-not-steer-the-channel")
	root, asked, _ := addDatabaseToCanary(t, map[string]string{
		"@putnami/application@latest": canaryVersion,
		"@putnami/application@canary": canaryVersion,
		"@putnami/web@latest":         latestVersion,
		"@putnami/web@canary":         canaryVersion,
		"@putnami/database@latest":    latestVersion,
		"@putnami/database@canary":    canaryVersion,
	})
	if !strings.Contains(root, `"@putnami/database": "`+canaryVersion+`"`) || !slices.Equal(asked, []string{"@putnami/database@canary"}) {
		t.Fatalf("the add did not follow canary (lookups %v):\n%s", asked, root)
	}
}

// Once canary moved past the catalog's versions, the new package takes the
// version the catalog pins, which its release set published, not latest.
func TestAnAddFollowsThePinnedVersionOnceTheChannelMoved(t *testing.T) {
	spectest.Proves(t, depsEditFeature, releaseSetRequirement, "an-add-follows-the-pinned-version-once-the-channel-moved")
	root, asked, _ := addDatabaseToCanary(t, map[string]string{
		"@putnami/application@latest": latestVersion,
		"@putnami/application@canary": nextCanary,
		"@putnami/web@latest":         latestVersion,
		"@putnami/web@canary":         nextCanary,
		"@putnami/database@latest":    latestVersion,
		"@putnami/database@canary":    nextCanary,
		"@putnami/database@=old":      canaryVersion,
	})
	if !strings.Contains(root, `"@putnami/database": "`+canaryVersion+`"`) {
		t.Fatalf("the catalog does not hold the pinned version of @putnami/database:\n%s", root)
	}
	if len(asked) != 0 {
		t.Fatalf("registry dist-tag lookups = %v; the pinned version needs none", asked)
	}
}

// A registry that does not answer leaves the add on latest, with a warning
// that names the registry's error rather than a channel mismatch.
func TestAnUnreadableRegistryWarnsAndResolvesLatest(t *testing.T) {
	spectest.Proves(t, depsEditFeature, releaseSetRequirement, "an-unreadable-registry-warns-and-resolves-latest")
	orig := lookupDepsEditPackument
	t.Cleanup(func() { lookupDepsEditPackument = orig })
	ctx, root := depsEditWorkspace(t, map[string]string{
		"package.json":          canaryRoot,
		"bun.lock":              "{}",
		"apps/web/package.json": `{"name":"web"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "web", Path: "apps/web", Modules: []string{"@putnami/database"}}}, false)
	stubRegistry(t, map[string]string{"@putnami/database@latest": latestVersion})
	lookupDepsEditPackument = func(*pctx.Context, string) (npmPackument, error) {
		return npmPackument{}, errors.New("packument request failed (registry npm.example, HTTP 401)")
	}
	stubBun(t)
	recordCalls(t)
	emit := jsonl.New()
	var messages []string
	emit.Observe(func(m string) { messages = append(messages, m) })
	if status, _, err := runDepsEdit(ctx, emit, nil); err != nil || status != "OK" {
		t.Fatalf("runDepsEdit = %q, %v; want OK", status, err)
	}
	if got := readFile(t, filepath.Join(root, "package.json")); !strings.Contains(got, `"@putnami/database": "^`+latestVersion+`"`) {
		t.Fatalf("the add did not resolve latest:\n%s", got)
	}
	if !slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(m, "HTTP 401") && strings.Contains(m, "did not answer") }) {
		t.Fatalf("no warning names the registry error: %q", messages)
	}
}

// A workspace with no other @putnami/* entry has no channel to follow, and one
// whose entries are ranges follows latest: the add resolves latest, quietly.
func TestAnAddWithNoPutnamiEntryResolvesLatest(t *testing.T) {
	spectest.Proves(t, depsEditFeature, releaseSetRequirement, "an-add-with-no-putnami-entry-resolves-latest")
	ctx, dir := depsEditWorkspace(t, map[string]string{
		"package.json":          bunRoot,
		"bun.lock":              "{}",
		"apps/api/package.json": `{"name":"api"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@putnami/database"}}}, false)
	asked := stubRegistry(t, map[string]string{
		"@putnami/database@latest": "1.4.2",
		"@putnami/database@canary": "1.5.0-1",
	})
	stubBun(t)
	recordCalls(t)

	runDepsEditOK(t, ctx)

	if root := readFile(t, filepath.Join(dir, "package.json")); !strings.Contains(root, `"@putnami/database": "^1.4.2"`) {
		t.Fatalf("the catalog does not hold ^ the latest version:\n%s", root)
	}
	if !slices.Equal(*asked, []string{"@putnami/database@latest"}) {
		t.Fatalf("registry lookups = %v; want latest only", *asked)
	}

	// A catalog of ranges older than latest follows latest, with no warning.
	ctx2, dir2 := depsEditWorkspace(t, map[string]string{
		"package.json":          "{\n  \"name\": \"shop\",\n  \"private\": true,\n  \"workspaces\": [\"apps/*\"],\n  \"catalog\": {\n    \"@putnami/web\": \"^1.4.0\"\n  }\n}\n",
		"bun.lock":              "{}",
		"apps/api/package.json": `{"name":"api"}`,
	}, depsEditAdd, []depsEditEntry{{Project: "api", Path: "apps/api", Modules: []string{"@putnami/database"}}}, false)
	stubRegistry(t, map[string]string{
		"@putnami/web@latest":      "1.4.2",
		"@putnami/database@latest": "1.4.2",
	})
	emit := jsonl.New()
	var messages []string
	emit.Observe(func(m string) { messages = append(messages, m) })
	if status, _, err := runDepsEdit(ctx2, emit, nil); err != nil || status != "OK" {
		t.Fatalf("runDepsEdit = %q, %v; want OK", status, err)
	}
	if root := readFile(t, filepath.Join(dir2, "package.json")); !strings.Contains(root, `"@putnami/database": "^1.4.2"`) {
		t.Fatalf("a catalog of ranges does not get ^ the latest version:\n%s", root)
	}
	if slices.ContainsFunc(messages, func(m string) bool { return strings.Contains(m, "resolves latest") }) {
		t.Fatalf("a catalog of ranges warned: %q", messages)
	}
}

// storeEntry writes a Bun store entry for name at version, with deps linked
// beside it, and returns the package directory.
func storeEntry(t *testing.T, dir, name, version string, deps map[string]string) string {
	t.Helper()
	short := strings.TrimPrefix(name, putnamiScope)
	pkgDir := filepath.Join(dir, "node_modules", ".bun", "@putnami+"+short+"@"+version, "node_modules", "@putnami", short)
	manifest := `{"name":"` + name + `","version":"` + version + `"`
	if len(deps) > 0 {
		var parts []string
		for dep, v := range deps {
			parts = append(parts, `"`+dep+`":"`+v+`"`)
			target := filepath.Join(dir, "node_modules", ".bun", "@putnami+"+strings.TrimPrefix(dep, putnamiScope)+"@"+v, "node_modules", "@putnami", strings.TrimPrefix(dep, putnamiScope))
			link(t, target, filepath.Join(filepath.Dir(pkgDir), strings.TrimPrefix(dep, putnamiScope)))
		}
		manifest += `,"dependencies":{` + strings.Join(parts, ",") + `}`
	}
	writeProbeFile(t, filepath.Join(pkgDir, "package.json"), manifest+"}")
	return pkgDir
}

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// Two @putnami/application installed side by side, each required by a
// package of another release set: install, deps add and a failed build name
// both versions, what requires each, the catalog's entries and the command
// that aligns them.
func TestAMixedReleaseSetNamesBothVersions(t *testing.T) {
	spectest.Proves(t, depsEditFeature, releaseSetRequirement, "a-mixed-release-set-names-both-versions")
	_, dir := makeTestCtx(t)
	writeProbeFile(t, filepath.Join(dir, "package.json"), "{\n  \"name\": \"shop\",\n  \"workspaces\": [\"apps/*\"],\n  \"catalog\": {\n    \"@putnami/application\": \""+canaryVersion+"\",\n    \"@putnami/database\": \"^"+latestVersion+"\",\n    \"@putnami/web\": \""+canaryVersion+"\"\n  }\n}\n")
	storeEntry(t, dir, "@putnami/application", canaryVersion, nil)
	storeEntry(t, dir, "@putnami/application", latestVersion, nil)
	web := storeEntry(t, dir, "@putnami/web", canaryVersion, map[string]string{"@putnami/application": canaryVersion})
	database := storeEntry(t, dir, "@putnami/database", latestVersion, map[string]string{"@putnami/application": latestVersion})
	project := filepath.Join(dir, "apps", "web")
	link(t, web, filepath.Join(project, "node_modules", "@putnami", "web"))
	link(t, database, filepath.Join(project, "node_modules", "@putnami", "database"))

	writeProbeFile(t, filepath.Join(project, "package.json"), `{"name":"web"}`)
	// install passes no project: it starts from every member.
	skew := putnamiReleaseSkew(dir)
	for _, want := range []string{
		"@putnami/application at " + latestVersion + " (required by @putnami/database " + latestVersion + ") and " + canaryVersion + " (required by @putnami/web " + canaryVersion + ")",
		"The catalog holds @putnami/application " + canaryVersion + ", @putnami/database ^" + latestVersion + ", @putnami/web " + canaryVersion,
		putnamiAlignCommand,
	} {
		if !strings.Contains(skew, want) {
			t.Fatalf("the skew message lacks %q:\n%s", want, skew)
		}
	}

	// A failed build reports it as a warning.
	emit := jsonl.New()
	var messages []string
	emit.Observe(func(m string) { messages = append(messages, m) })
	reportPutnamiReleaseSkew(emit, dir, project)
	if !slices.Equal(messages, []string{skew}) {
		t.Fatalf("the build reported %q, want the skew", messages)
	}
}

// An upgrade leaves the old store entry behind, linked from nowhere: it is no
// skew.
func TestAStaleStoreEntryIsNoSkew(t *testing.T) {
	spectest.Proves(t, depsEditFeature, releaseSetRequirement, "a-stale-store-entry-is-no-skew")
	_, dir := makeTestCtx(t)
	storeEntry(t, dir, "@putnami/application", latestVersion, nil)
	storeEntry(t, dir, "@putnami/web", latestVersion, map[string]string{"@putnami/application": latestVersion})
	storeEntry(t, dir, "@putnami/application", canaryVersion, nil)
	web := storeEntry(t, dir, "@putnami/web", canaryVersion, map[string]string{"@putnami/application": canaryVersion})
	link(t, web, filepath.Join(dir, "node_modules", "@putnami", "web"))

	if skew := putnamiReleaseSkew(dir); skew != "" {
		t.Fatalf("a stale store entry reports a skew: %s", skew)
	}
	if got := len(installedPutnamiPackages(dir)); got != 2 {
		t.Fatalf("installed @putnami/* packages = %d, want the 2 the root reaches", got)
	}
}
