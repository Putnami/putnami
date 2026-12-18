// Package workspace handles workspace detection, project discovery,
// dependency graph construction, and project filtering.
package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// loadCache memoizes Load results per absolute root path. A single CLI
// invocation calls Load at least twice (extension discovery + runJobCommands)
// and each call does a full multi-scope config merge plus O(N) project
// discovery; without this cache the cost is paid twice on every command.
//
// The workspace index is different from ordinary source input: another
// Putnami process may publish it while a long-lived process that already read
// it is still running. Every entry therefore carries the atomic snapshot file's identity.
// The warm path is one stat; when WriteSnapshot replaces the file, os.SameFile
// changes even if size and timestamps happen to match, and the next Load
// rebuilds from the new provider view.
var loadCache sync.Map // map[string]loadCacheEntry

type loadCacheEntry struct {
	workspace *workspacemodel.Workspace
	index     snapshotFileIdentity
}

type snapshotFileIdentity struct {
	info    os.FileInfo
	errText string
}

func snapshotIdentity(root string) snapshotFileIdentity {
	info, err := os.Stat(SnapshotPath(root))
	if err == nil {
		return snapshotFileIdentity{info: info}
	}
	if os.IsNotExist(err) {
		return snapshotFileIdentity{}
	}
	return snapshotFileIdentity{errText: err.Error()}
}

func (id snapshotFileIdentity) same(other snapshotFileIdentity) bool {
	if id.errText != other.errText || (id.info == nil) != (other.info == nil) {
		return false
	}
	if id.info == nil {
		return true
	}
	return id.info.Size() == other.info.Size() &&
		id.info.ModTime().Equal(other.info.ModTime()) &&
		os.SameFile(id.info, other.info)
}

// loadKey normalizes the cache key. Different relative spellings of the
// same root resolve to one entry, and a missing/inaccessible root falls
// back to the raw input so the slow path can surface the error. It is the
// root Load assigns (canonicalRoot), so a root reached through a link,
// a Windows junction included, shares the entry of the directory it names.
func loadKey(root string) string {
	return workspacemodel.CanonicalRoot(root)
}

// InvalidateLoadCache drops the cached *Workspace for root. Tests use
// this between scenarios; production callers should not need it because
// watch mode does not re-Load within a session.
func InvalidateLoadCache(root string) {
	loadCache.Delete(loadKey(root))
}

// FindRoot walks upward from startDir to the nearest directory that holds
// putnami.workspace.json, the only workspace marker. It returns os.ErrNotExist
// when no directory up to the filesystem root holds one.
func FindRoot(startDir string) (string, error) {
	dir := startDir
	for {
		if wsproto.IsWorkspaceConfig(dir) {
			return workspacemodel.CanonicalRoot(dir), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", os.ErrNotExist
}

// Load discovers the workspace from the given root path. Results are
// memoized per absolute root for the process lifetime; the first call
// pays the full multi-scope config merge + project discovery cost and
// subsequent calls reuse the same *Workspace.
func Load(root string) (*workspacemodel.Workspace, error) {
	key := loadKey(root)
	for range 2 {
		currentIndex := snapshotIdentity(root)
		if cached, ok := loadCache.Load(key); ok {
			if entry, ok := cached.(loadCacheEntry); ok && entry.workspace != nil && entry.index.same(currentIndex) {
				return entry.workspace, nil
			}
		}
		ws, err := loadUncached(root)
		if err != nil {
			return nil, err
		}
		// Bind the workspace only when the index identity stayed fixed across the
		// read. If another process published between the two stats, retry so a
		// pre-index graph can never be cached under the new file's identity.
		if !currentIndex.same(snapshotIdentity(root)) {
			continue
		}
		candidate := loadCacheEntry{workspace: ws, index: currentIndex}
		if actual, loaded := loadCache.LoadOrStore(key, candidate); loaded {
			if entry, ok := actual.(loadCacheEntry); ok && entry.workspace != nil && entry.index.same(currentIndex) {
				return entry.workspace, nil
			}
			loadCache.Store(key, candidate)
		}
		return ws, nil
	}

	// A continuously replaced index is still safe to read because each publish
	// is atomic. Keep this complete point-in-time view under the identity from
	// before its read; the next Load will necessarily miss if the file moved.
	currentIndex := snapshotIdentity(root)
	ws, err := loadUncached(root)
	if err != nil {
		return nil, err
	}
	loadCache.Store(key, loadCacheEntry{workspace: ws, index: currentIndex})
	return ws, nil
}

func loadUncached(root string) (*workspacemodel.Workspace, error) {
	root = workspacemodel.CanonicalRoot(root)
	cfg := wsproto.Load(root)

	projects := discoverProjects(root, cfg)
	resolveContractBindings(root, projects)
	return assembleLoaded(root, cfg, projects, func() (*wsproto.ScopeIndex, error) {
		return wsproto.ScanAllScopes(root, projectPaths(projects))
	})
}

// projectPaths is each project's path, in order.
func projectPaths(projects []*workspacemodel.Project) []string {
	paths := make([]string, len(projects))
	for i, project := range projects {
		paths[i] = project.Path
	}
	return paths
}

// assembleLoaded is the workspace a load of root makes of cfg and projects,
// whose configuration and contract bindings are resolved: the checks, the
// recorded provider view, the warnings, the scope index scopes returns and the
// registries. It reads the workspace index and, through scopes, what the
// caller has it read.
func assembleLoaded(root string, cfg *wsproto.Config, projects []*workspacemodel.Project, scopes func() (*wsproto.ScopeIndex, error)) (*workspacemodel.Workspace, error) {
	if err := checkDuplicateIDs(projects); err != nil {
		return nil, err
	}
	if err := checkProjectConfigDiagnostics(root, projects); err != nil {
		return nil, err
	}
	ws := workspacemodel.NewWorkspace(root, cfg, projects)
	ws.SetDelegatingExtensions(func() map[string]bool { return delegatingExtensions(root, cfg, ws.ProjectPaths()) })

	// An authored `jobs` block is parsed and then dropped on the floor.
	// Project-level job definitions were never wired into planning, and they are
	// not going to be — a raw command/args override would bypass the declared
	// reads/writes and the contract digest that every scheduled task folds into
	// its cache key. Saying so at load time is the whole contract: the key is
	// accepted by the parser, so without this the operator's config silently does
	// nothing.
	if declaring := projectsDeclaringJobs(ws); len(declaring) > 0 {
		ws.AddWarning(workspacemodel.WarningCodeJobsIgnored, fmt.Sprintf(
			"%d project(s) (%s) declare `jobs` in %s, but project-level jobs are NOT implemented — "+
				"the key is parsed and ignored; use `disable.jobs` to opt out of an extension-provided job, "+
				"or `tasks` for per-project execution tuning",
			len(declaring), strings.Join(declaring, ", "), wsproto.ConfigFilename))
	}

	if message := rootNotAdopted(root, cfg); message != "" {
		ws.AddWarning(workspacemodel.WarningCodeRootNotAdopted, message)
	}

	// Adopt the RECORDED provider view before any check runs.
	// Since the core parsers were deleted, a project's language
	// identity and its dependency edges come from the merged probe answer, and
	// `.putnami/workspace-index.json` is where the last one is stored.
	//
	// This costs one file read and NO extension process, which is the whole
	// point: every command that only READS the workspace — `projects list`,
	// `deps` — gets the same identity a probing run resolves, without paying
	// for a probe. A run that plans or executes over
	// the graph re-validates the snapshot and re-probes what moved
	// (Synchronize), then adopts again; adoption is idempotent, so the second
	// application either reproduces the first exactly or replaces it wholesale.
	//
	// An unreadable snapshot is recorded as a warning and treated as absent:
	// the next `putnami projects sync` rebuilds it, and refusing to load a
	// workspace because its index is corrupt would make the repair command
	// unreachable.
	snapshot, snapshotErr := LoadSnapshot(root)
	if snapshotErr != nil {
		ws.AddWarning(workspacemodel.WarningCodeIndexUnreadable, fmt.Sprintf(
			"workspace index could not be read and will be rebuilt on the next `putnami projects sync`: %v", snapshotErr))
	}
	merged := mergeRecordedResults(snapshot, ws)

	// The recorded view is VALIDATED before it is adopted.
	//
	// A recorded view that resolves two projects to one name, or that closes a
	// dependency cycle, fails the checks below.
	//
	// A rejected recorded view degrades to the un-adopted resolution — a
	// strictly smaller identity, the same one a fresh checkout has — and says so,
	// naming the file to rebuild or remove.
	if len(merged) > 0 {
		if err := ws.AdoptValidatedProbeView(merged); err != nil {
			ws.AddWarning(workspacemodel.WarningCodeProviderViewUnavailable, fmt.Sprintf(
				"workspace index %s records a provider view this workspace cannot adopt (%v); "+
					"continuing WITHOUT provider-derived identity — run `putnami projects sync` to rebuild it, "+
					"or delete %s", WorkspaceIndexFilename, err, SnapshotPath(root)))
			merged = nil
		}
	} else {
		ws.AdoptProbeViewUnvalidated(merged)
	}

	// A load that adopted NOTHING resolves every project from authored config
	// alone: no language identity, and no provider-derived dependency edges. That
	// is a legitimate state (a workspace with no adapter-declaring extension is
	// exactly this), but it is indistinguishable — from the outside — from a
	// workspace whose index is simply missing, and the read-only surfaces that
	// serve it (`projects list`, `deps`, `--impacted`) would
	// silently under-report every provider-derived edge.
	//
	// The cheap, precise signal that this workspace EXPECTS a provider view is a
	// declared member core cannot describe at all: a directory with no
	// putnami.json is a member only a marker scan could have found, so only a
	// provider knows what it is called and what it depends on.
	if len(merged) == 0 {
		if awaiting, total := projectsAwaitingProbe(ws); total > 0 {
			ws.AddWarning(workspacemodel.WarningCodeProviderViewUnavailable, fmt.Sprintf(
				"no workspace provider view (%s): %d project(s) (%s) resolve from authored config alone, so their "+
					"language identity and provider-derived dependency edges are missing — "+
					"run `putnami projects sync` to build the workspace index",
				WorkspaceIndexFilename, total, strings.Join(awaiting, ", ")))
		}
	}

	// Cycles surface here regardless of source (declared deps, provider-derived
	// edges, or implicit activated-scope edges). A cycle among projects whose
	// every task a build tool runs loads: the tool orders its own targets, and
	// the scheduler orders the components. Any other cycle is not recoverable
	// downstream, so it fails the load. Since the recorded view is validated
	// before adoption, reaching this is an AUTHORED cycle — one an operator can
	// fix by editing a putnami.json, without deleting anything.
	if err := ws.CycleError(); err != nil {
		return nil, err
	}

	// Detect name divergence: manifest identity vs scope-resolved name.
	//
	// ONLY when a provider view was adopted. Without one, every convention-named
	// project looks unaligned — its source identity has not been read yet — and
	// reporting that would tell an operator to `projects sync` a workspace whose
	// only problem is that it has never been probed. The run's probe phase
	// reports the real divergences once it has an answer.
	if len(merged) > 0 {
		for _, divergence := range workspacemodel.NameDivergences(ws) {
			ws.AddWarning(workspacemodel.WarningCodeNameDivergence, divergence)
		}
	}

	// Project names are identities: they key ProjectByName selection and the
	// config server's per-app storage prefix (the schema appName). A collision
	// silently makes one project unaddressable by name and clobbers another's
	// registered config, so a duplicate resolved name is a hard load error.
	//
	// As with the cycle check above, a recorded provider view can no longer
	// reach this: it was validated before adoption, so a collision here is one
	// the authored configuration itself declares.
	if err := workspacemodel.CheckDuplicateNames(ws.Projects); err != nil {
		return nil, err
	}

	// Build scope index (aggregated aliases and groups from all scopes).
	scopeIndex, err := scopes()
	if err != nil {
		return nil, fmt.Errorf("scan scopes: %w", err)
	}
	ws.ScopeIndex = scopeIndex
	ws.Lines = scopeIndex.Lines

	resolveRegistries(ws)

	return ws, nil
}

// resolveRegistries settles every registry endpoint the run will need, once, at
// the workspace boundary: the workspace section, and each project's effective
// view of it.
//
// A project's override replaces an ecosystem's entry WHOLE. The keys inside an
// entry belong to the ecosystem profile the owning extension declares, so a
// deep merge here would synthesize a document no profile validates — a project
// that states `registries.npm` states all of it.
func resolveRegistries(ws *workspacemodel.Workspace) {
	var declared map[string]json.RawMessage
	if ws.Config != nil {
		declared = ws.Config.Registries
	}
	ws.Registries = declared

	for _, project := range ws.Projects {
		var overrides map[string]json.RawMessage
		if project.Config != nil {
			overrides = project.Config.Registries
		}
		if len(overrides) == 0 {
			project.Registries = declared
			continue
		}
		effective := make(map[string]json.RawMessage, len(declared)+len(overrides))
		for ecosystem, entry := range declared {
			effective[ecosystem] = entry
		}
		for ecosystem, entry := range overrides {
			effective[ecosystem] = entry
		}
		project.Registries = effective
	}
}

// projectsDeclaringJobs lists the paths of every project whose putnami.json
// carries a top-level `jobs` object — the accepted-but-ignored surface the
// loader warns about.
//
// Presence, not size: `{"jobs": {}}` declares the key just as much as a
// populated one, and the project-marker scan already treats it that way (it
// keys off `Jobs != nil`). `"jobs": null` and an absent key leave the map nil
// and are quiet.
//
// Paths, not names: the path is what the operator has to open to remove the
// key. Sorted so one tree produces one warning string, run after run.
func projectsDeclaringJobs(ws *workspacemodel.Workspace) []string {
	if ws == nil {
		return nil
	}
	paths := make([]string, 0)
	for _, project := range ws.Projects {
		if project.Config == nil || project.Config.Jobs == nil {
			continue
		}
		paths = append(paths, project.Path)
	}
	sort.Strings(paths)
	return paths
}

// projectsAwaitingProbe lists the members core cannot describe on its own: a
// declared project directory with no putnami.json. Such a member became one
// through a marker scan, so its name, its type and its dependency edges exist
// only in a provider's answer.
//
// The list is bounded for the diagnostic (three paths and a count) because a
// workspace that has never been probed has ALL of them, and a warning that
// prints two hundred paths is one nobody reads.
func projectsAwaitingProbe(ws *workspacemodel.Workspace) (paths []string, total int) {
	const shown = 3
	paths = make([]string, 0, shown+1)
	for _, project := range ws.Projects {
		if project.Config != nil {
			continue
		}
		total++
		if len(paths) < shown {
			paths = append(paths, project.Path)
		}
	}
	if total > len(paths) {
		paths = append(paths, fmt.Sprintf("… and %d more", total-shown))
	}
	return paths, total
}

// checkDuplicateIDs returns an error when transparent group folders cause two
// physical project paths to collapse to the same logical ID. The diagnostic is
// sorted so workspace loading fails deterministically regardless of discovery
// order.
func checkDuplicateIDs(projects []*workspacemodel.Project) error {
	paths := make(map[string][]string, len(projects))
	for _, p := range projects {
		paths[p.ID] = append(paths[p.ID], p.Path)
	}

	duplicateIDs := make([]string, 0)
	for id, physicalPaths := range paths {
		if len(physicalPaths) > 1 {
			duplicateIDs = append(duplicateIDs, id)
		}
	}
	if len(duplicateIDs) == 0 {
		return nil
	}
	sort.Strings(duplicateIDs)

	parts := make([]string, len(duplicateIDs))
	for i, id := range duplicateIDs {
		physicalPaths := append([]string(nil), paths[id]...)
		sort.Strings(physicalPaths)
		parts[i] = fmt.Sprintf("%q (%s)", id, strings.Join(physicalPaths, ", "))
	}
	return fmt.Errorf(
		"duplicate project ID(s) %s; transparent group folders must not collapse distinct project paths to the same logical ID",
		strings.Join(parts, "; "),
	)
}

// checkProjectConfigDiagnostics turns invalid task deadline tuning into a
// deterministic workspace-load error. The loader validates only the new tasks
// block, so existing partial project configs stay as loadable as before.
func checkProjectConfigDiagnostics(root string, projects []*workspacemodel.Project) error {
	var offenders []*workspacemodel.Project
	for _, project := range projects {
		if project != nil && diag.HasErrors(project.ConfigDiagnostics) {
			offenders = append(offenders, project)
		}
	}
	if len(offenders) == 0 {
		return nil
	}
	sort.Slice(offenders, func(i, j int) bool { return offenders[i].Path < offenders[j].Path })

	var details []string
	for _, project := range offenders {
		configPath := filepath.Join(root, filepath.FromSlash(project.Path), wsproto.ConfigFilename)
		for _, finding := range diag.Errors(project.ConfigDiagnostics) {
			details = append(details, fmt.Sprintf("%s: %s: %s", configPath, finding.Field, finding.Message))
		}
	}
	return fmt.Errorf("invalid project configuration:\n  %s", strings.Join(details, "\n  "))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// delegatingExtensions names the extensions whose every task runs a build tool
// that orders its own targets: those whose manifest declares
// workspace.buildGraphEdges. A workspace-path extension is named by its
// project ID too, as a project may name it. It reads the extension manifests,
// which only a workspace holding a dependency cycle asks for; a discovery
// error delegates nothing, so the cycle fails as before.
func delegatingExtensions(root string, cfg *wsproto.Config, projectPaths []string) map[string]bool {
	discovered, err := extension.DiscoverExtensions(root, cfg, projectPaths)
	if err != nil {
		return nil
	}
	names := make(map[string]bool)
	for _, ext := range discovered {
		if ext == nil || ext.Workspace == nil || !ext.Workspace.BuildGraphEdges {
			continue
		}
		names[ext.Name] = true
		if ext.RelPath != "" {
			names[wsproto.ProjectIDFromPath(ext.RelPath)] = true
		}
	}
	return names
}

// rootNotAdopted is the warning of a workspace that asks for its root to be a
// project, or "" when it does not. The root holds the workspace config and is
// never a project: an include that names it is dropped, and a root
// putnami.json is read as the scope conventions of every project. Either is
// silent without this warning, and a root package an adoption expected to
// find is missing from every listing.
func rootNotAdopted(root string, cfg *wsproto.Config) string {
	var ignored []string
	if cfg != nil {
		for _, entry := range cfg.Includes {
			if wsproto.CleanWorkspacePath(entry) == "" {
				ignored = append(ignored, fmt.Sprintf("the include %q", entry))
				break
			}
		}
	}
	// The root putnami.json carries the name and type the root probe reads, as
	// the remedy of a root identity conflict asks: neither declares a project.
	if config := wsproto.LoadProjectConfig(root); config != nil {
		rootOnly := *config
		rootOnly.Name, rootOnly.Type = "", ""
		if hasProjectSpecificConfig(&rootOnly) {
			ignored = append(ignored, "the project the root "+wsproto.ConfigFilename+" declares")
		}
	}
	if len(ignored) == 0 {
		return ""
	}
	return fmt.Sprintf("the workspace root is not a project, so %s is not adopted: "+
		"move the package under a directory, such as apps/<name>, and list that path in the includes of %s, which putnami projects sync does",
		strings.Join(ignored, " and "), wsproto.WorkspaceConfigFilename)
}
