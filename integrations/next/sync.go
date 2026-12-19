package next

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/tooling/observe/detect/nodeworkspace"
	"go.putnami.dev/tooling/stacks"
)

// SyncJob is the job name of the workspace sync task.
const SyncJob = "workspace-sync"

// CheckJob is the job name of the task that fails on a stale project.
const CheckJob = "next-graph-check"

// Tag is the tag the sync writes on each app's project.
const Tag = "next"

// SyncResult is what one sync did.
type SyncResult = stacks.GraphResult

// Diagnostic codes of the sync.
const (
	// CodeSyncFailed is a sync that failed and wrote nothing.
	CodeSyncFailed = "next" + stacks.SyncFailedSuffix
	// CodeSyncStale is an app whose putnami.json no longer matches its
	// package.json.
	CodeSyncStale = "next" + stacks.SyncStaleSuffix
)

// skippedDirs are the directory names the walk for apps never enters, besides
// hidden directories: outputs, dependencies, and test fixtures.
var skippedDirs = []string{"node_modules", "dist", "out", "build", "testdata"}

// Sync writes into the putnami.json of each Next.js app under root the
// extension, the next tag, in disable.jobs each of build, lint and test its
// package.json has no script for, and as its filePatterns the root lockfile
// when the app lies below the root, which no edge reaches. It retracts the
// extension from a directory that is no app any more. A directory whose
// putnami.json names extensions without this one is no app of the sync's.
func Sync(ctx context.Context, root string, stderr io.Writer) (SyncResult, error) {
	return synchronize(ctx, root, stderr, false)
}

func synchronize(_ context.Context, root string, _ io.Writer, dry bool) (SyncResult, error) {
	apps, err := FindApps(root)
	if err != nil {
		return SyncResult{}, err
	}
	packages := make([]stacks.GraphPackage, 0, len(apps))
	for _, app := range apps {
		// An app with none of the scripts runs nothing, so it is no project,
		// as Detect answers; the root is never one.
		if len(app.Scripts) == 0 || app.Dir == wsproto.ProbeRootPath {
			continue
		}
		if extensions := declaredExtensions(root, app.Dir); len(extensions) > 0 && !slices.Contains(extensions, ExtensionName) {
			continue
		}
		var disabled []string
		for _, task := range Tasks {
			if !slices.Contains(app.Scripts, task) {
				disabled = append(disabled, task)
			}
		}
		packages = append(packages, stacks.GraphPackage{Dir: app.Dir, Disabled: disabled, Inputs: rootLockfiles(root, app.Dir)})
	}
	result, err := graphSync.Apply(root, packages, dry)
	if err != nil {
		return SyncResult{}, err
	}
	result.Export = nodeworkspace.PackageJSON
	return result, nil
}

// graphSync writes the projects of the Next.js apps: a directory that holds
// a Next.js config is the sync's.
var graphSync = stacks.GraphSync{
	Extension:      ExtensionName,
	HoldsBuildFile: func(root, dir string) bool { return configFile(root, dir) != "" },
	SkippedDirs:    append(slices.Clone(skippedDirs), ".next"),
	Tag:            Tag,
	Jobs:           Tasks,
	// The apps come from the repository's own files: when the last one goes,
	// its project is retracted.
	EmptyRetracts: true,
}

// FindApps walks root for Next.js apps, sorted by directory. Hidden
// directories and those skippedDirs names are not entered.
func FindApps(root string) ([]App, error) {
	var apps []App
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if p != root && (strings.HasPrefix(d.Name(), ".") || slices.Contains(skippedDirs, d.Name())) {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(rel)
		app, ok, err := ReadApp(root, dir)
		if err != nil {
			return err
		}
		if ok {
			apps = append(apps, app)
		}
		return nil
	})
	return apps, err
}

// rootLockfiles are the lockfiles of the workspace root, relative to dir, for
// an app below the root: a change to one selects the app.
func rootLockfiles(root, dir string) []string {
	if dir == wsproto.ProbeRootPath {
		return nil
	}
	var out []string
	for _, name := range lockfiles {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
			rel, err := filepath.Rel(filepath.FromSlash(dir), name)
			if err == nil {
				out = append(out, filepath.ToSlash(rel))
			}
		}
	}
	return out
}

// graphJobs are the workspace sync task and the validate task.
var graphJobs = stacks.GraphJobs{
	Tool:          "next",
	GraphFile:     nodeworkspace.PackageJSON,
	ExportCommand: "putnami projects sync",
	Sync:          synchronize,
}

// RunSync is the job of the workspace sync task: Sync on the workspace root,
// reported line by line.
func RunSync(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	return graphJobs.RunSync(ctx, emit, args)
}

// RunCheck is the job of the validate task: it fails when a sync would change
// a putnami.json, such as after an app gains or loses a script.
func RunCheck(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	return graphJobs.RunCheck(ctx, emit, args)
}
