package planner

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// planCache owns invocation-stable planner facts and memoizes the filesystem
// probes repeated while matching every (project, command) pair. Activation
// files and the effective command facts don't change during a Plan invocation,
// so the same answers are shared by every pipeline expansion.
type planCache struct {
	// effectiveCommands is keyed by project ID + NUL + provider name. Each value
	// is the immutable subset of requested root commands that actually matched
	// that provider on that selected project.
	effectiveCommands map[string]map[string]bool
	// effectiveCommandParams uses the same key, then command name, to retain the
	// fully resolved parameter bag for each effective command.
	effectiveCommandParams map[string]map[string]extensionmodel.ParamMap

	// extActivates is keyed by extName + "\x00" + projRoot and memoizes the
	// "any job of this extension that activates in this project?" answer.
	extActivates map[string]bool

	// hasFiles is keyed by projRoot + "\x00" + joined patterns and memoizes
	// the filesystem-glob result. Patterns are joined with "\x01" — both
	// separators are illegal in filesystem paths and pattern globs, so no
	// real key can collide with another.
	hasFiles map[string]bool
	// projectRoots is the loaded workspace's complete project inventory. A
	// recursive activation probe may enter ordinary source directories, but
	// not a nested project that owns its own files.
	projectRoots map[string]bool

	// closureRoots is keyed by project ID and memoizes the absolute roots of a
	// project's dependency closure, so a closureFiles gate walks the graph once
	// per project instead of once per (project, command, step).
	closureRoots map[string][]string

	// ownedChangedFiles is keyed by project ID and holds the run's changed files
	// each project owns, project-relative (workspacemodel.OwnedChangedFiles). A
	// changedFiles gate and a context binding read it; it is nil when the run
	// measured no diff, so a gated step plans nowhere and a binding binds
	// nothing.
	ownedChangedFiles map[string][]string

	// activation is keyed by a gate's activation key and memoizes its answer,
	// so a gate two commands share for one project is decided once per Plan.
	activation map[string]bool
	// rootsDigest names the workspace's project roots, relative to its root:
	// a recursive gate enters no other project's root, so its kept answer
	// depends on them. newPlanCache sets it with projectRoots; a cache it
	// leaves empty keeps no activation answer between runs.
	rootsDigest string
	// wsRoot is the workspace root a job's activation files are kept under,
	// with their witnesses (workspace.RecordActivation); "" keeps none.
	wsRoot string

	// ws is the workspace planned, nil for a cache built without one.
	ws *workspacemodel.Workspace
	// closureAsks counts the closures the plan's activation gates asked for.
	closureAsks int
	// dependencyClosures is keyed by project ID and memoizes the projects a
	// `^command` dependency plans its command in (dependencyClosureOf).
	dependencyClosures map[string][]string
	// units is the plan's memo of its units, nil when the plan keeps none
	// (Plan): only PlanWithUnits takes and keeps them.
	units *unitMemo
}

// newPlanCache returns an empty cache for a plan of ws; callers do not need to
// know its shape. With ws, it holds the workspace's project roots, which a
// recursive activation probe does not enter, and names them (rootsDigest), so
// the activation answers it decides are kept between runs under ws.Root. A nil
// ws keeps none.
func newPlanCache(ws *workspacemodel.Workspace) *planCache {
	cache := &planCache{
		effectiveCommands:      make(map[string]map[string]bool),
		effectiveCommandParams: make(map[string]map[string]extensionmodel.ParamMap),
		extActivates:           make(map[string]bool),
		hasFiles:               make(map[string]bool),
		projectRoots:           make(map[string]bool),
		closureRoots:           make(map[string][]string),
		dependencyClosures:     make(map[string][]string),
		activation:             make(map[string]bool),
	}
	if ws == nil {
		return cache
	}
	rels := make([]string, 0, len(ws.Projects))
	for _, project := range ws.Projects {
		cache.projectRoots[filepath.Clean(filepath.Join(ws.Root, filepath.FromSlash(project.Path)))] = true
		rels = append(rels, filepath.ToSlash(filepath.Clean(project.Path)))
	}
	slices.Sort(rels)
	rootsSum := sha256.Sum256([]byte(strings.Join(rels, "\x00")))
	cache.rootsDigest = hex.EncodeToString(rootsSum[:])
	cache.wsRoot = ws.Root
	cache.ws = ws
	return cache
}

func hasActivationFiles(projRoot string, patterns []string, cache *planCache) bool {
	if cache != nil {
		key := projRoot + "\x00" + strings.Join(patterns, "\x01")
		if v, ok := cache.hasFiles[key]; ok {
			return v
		}
		// The answer a run kept with the stats of what its walk read answers
		// while they hold (the witness of a step gate,
		// applied to a job's activation files). Its key holds what the files
		// do not: the project, the patterns and the project roots a walk does
		// not enter.
		rel, err := filepath.Rel(cache.wsRoot, projRoot)
		if cache.wsRoot == "" || cache.rootsDigest == "" || err != nil {
			workspace.NoteUnwitnessedActivation()
			v := hasActivationFilesUncached(projRoot, patterns, cache.projectRoots)
			cache.hasFiles[key] = v
			return v
		}
		witnessKey := "files\x00" + filepath.ToSlash(rel) + "\x00" + strings.Join(patterns, "\x01") + "\x00" + cache.rootsDigest
		v, held := workspace.HeldActivation(cache.wsRoot, witnessKey)
		if !held {
			probe := workspace.NewActivationProbe(cache.wsRoot)
			v = workspace.HasActivationFilesProbed(projRoot, patterns, cache.projectRoots, probe)
			workspace.RecordActivation(cache.wsRoot, witnessKey, v, probe)
		}
		cache.hasFiles[key] = v
		return v
	}
	workspace.NoteUnwitnessedActivation()
	return hasActivationFilesUncached(projRoot, patterns, nil)
}

func hasActivationFilesUncached(projRoot string, patterns []string, projectRoots map[string]bool) bool {
	return workspace.HasActivationFiles(projRoot, patterns, projectRoots)
}

// mergeCommandParams builds the full resolved params for plan-time `if` evaluation.
// Merge order matches the TS SDK's evalJobOptions and BuildJobContext:
// workspace config defaults → manifest flag defaults → project options → CLI flags.
func mergeCommandParams(
	ws *workspacemodel.Workspace,
	proj *workspacemodel.Project,
	ext *extensionmodel.ExtensionDescription,
	cmdName string,
	jobDef *extensionmodel.JobDefinition,
	commandParams map[string]any,
) map[string]any {
	var configDefaults map[string]any
	if ws.Config != nil {
		configDefaults = ws.Config.GetCommandDefaults(cmdName, ext.Name)
	}

	// Commands with the injectPublishChannels trait (package/publish by
	// verb default) auto-activate the project's declared channels, so
	// --go/--docker CLI flags aren't required.
	var publishChannels []string
	if jobDef.Traits.InjectPublishChannels {
		publishChannels = proj.Publish
	}

	return cachekey.MergeParamLayers(configDefaults, jobDef, nil, proj, ext.Name, cmdName, publishChannels, commandParams)
}

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, item := range items {
		m[item] = true
	}
	return m
}
