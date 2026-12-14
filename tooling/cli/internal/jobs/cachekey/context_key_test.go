package cachekey

import (
	"os"
	"path/filepath"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A key's context folds everything its key folds but what the files hold: it
// stays when a file the key reads, its closure's included, changes, and moves
// with a parameter, a dependency's key and a pattern, as the key does. It
// computes no key, and a consumer of an invocation-scoped resource has none.
func TestAKeyContextFoldsEverythingButTheFilesContents(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("lib/infra/requirements.json", `{"protocolVersion":2}`)
	write("app/src/main.go", "package main\n")
	lib := &workspacemodel.Project{ID: "/lib", Name: "lib", Path: "lib"}
	app := &workspacemodel.Project{ID: "/app", Name: "app", Path: "app", Dependencies: []string{"lib"}}
	ws := workspacemodel.NewWorkspace(root, nil, []*workspacemodel.Project{lib, app})
	ws.Graph = workspacemodel.BuildGraph(ws.Projects)
	job := &jobmodel.ScheduledJob{
		Project:   app,
		DependsOn: []string{"/lib:build~build"},
		Extension: &extensionmodel.ExtensionDescription{Name: "@test/ext", Path: t.TempDir()},
		JobDef: &extensionmodel.JobDefinition{
			Name: "build~compile", CommandName: "build", ExtensionName: "@test/ext", Cache: true,
			TaskCachePolicy: &extensionmodel.TaskCachePolicy{Key: &extensionproto.TaskCacheKey{
				Files:        []string{"src/**"},
				Params:       []string{"target"},
				ClosureFiles: []string{"infra/requirements.json"},
			}},
		},
	}
	declareCacheTestTask(job, "compile")
	cache := store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
	params := extensionmodel.ParamMap{"target": "linux"}
	hashes := map[string]string{"/lib:build~build": "lib-key"}
	derive := func() (context, key string) {
		t.Helper()
		before := KeysComputed()
		context, err := ComputeJobContextKey(ws, job, params, nil, cache, hashes)
		if err != nil || context == "" || KeysComputed() != before {
			t.Fatalf("context %q (%v), with %d keys computed: want a context and no key", context, err, KeysComputed()-before)
		}
		key, err = ComputeJobCacheHash(ws, job, params, nil, cache, hashes)
		if err != nil || key == context {
			t.Fatalf("key %q (%v), the context %q: want a key apart from its context", key, err, context)
		}
		return context, key
	}
	context, key := derive()

	// Fresh managers, so no memo of the files answers for them.
	edit := func(rel, content string) (string, string) {
		write(rel, content)
		cache = store.NewCacheManager(store.NewLocalStore(filepath.Join(root, ".putnami", "store")))
		return derive()
	}
	for _, rel := range []string{"app/src/main.go", "lib/infra/requirements.json"} {
		if c, k := edit(rel, "edited "+rel); c != context || k == key {
			t.Errorf("an edit of %s gave the context %q and the key %q, want the context %q and another key", rel, c, k, context)
		} else {
			key = k
		}
	}
	// A pattern that selects no file moves no key, which hashes the files it
	// selects; it moves the context, which cannot see what it selects.
	for _, move := range []struct {
		name     string
		apply    func()
		keyMoves bool
	}{
		{"a parameter", func() { params = extensionmodel.ParamMap{"target": "darwin"} }, true},
		{"a dependency's key", func() { hashes = map[string]string{"/lib:build~build": "lib-key, again"} }, true},
		{"a pattern", func() { job.JobDef.TaskCachePolicy.Key.Files = []string{"src/**", "go.mod"} }, false},
	} {
		move.apply()
		c, k := derive()
		if c == context || (k != key) != move.keyMoves {
			t.Errorf("%s gave the context %q and the key %q, after %q and %q", move.name, c, k, context, key)
		}
		context, key = c, k
	}

	// A precompute, as a remote cache's negotiation runs it, takes the kept
	// key of a task whose context holds, and keys the task whose context
	// moved.
	// Its dependency is not in the plan, so it folds no dependency key there.
	_, alone, err := KeyKeptOrComputed(nil, ws, job, params, nil, cache, map[string]string{})
	if err != nil || alone == "" || alone == context {
		t.Fatalf("the context with no dependency key is %q (%v), after %q", alone, err, context)
	}
	kept := map[string]KeptKey{job.Key(): {Context: alone, Key: "kept"}}
	if keys, err := PrecomputeKeys(ws, []*jobmodel.ScheduledJob{job}, params, nil, cache, CacheBypass{}, WithKeptKeys(kept)); err != nil || keys[job.Key()] != "kept" {
		t.Errorf("a precompute with the task's kept key and context gave %v (%v), want the kept key", keys, err)
	}
	computed, err := PrecomputeKeys(ws, []*jobmodel.ScheduledJob{job}, params, nil, cache, CacheBypass{})
	if err != nil || computed[job.Key()] == "" || computed[job.Key()] == "kept" {
		t.Fatalf("a precompute with no kept key gave %v (%v)", computed, err)
	}
	kept[job.Key()] = KeptKey{Context: "moved", Key: "kept"}
	if keys, err := PrecomputeKeys(ws, []*jobmodel.ScheduledJob{job}, params, nil, cache, CacheBypass{}, WithKeptKeys(kept)); err != nil || keys[job.Key()] != computed[job.Key()] {
		t.Errorf("a precompute with a moved context gave %v (%v), want the key it computes, %v", keys, err, computed)
	}

	job.InvocationProducer = &jobmodel.ScheduledJob{Project: lib}
	if c, err := ComputeJobContextKey(ws, job, params, nil, cache, hashes); err != nil || c != "" {
		t.Errorf("a consumer of an invocation-scoped resource has the context %q (%v), want none", c, err)
	}
}
