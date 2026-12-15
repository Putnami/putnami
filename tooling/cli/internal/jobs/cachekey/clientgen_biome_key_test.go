package cachekey

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
)

// The TypeScript client emitter formats with the workspace's Biome
// configuration, which may extend the one an installed extension ships under
// .putnami/bin/extensions/<name>, a link to the installed version. The
// committed @putnami/clientgen manifest's client-generate-ts key must move when
// that file changes and when an upgrade points the link at another version
// whose file differs, and keep its value when nothing moved.
func TestClientgenTsKeyFollowsAnInstalledExtensionBiomeConfiguration(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	repoRoot := findJobsRepoRoot(t)
	clientgen := extension.LoadExtensionFromDir(filepath.Join(repoRoot, "tooling", "clientgen-extension"), "/tooling/clientgen-extension")
	if clientgen == nil {
		t.Fatal("load the @putnami/clientgen manifest")
	}
	clientgen.LocalSource = false
	clientgen.RelPath = "tooling/clientgen-extension"
	pinInstalledTree(t, clientgen)
	task, ok := clientgen.Tasks["client-generate-ts"]
	if !ok || task.Cache == nil || task.Cache.Key == nil {
		t.Fatal("the @putnami/clientgen manifest declares no client-generate-ts cache key")
	}

	root := t.TempDir()
	installedRoot := filepath.Join(root, ".putnami", "extensions", "@putnami-typescript")
	writeTestFile(t, filepath.Join(installedRoot, "0.6.0", "config", "biome.json"), `{"formatter":{"lineWidth":120}}`)
	writeTestFile(t, filepath.Join(installedRoot, "0.6.1", "config", "biome.json"), `{"formatter":{"lineWidth":100}}`)
	links := filepath.Join(root, ".putnami", "bin", "extensions")
	if err := os.MkdirAll(links, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(links, "putnami-typescript")
	install := func(version string) {
		t.Helper()
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "..", "extensions", "@putnami-typescript", version), link); err != nil {
			t.Skipf("this host cannot create the link an installed extension uses: %v", err)
		}
	}
	install("0.6.0")
	writeTestFile(t, filepath.Join(root, "biome.json"), `{"extends":["./.putnami/bin/extensions/putnami-typescript/config/biome.json"]}`)
	writeTestFile(t, filepath.Join(root, "package.json"), `{"name":"workspace"}`)
	writeTestFile(t, filepath.Join(root, "clients", "catalog-ts", "package.json"), `{"name":"@example/catalog-client"}`)
	writeTestFile(t, filepath.Join(root, "clients", "catalog-ts", "putnami.json"), `{"name":"catalog-ts"}`)

	project := &workspacemodel.Project{ID: "/clients/catalog-ts", Name: "catalog-ts", Path: "clients/catalog-ts"}
	ws := workspacemodel.NewWorkspace(root, &wsproto.Config{}, []*workspacemodel.Project{project})
	job := func(key extensionmodel.TaskCacheKey) *jobmodel.ScheduledJob {
		return &jobmodel.ScheduledJob{
			Project:   project,
			Extension: clientgen,
			Step:      &extensionmodel.PipelineStep{Task: "client-generate-ts"},
			JobDef: &extensionmodel.JobDefinition{
				Name: "client-generate-ts", CommandName: "build", ExtensionName: clientgen.Name, Cache: true,
				TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &key},
			},
		}
	}
	declared := job(*task.Cache.Key)
	key := func(job *jobmodel.ScheduledJob) string {
		t.Helper()
		cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
		got, err := ComputeJobCacheHash(ws, job, nil, nil, cache, nil)
		if err != nil {
			t.Fatalf("compute the client-generate-ts key: %v", err)
		}
		return got
	}

	baseline := key(declared)
	if again := key(declared); again != baseline {
		t.Fatalf("the key moved with no input change (%s -> %s)", baseline, again)
	}

	writeTestFile(t, filepath.Join(installedRoot, "0.6.0", "config", "biome.json"), `{"formatter":{"lineWidth":80}}`)
	edited := key(declared)
	if edited == baseline {
		t.Error("an edit of the installed extension's Biome configuration did not move the key")
	}

	install("0.6.1")
	if upgraded := key(declared); upgraded == edited {
		t.Error("an upgrade of the extension that ships the Biome configuration did not move the key")
	}

	// Without the glob that names installed extension configurations, the same
	// edit leaves the key where it was: the glob is what folds the file.
	undeclared := *task.Cache.Key
	undeclared.WorkspaceFiles = slices.DeleteFunc(slices.Clone(undeclared.WorkspaceFiles), func(glob string) bool {
		return glob == ".putnami/bin/extensions/*/config/biome.json"
	})
	if len(undeclared.WorkspaceFiles) == len(task.Cache.Key.WorkspaceFiles) {
		t.Fatal("the client-generate-ts key declares no installed extension Biome configuration glob")
	}
	without := job(undeclared)
	before := key(without)
	writeTestFile(t, filepath.Join(installedRoot, "0.6.1", "config", "biome.json"), `{"formatter":{"lineWidth":90}}`)
	if after := key(without); after != before {
		t.Error("the key moved without the installed extension glob; the control no longer isolates the glob")
	}
}
