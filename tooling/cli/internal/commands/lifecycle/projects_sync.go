package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/jsonutil"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// ProjectsSync scans disk for projects and updates config files to match.
// When scopes are configured, new projects discovered under a scope directory are
// added to the scope's putnami.json (with relative paths), not the root config.
// The dryRun parameter is forwarded from the global --dry-run flag.
func ProjectsSync(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, dryRun bool, env LifecycleEnv) error {
	var prune, skipInstall bool
	for _, a := range args {
		switch a {
		case "--prune":
			prune = true
		case "--skip-install":
			skipInstall = true
		}
	}

	// Resolve the workspace adapters once: they widen the scan below, they own
	// the native-manifest writes further down, and they are the providers the
	// batched probe asks. Discovery failure is not fatal — `projects sync` is a
	// recovery command, and a workspace whose extensions cannot be resolved is
	// exactly the workspace that needs it to keep working.
	adapters := discoverWorkspaceAdapters(ctx, wsRoot, cfg)
	if adapters.discoveryErr != nil {
		iox.Fprintf(os.Stdout,
			"  warning: workspace adapters could not be resolved (%v); the scan runs with core's own marker only\n",
			adapters.discoveryErr)
	}

	// Scan disk for all project paths, widened by extension-declared markers.
	discovered, err := workspace.ScanProjectPathsWithProviders(wsRoot, adapters.scopes())
	if err != nil {
		return fmt.Errorf("scan projects: %w", err)
	}
	// An adopted monorepo tool's list bounds the scan: a manifest the tool
	// does not list, such as a test fixture, marks no project.
	discovered, unlisted, listErr := keepListedMembers(ctx, wsRoot, adapters, discovered)
	if listErr != nil {
		iox.Fprintf(os.Stdout,
			"  warning: %v; only directories with their own %s are members this run, and --prune is ignored\n",
			listErr, wsproto.ConfigFilename)
	}
	if len(unlisted) > 0 {
		shown := unlisted[:min(len(unlisted), 5)]
		more := ""
		if len(unlisted) > len(shown) {
			more = ", …"
		}
		iox.Fprintf(os.Stdout, "  %d director%s with a manifest the monorepo tool does not list: no project (%s%s)\n",
			len(unlisted), plural(len(unlisted), "y", "ies"), strings.Join(shown, ", "), more)
	}

	// Build set of all currently known projects (root + scopes)
	existing := allKnownProjects(wsRoot, cfg)
	discoveredSet := make(map[string]bool, len(discovered))
	for _, p := range discovered {
		discoveredSet[p] = true
	}

	// Compute diff
	var added, removed []string
	for _, p := range discovered {
		if !existing[p] {
			added = append(added, p)
		}
	}
	if prune && listErr != nil {
		prune = false
	}
	if prune {
		if reason := pruneRefusalReason(wsRoot, adapters); reason != "" {
			iox.Fprintf(os.Stdout, "  warning: --prune was ignored: %s\n", reason)
			prune = false
		}
	}
	if prune {
		for p := range existing {
			if discoveredSet[p] {
				continue
			}
			// The scan's silence about a directory it was told not to enter is
			// not evidence that the project is gone. Adapter excludes are
			// unioned across providers, so a member under `build`, `testdata` or
			// `vendor` is invisible to the scan while still being perfectly
			// present on disk — and deleting its membership because of that would
			// be the scan's blind spot doing the damage.
			if workspace.ExcludedByProviderScopes(adapters.scopes(), p) {
				continue
			}
			// The same holds for a member inside another repository: the scan
			// never enters a submodule or a nested clone.
			if workspace.InsideNestedRepository(wsRoot, p) {
				continue
			}
			removed = append(removed, p)
		}
		sort.Strings(removed)
	}

	// Sync project names from breadcrumb namePattern
	ws, err := workspace.Load(wsRoot)
	if err != nil {
		return fmt.Errorf("load workspace: %w", err)
	}

	// The divergence report needs an ADOPTED provider view to mean anything.
	// Without one, a project's source identity is core's own
	// directory-basename fallback rather than what its manifest declares, so
	// EVERY convention-named project reports a divergence that does not exist.
	// The report is not lost: the post-sync refresh below re-probes and prints
	// the set the provider answer actually shows.
	var nameChanges []string
	if ws.HasProbeView() {
		nameChanges = reportNameDivergences(ws)
	}

	if len(added) == 0 && len(removed) == 0 && len(nameChanges) == 0 {
		iox.Fprintln(os.Stdout, "  Putnami membership is in sync.")
	} else {
		printSyncDiff(added, removed, nameChanges)
	}

	if dryRun {
		iox.Fprintln(os.Stdout, "  (dry-run: no changes written)")
		refreshWorkspaceSnapshot(ctx, wsRoot, adapters, discovered, dryRun, nameChanges, env.Display.Verbose || env.Display.Debug)
		return nil
	}

	// Partition membership changes by scope. Everything from here to
	// runWorkspaceSyncTasks is core's half of the sync: Putnami membership and
	// scopes, `--prune`, and the canonical report. No native manifest is touched
	// by any of it.
	scopePaths := workspacemodel.ScopePaths(wsRoot, cfg)
	rootProjects := workspacemodel.RootProjectPaths(wsRoot, cfg)
	scopeAdded, rootAdded := partitionByScope(scopePaths, added)
	scopeRemoved, rootRemoved := partitionByScope(scopePaths, removed)

	// Update scope configs
	for _, scopePath := range scopePaths {
		scopeAdd := scopeAdded[scopePath]
		scopeRem := scopeRemoved[scopePath]
		if len(scopeAdd) == 0 && len(scopeRem) == 0 {
			continue
		}
		if err := updateScopeProjects(wsRoot, scopePath, scopeAdd, scopeRem); err != nil {
			return fmt.Errorf("update scope %s: %w", scopePath, err)
		}
		scopeCfgName := filepath.Base(wsproto.ResolveFile(filepath.Join(wsRoot, scopePath), wsproto.ConfigFilename))
		iox.Fprintf(os.Stdout, "  Updated %s/%s\n", scopePath, scopeCfgName)
	}

	// Update root config (only non-scope projects)
	removedSet := make(map[string]bool, len(rootRemoved))
	for _, p := range rootRemoved {
		removedSet[p] = true
	}
	var newRootProjects []string
	for _, p := range rootProjects {
		if !removedSet[p] {
			newRootProjects = append(newRootProjects, p)
		}
	}
	newRootProjects = append(newRootProjects, rootAdded...)
	sort.Strings(newRootProjects)

	if err := updateConfigMembership(wsRoot, scopePaths, newRootProjects); err != nil {
		return fmt.Errorf("update config: %w", err)
	}

	wsCfgName := filepath.Base(wsproto.ResolveFile(wsRoot, wsproto.WorkspaceConfigFilename))
	iox.Fprintf(os.Stdout, "\n  Updated %s\n", wsCfgName)

	// A new member that shares a name with another project takes a written
	// name, before any provider view exists.
	if err := nameCollidingMembers(wsRoot, added, adapters.boundTo(ctx)); err != nil {
		return err
	}

	// Hand every native-manifest mutation to its owning extension, before the
	// snapshot is taken: the snapshot records what the tree resolves to, and a
	// snapshot taken before the sync tasks ran would record the pre-sync names.
	//
	// They run UNCONDITIONALLY, even when core found nothing to change. Core no
	// longer knows what is out of sync inside a language manifest — that is the
	// whole point of slice C4b — so deciding "nothing to do" on a provider's
	// behalf would be guessing. It is also what keeps `projects sync` the repair
	// command for the failure it exists for: a go.mod that lost a workspace
	// replace changes no Putnami membership and no project name, so a
	// membership-gated sync would report "in sync" and repair nothing.
	//
	// A workspace that resolves no project after this sync is the exception
	// (noProjectToSync): one that never had a project, or whose declared
	// members resolve none, runs no sync task. One whose last project this run
	// pruned runs them: the engine tells each its selection is resolved and
	// empty, and each writes the empty membership.
	empty, prunedToEmpty, emptyErr := noProjectToSync(wsRoot, removed, adapters.syncExtensions())
	if !empty {
		if err := runWorkspaceSyncTasks(ctx, wsRoot, cfg, adapters, env, prunedToEmpty); err != nil {
			return err
		}
	}

	// The membership edits above changed what the workspace resolves to, so the
	// snapshot is refreshed from a re-read tree before the installers run.
	refreshWorkspaceSnapshot(ctx, wsRoot, adapters, discovered, dryRun, nameChanges, env.Display.Verbose || env.Display.Debug)

	// Run workspace installers
	if !skipInstall && (len(added) > 0 || len(removed) > 0) {
		iox.Fprintln(os.Stdout, "  Running workspace installers...")
		if err := DepsInstall(ctx, wsRoot, cfg, "", "", env); err != nil {
			return fmt.Errorf("workspace install: %w", err)
		}
	}

	return emptyErr
}

// noProjectToSync reports whether a workspace whose extensions declare a sync
// task resolves no project after the membership write and so runs no sync
// task, and what the sync then answers. A workspace that declares no member,
// the one a bare `putnami init` leaves, succeeds and names the command that
// adds its first project. One that still declares members no project resolves
// fails and names the prune that drops them. One whose last project this run
// pruned is not such a workspace: its sync tasks run over the resolved, empty
// selection and write the empty membership. Without a sync task there is no
// such manifest, and the sync goes on as before.
//
// prunedToEmpty reports that last case, where each sync task must run: one
// that does not leaves a manifest listing what is gone.
func noProjectToSync(wsRoot string, removed, syncExtensions []string) (empty, prunedToEmpty bool, err error) {
	if len(syncExtensions) == 0 {
		return false, false, nil
	}
	workspace.InvalidateLoadCache(wsRoot)
	ws, loadErr := workspace.Load(wsRoot)
	if loadErr != nil || len(ws.Projects) > 0 {
		return false, false, nil
	}
	declared := slices.Sorted(maps.Keys(allKnownProjects(wsRoot, wsproto.Load(wsRoot))))
	switch {
	case len(declared) > 0:
		return true, false, protocolcli.WithNext(fmt.Errorf(
			"the workspace declares %s, which resolve%s no project, so no language manifest was synced; run putnami projects sync --prune, or remove %s from the includes",
			strings.Join(declared, ", "), plural(len(declared), "s", ""), plural(len(declared), "it", "them")), "putnami projects sync --prune")
	case len(removed) > 0:
		return false, true, nil
	default:
		iox.Fprintln(os.Stdout, "  No project yet, so no language manifest to sync.")
		iox.Fprintln(os.Stdout, "  Next: putnami projects create <name> --template <template>; putnami init --help names the templates of each language")
		return true, false, nil
	}
}

// keepListedMembers bounds the scanned directories by the member list of the
// monorepo tool the workspace adopted with putnami init --from: the tool's
// probe answers exactly the members its own configuration lists (rush.json,
// the moon projects, the Nx graph, the package-manager workspaces, the Bazel
// packages outside REPO.bazel ignore_directories, the Pants BUILD files). A
// scanned directory with its own putnami.json stays a member; any other one
// is kept only when an adopted tool's probe answers it. A workspace that
// adopted no tool keeps every scanned directory.
//
// It returns the kept directories and the ones it left out, sorted. When a
// tool's probe fails, only the putnami.json directories are kept and the
// error says why: adding the tool's unlisted directories would be the defect
// this rule exists for.
func keepListedMembers(ctx context.Context, wsRoot string, adapters workspaceAdapters, scanned []string) (kept, unlisted []string, err error) {
	var tools []workspace.ProviderBinding
	for _, binding := range adapters.boundTo(ctx) {
		if isMonorepoToolExtension(binding.Scope.Extension) {
			tools = append(tools, binding)
		}
	}
	if len(tools) == 0 {
		return scanned, nil, nil
	}
	candidates := []string{wsproto.ProbeRootPath}
	for _, dir := range scanned {
		if normalized, ok := wsproto.NormalizeProbePath(dir); ok {
			candidates = append(candidates, normalized)
		}
	}
	sort.Strings(candidates)
	listed := make(map[string]bool, len(scanned))
	for _, tool := range tools {
		outcome, probeErr := workspace.RunProbe([]workspace.ProbeProvider{tool.Provider}, wsproto.ProbeRequest{
			Reason: wsproto.ProbeReasonRefresh,
			Paths:  slices.Compact(candidates),
		}, nil)
		if probeErr != nil {
			err = fmt.Errorf("%s could not list its members: %w", tool.Scope.Extension, probeErr)
			break
		}
		for _, result := range outcome.Results {
			for _, project := range result.Projects {
				listed[project.Path] = true
			}
		}
	}
	for _, dir := range scanned {
		normalized, _ := wsproto.NormalizeProbePath(dir)
		switch {
		case workspace.MarkedByConfig(wsRoot, dir):
			kept = append(kept, dir)
		case err == nil && listed[normalized]:
			kept = append(kept, dir)
		case err == nil:
			unlisted = append(unlisted, dir)
		}
	}
	return kept, unlisted, err
}

// isMonorepoToolExtension reports whether name is the extension of a tool
// putnami init --from adopts.
func isMonorepoToolExtension(name string) bool {
	for _, source := range initSources {
		if source.starter.packageName == name {
			return true
		}
	}
	return false
}

// nameCollidingMembers writes a name for each new member that resolves to the
// name of another project with no provider view, as on a fresh clone, which has
// no recorded view to tell them apart. The name is the one the member's provider
// reports, so the member keeps the identity it has with a view. The member takes
// its path when no provider reports a name or when the reported name collides
// too. A member that states its own name keeps it.
func nameCollidingMembers(wsRoot string, added []string, providers []workspace.ProviderBinding) error {
	defer workspace.InvalidateLoadCache(wsRoot)
	members := addedMembersIn(duplicateNamesWithoutView(wsRoot), added)
	if len(members) == 0 {
		return nil
	}
	sourceNames := memberSourceNames(providers, members)
	var named []string
	for _, member := range members {
		name := sourceNames[member]
		if name == "" {
			name = member
		}
		written, err := nameMember(wsRoot, member, name, false)
		if err != nil {
			return err
		}
		if written {
			named = append(named, member)
		}
	}
	for {
		colliding := addedMembersIn(duplicateNamesWithoutView(wsRoot), named)
		if len(colliding) == 0 {
			return nil
		}
		for _, member := range colliding {
			if _, err := nameMember(wsRoot, member, member, true); err != nil {
				return err
			}
		}
		named = slices.DeleteFunc(named, func(member string) bool { return slices.Contains(colliding, member) })
	}
}

// duplicateNamesWithoutView returns the project paths of each name that two
// projects resolve to when no provider view is recorded.
func duplicateNamesWithoutView(wsRoot string) map[string][]string {
	workspace.InvalidateLoadCache(wsRoot)
	ws, err := workspace.Load(wsRoot)
	if err == nil {
		ws.AdoptProbeViewUnvalidated(nil)
		err = workspacemodel.CheckDuplicateNames(ws.Projects)
	}
	var duplicates *workspacemodel.DuplicateNamesError
	if !errors.As(err, &duplicates) {
		return nil
	}
	return duplicates.Names
}

// addedMembersIn returns, sorted, the paths of names that are listed in added.
func addedMembersIn(names map[string][]string, added []string) []string {
	var members []string
	for _, paths := range names {
		for _, p := range paths {
			if slices.Contains(added, p) {
				members = append(members, p)
			}
		}
	}
	sort.Strings(members)
	return members
}

// memberSourceNames asks the providers for the name each member declares, keyed
// by member path. A failed probe reports no name: the members then take their
// paths, which keeps the workspace loadable, and the warning names the file that
// sets another name.
func memberSourceNames(providers []workspace.ProviderBinding, members []string) map[string]string {
	if len(providers) == 0 {
		return nil
	}
	asked := make([]workspace.ProbeProvider, 0, len(providers))
	for _, binding := range providers {
		asked = append(asked, binding.Provider)
	}
	outcome, err := workspace.RunProbe(asked, wsproto.ProbeRequest{
		Reason: wsproto.ProbeReasonRefresh,
		Paths:  members,
	}, nil)
	if err != nil {
		iox.Fprintf(os.Stdout, "  warning: the probe for the names of the new members failed, so they are named by path; set \"name\" in their putnami.json to change it: %v\n", err)
		return nil
	}
	names := make(map[string]string, len(members))
	for _, member := range members {
		names[member] = outcome.Merged[member].SourceName
	}
	return names
}

// nameMember writes name as the member's name in its putnami.json and reports
// whether it wrote it. Unless replace is set, a file that states a name stays
// unchanged.
func nameMember(wsRoot, member, name string, replace bool) (bool, error) {
	file := filepath.Join(wsRoot, filepath.FromSlash(member), wsproto.ConfigFilename)
	doc := map[string]any{}
	data, err := os.ReadFile(file) //nolint:gosec // a project file under the workspace root
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read %s: %w", file, err)
	}
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil {
			return false, fmt.Errorf("read %s: %w", file, err)
		}
	}
	if stated, _ := doc["name"].(string); stated != "" && !replace {
		return false, nil
	}
	doc["name"] = name
	out, err := wsproto.RenderConfigFileAt(file, doc, data)
	if err != nil {
		return false, fmt.Errorf("write %s: %w", file, err)
	}
	if bytes.Equal(out, data) {
		return false, nil
	}
	if err := os.WriteFile(file, out, 0o644); err != nil { //nolint:gosec // a tracked project file
		return false, fmt.Errorf("write %s: %w", file, err)
	}
	return true, nil
}

// reportNameDivergences renders the projects whose source identity disagrees
// with their resolved name.
//
// Core no longer WRITES any of those manifests: each provider's own
// `workspace-sync` task does, with its own formatting rules (and the
// three-way package.json/go.mod/pyproject.toml writer deleted in an earlier cleanup). What core
// keeps is the canonical REPORT, because it is the only side that knows what the
// resolved name is — explicit putnami.json identity, scope namePattern and
// directory fallback all applied.
func reportNameDivergences(ws *workspacemodel.Workspace) []string {
	var changes []string
	for _, p := range ws.Projects {
		if p.SourceName == "" || p.SourceName == p.Name {
			continue
		}
		changes = append(changes, fmt.Sprintf("  ~ %s: %s → %s", p.Path, p.SourceName, p.Name))
	}
	sort.Strings(changes)
	return changes
}

// workspaceAdapter is ONE resolved extension together with the provider binding
// it declared.
//
// The pairing is a struct, not two parallel slices, so a binding can never
// describe a different extension than the one at the same index.
type workspaceAdapter struct {
	ext     *extensionmodel.ExtensionDescription
	binding workspace.ProviderBinding
}

// workspaceAdapters is the resolved set of extensions that participate in
// project discovery, in extension-name order.
type workspaceAdapters struct {
	adapters []workspaceAdapter
	// skipped names the extensions discovery FOUND but could not load: a
	// manifest that failed to parse, an artifact that is not materialized, a
	// contract newer than this CLI. A skip is the fact "this run could not
	// resolve it", which is precisely what discoveryErr was meant to carry and
	// never could — DiscoverExtensionsDetailed has one return and it never
	// errors, so an unresolvable extension reference lands in
	// DiscoveryResult.Skipped instead.
	skipped []string
	// discoveryErr records why this set may be INCOMPLETE. An empty set is two
	// different facts — "this workspace has no adapters" and "this run could not
	// resolve them" — and `--prune` acts destructively on the difference, so the
	// cause is carried rather than swallowed.
	discoveryErr error
}

// bindings is the provider set the probe and the snapshot refresh are driven
// from, in the same extension-name order the adapters are held in.
func (a workspaceAdapters) bindings() []workspace.ProviderBinding {
	bindings := make([]workspace.ProviderBinding, 0, len(a.adapters))
	for _, adapter := range a.adapters {
		bindings = append(bindings, adapter.binding)
	}
	return bindings
}

// boundTo returns the bindings with their providers tied to ctx, so a canceled
// command stops the providers it started.
func (a workspaceAdapters) boundTo(ctx context.Context) []workspace.ProviderBinding {
	bindings := a.bindings()
	for i := range bindings {
		if provider, ok := bindings[i].Provider.(*workspace.ExecProbeProvider); ok {
			provider.Context = ctx
		}
	}
	return bindings
}

// pruneRefusalReason answers whether `--prune` may act on this scan, and names
// the reason when it may not.
//
// `--prune` deletes Putnami membership for every declared project the scan did
// NOT return. The scan only returns what core's own marker (putnami.json) and
// the resolved adapters' markers claim — so with no adapters resolved, a
// workspace whose members are package.json/go.mod/pyproject.toml directories
// reports EVERY one of them as removed, and one failed extension resolution
// silently empties the workspace config. The recorded index is the evidence
// that adapters are expected: it names the providers that answered last time.
//
// This is a refusal to prune, not a refusal to sync. `projects sync` is the
// command a broken workspace is repaired with, so the additive half — the scan,
// the adapters' own sync tasks, the index rebuild — must still run.
//
// Four arms, ordered most-specific-first. The recorded-index arm alone cannot
// cover a fresh clone: `.putnami/` is gitignored, so the index is absent and the
// recorded-vs-resolved comparison is vacuously satisfied. The two other arms are
// the direct evidence for that state: discovery skipped an extension it found,
// or no adapter resolved at all.
func pruneRefusalReason(wsRoot string, adapters workspaceAdapters) string {
	if adapters.discoveryErr != nil {
		return fmt.Sprintf("the workspace adapters could not be resolved (%v), so the scan cannot see "+
			"any project that has no putnami.json; re-run once extensions resolve", adapters.discoveryErr)
	}

	// A skipped extension is one discovery FOUND and could not load. Whether it
	// declares an adapter is unknowable — its manifest is exactly what failed to
	// parse — so it is treated as if it did: the cheap wrong answer here is a
	// prune that did not happen, and the expensive one is membership deleted
	// because a marker went unrecognized for one run.
	if len(adapters.skipped) > 0 {
		skipped := append([]string(nil), adapters.skipped...)
		sort.Strings(skipped)
		return fmt.Sprintf("%d extension(s) were skipped during discovery (%s), so an adapter they declare "+
			"could not widen the scan and every project only its markers can find would look deleted; "+
			"re-run once those extensions load", len(skipped), strings.Join(skipped, ", "))
	}

	// The recorded index names the providers that answered last time, so when it
	// disagrees with what resolved now it is the most precise thing this function
	// can say. It is checked before the zero-adapter arm for that reason: both
	// describe "an adapter is missing", and this one can name it.
	recorded := recordedProviderExtensions(wsRoot)
	resolved := make(map[string]bool, len(adapters.adapters))
	for _, adapter := range adapters.adapters {
		resolved[adapter.binding.Scope.Extension] = true
	}
	var missing []string
	for _, extensionName := range recorded {
		if !resolved[extensionName] {
			missing = append(missing, extensionName)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Sprintf("%d of the %d provider(s) recorded in %s did not resolve for this run (%s), "+
			"so every project only they can discover would look deleted",
			len(missing), len(recorded), workspace.WorkspaceIndexFilename, strings.Join(missing, ", "))
	}

	// Zero adapters resolved and nothing recorded to compare against. The scan
	// then recognizes core's own putnami.json and nothing else, so EVERY member
	// that is a package.json / go.mod / pyproject.toml directory is reported as
	// removed, and a fresh clone has no index to notice it with.
	if len(adapters.adapters) == 0 {
		return fmt.Sprintf("no workspace adapter resolved for this run, so the scan recognizes only %s and "+
			"every member discovered through an extension-declared marker would look deleted; "+
			"run `putnami install` first, then re-run with --prune", wsproto.ConfigFilename)
	}
	return ""
}

// recordedProviderExtensions names the providers the persisted index records an
// answer for. An unreadable or absent index yields nothing, which is the
// permissive answer: a workspace that has never been probed has no expectation
// to violate.
func recordedProviderExtensions(wsRoot string) []string {
	snapshot, err := workspace.LoadSnapshot(wsRoot)
	if err != nil || snapshot == nil {
		return nil
	}
	names := make([]string, 0, len(snapshot.Providers))
	for _, provider := range snapshot.Providers {
		names = append(names, provider.Extension)
	}
	return names
}

// discoverWorkspaceAdapters resolves every extension that declares a workspace
// adapter, binding each to a lazily-prepared runtime probe provider.
//
// Lazy is the operative word: the provider's runtime is prepared inside its
// first Probe call, so an adapter that is never asked never compiles. Discovery
// failure yields an EMPTY set rather than an error — `projects sync` is one of
// the recovery commands, and refusing to run it because an extension could not
// be resolved would make a broken workspace unrepairable.
//
// The failure is RECORDED though, on discoveryErr. An empty set for the wrong
// reason is what made `--prune` delete marker-discovered membership silently:
// the caller has to be able to tell "this workspace has no adapters"
// from "this run could not resolve them".
func discoverWorkspaceAdapters(ctx context.Context, wsRoot string, cfg *wsproto.Config) workspaceAdapters {
	var adapters workspaceAdapters

	var projectPaths []string
	if ws, err := workspace.Load(wsRoot); err == nil {
		projectPaths = make([]string, 0, len(ws.Projects))
		for _, project := range ws.Projects {
			projectPaths = append(projectPaths, project.Path)
		}
	}
	discovered, err := extension.DiscoverExtensionsDetailed(wsRoot, cfg, projectPaths)
	if err != nil {
		adapters.discoveryErr = err
		return adapters
	}
	if discovered == nil {
		adapters.discoveryErr = errors.New("extension discovery returned no result")
		return adapters
	}
	for _, skip := range discovered.Skipped {
		name := skip.Name
		if name == "" {
			name = skip.Ref
		}
		if name == "" {
			name = skip.Path
		}
		adapters.skipped = append(adapters.skipped, name)
	}
	for _, ext := range discovered.Extensions {
		if ext == nil || ext.Workspace == nil {
			continue
		}
		scope, ok := workspace.NewProviderScope(ext.Name, ext.Workspace)
		if !ok {
			continue
		}
		adapters.adapters = append(adapters.adapters, workspaceAdapter{
			ext: ext,
			binding: workspace.ProviderBinding{
				Scope: scope,
				Provider: &workspace.ExecProbeProvider{
					Extension:         ext.Name,
					Dir:               wsRoot,
					Resolve:           syncRuntimeResolver(ctx, wsRoot, ext),
					PreparedBeforeRun: !extension.StartsRepositoryCode(wsRoot, ext),
				},
			},
		})
	}
	// Sorted ONCE, over the pairs. Sorting a binding slice while its extension
	// slice kept discovery order is what silently unpaired the two.
	sort.SliceStable(adapters.adapters, func(i, j int) bool {
		return adapters.adapters[i].binding.Scope.Extension < adapters.adapters[j].binding.Scope.Extension
	})
	return adapters
}

// syncRuntimeResolver prepares one extension's runtime on first use.
//
// The command's context travels into the preparation: a local extension's
// runtime is COMPILED here, and a canceled `projects sync` that left a compile
// running would keep the toolchain busy after the user has already been given
// their prompt back.
func syncRuntimeResolver(ctx context.Context, wsRoot string, ext *extensionmodel.ExtensionDescription) func() (string, error) {
	return func() (string, error) {
		if ext.RuntimeExecutable != "" {
			return ext.RuntimeExecutable, nil
		}
		// Runtime preparation reads only the root.
		if err := scheduler.SynchronizeExtensionRuntimes(ctx, &workspacemodel.Workspace{Root: wsRoot},
			[]*extensionmodel.ExtensionDescription{ext}, nil); err != nil {
			return "", err
		}
		return ext.RuntimeExecutable, nil
	}
}

func (a workspaceAdapters) scopes() []workspace.ProviderScope {
	scopes := make([]workspace.ProviderScope, 0, len(a.adapters))
	for _, adapter := range a.adapters {
		scopes = append(scopes, adapter.binding.Scope)
	}
	return scopes
}

// syncCommands names the extension COMMANDS that run the declared sync tasks.
//
// The adapter names a TASK; the workspace-lifecycle runner selects a COMMAND.
// The two are matched by finding the single-step command whose step runs that
// task, so an extension is free to name them differently and core never assumes
// they are the same string.
//
// The task and the job table therefore have to come from the SAME extension —
// which is why the adapters are held as pairs. Reading them out of two slices
// sorted differently looked up one extension's task in another's jobs and
// returned nothing at all (see workspaceAdapter).
func (a workspaceAdapters) syncCommands() []string {
	var commands []string
	seen := make(map[string]bool)
	for _, adapter := range a.adapters {
		task := adapter.binding.Scope.SyncTask
		if task == "" || adapter.ext == nil {
			continue
		}
		for name, job := range adapter.ext.Jobs {
			if len(job.PipelineSteps) != 1 || job.PipelineSteps[0].Task != task || seen[name] {
				continue
			}
			seen[name] = true
			commands = append(commands, name)
		}
	}
	sort.Strings(commands)
	return commands
}

// syncExtensions returns the names of the extensions whose adapter runs a
// sync command, sorted: the owners of the manifests a sync writes.
func (a workspaceAdapters) syncExtensions() []string {
	var names []string
	for _, adapter := range a.adapters {
		if adapter.ext == nil || adapter.binding.Scope.SyncTask == "" || slices.Contains(names, adapter.ext.Name) {
			continue
		}
		for _, job := range adapter.ext.Jobs {
			if len(job.PipelineSteps) == 1 && job.PipelineSteps[0].Task == adapter.binding.Scope.SyncTask {
				names = append(names, adapter.ext.Name)
				break
			}
		}
	}
	sort.Strings(names)
	return names
}

// runWorkspaceSyncTasks hands the native-manifest mutations to their owning
// extensions.
//
// Each declared sync command runs as a workspace-level lifecycle job, the same
// way `workspace-install` does: one job per providing extension, uncached, over
// the whole project selection. A missing or unmatched command is a no-op rather
// than a failure, because an extension may declare an adapter without a
// syncTask; a FAILING sync task is fatal, because it means a manifest core no
// longer writes did not get written by anyone.
func runWorkspaceSyncTasks(
	ctx context.Context,
	wsRoot string,
	cfg *wsproto.Config,
	adapters workspaceAdapters,
	env LifecycleEnv,
	required bool,
) error {
	commands := adapters.syncCommands()
	if len(commands) == 0 {
		return nil
	}
	// The membership edits above are on disk but the memoized workspace still
	// describes the pre-sync tree; the sync tasks receive the resolved project
	// selection, so it must be the post-sync one.
	workspace.InvalidateLoadCache(wsRoot)

	for _, command := range commands {
		result, err := runWorkspaceJob(ctx, env, WorkspaceJobRequest{
			WorkspaceRoot: wsRoot,
			Config:        cfg,
			Job:           command,
			Out:           env.out(),
		})
		if err != nil {
			return fmt.Errorf("workspace sync (%s): %w", command, err)
		}
		switch result.Outcome {
		case WorkspaceJobFailed:
			return fmt.Errorf("workspace sync (%s) failed", command)
		case WorkspaceJobMissing, WorkspaceJobNoMatches:
			// After the last project was pruned, a sync task that did not run
			// left its manifest listing what is gone, such as an extension
			// release that does not read the resolved empty selection.
			if required {
				return fmt.Errorf("this sync pruned the last project, but no extension ran %s, so a language manifest may still list it; upgrade the language extensions with putnami upgrade, then run putnami projects sync again", command)
			}
			iox.Fprintf(os.Stdout, "  note: no extension ran %s\n", command)
		}
	}
	return nil
}

// refreshWorkspaceSnapshot rebuilds `.putnami/workspace-index.json` for the
// post-sync tree.
//
// `projects sync` is the FULL scan, so it is the command that rebuilds the
// digest-authoritative index from scratch: it re-probes every provider over the
// directories the marker scan found, including directories that were not
// members before this run. Ordinary loads only re-hash the recorded metadata
// inputs and re-probe what moved.
//
// The workspace is re-loaded from disk first because the sync just rewrote
// membership, and the memoized *Workspace still describes the pre-sync tree —
// recording that would persist a snapshot of a workspace that no longer exists.
//
// Under `--dry-run` the snapshot is built in memory and the write is refused by
// the write policy, not by this caller remembering to skip it. Every failure —
// including a probe failure — warns and continues: `projects sync` is the
// command that REPAIRS a broken workspace, so it must never be the command a
// broken extension takes down.
// Every warning the synchronization produced is printed, and its information
// with verbose alone. The outcome
// carries the reason a run kept a stale index or refused a recorded view, so
// this prints it.
//
// `reported` is the divergence set the load-time report already printed. When
// the load had no provider view, that set is empty on purpose and the real one
// is printed here — this is where the provider's answer finally exists.
func refreshWorkspaceSnapshot(
	ctx context.Context,
	wsRoot string,
	adapters workspaceAdapters,
	candidates []string,
	dryRun bool,
	reported []string,
	verbose bool,
) {
	workspace.InvalidateLoadCache(wsRoot)
	ws, err := workspace.Load(wsRoot)
	if err != nil {
		iox.Fprintf(os.Stdout, "  warning: could not reload the workspace for the snapshot: %v\n", err)
		return
	}
	bindings := adapters.boundTo(ctx)
	outcome, err := workspace.Synchronize(workspace.SyncRequest{
		Context: ctx,
		OnLockWait: func(message string) {
			iox.Fprintf(os.Stderr, "putnami: %s\n", message)
		},
		Workspace:      ws,
		Providers:      bindings,
		Reason:         wsproto.ProbeReasonRefresh,
		Policy:         workspace.SnapshotWritePolicy{DryRun: dryRun},
		Full:           true,
		CandidatePaths: probeCandidatePaths(ws, candidates),
	})
	if err != nil {
		failure := &wsproto.ProbeFailure{}
		if errors.As(err, &failure) && workspace.RefusesAUsableGraph(failure) {
			// The refusal is a verdict on a complete answer; the user fixes it
			// finding by finding.
			iox.Fprintf(os.Stdout, "  warning: %s: %s\n", failure.Kind, failure.Message)
			for _, d := range failure.Diagnostics {
				iox.Fprintf(os.Stdout, "  %s\n", d.String())
			}
			printRefreshedNameDivergences(ws, reported, false)
			return
		}
		iox.Fprintf(os.Stdout, "  warning: workspace probe failed; the index was not rebuilt: %v\n", err)
		printRefreshedNameDivergences(ws, reported, false)
		return
	}
	for _, d := range outcome.Diagnostics {
		if d.Severity == diag.Error {
			continue // an error-severity finding only travels with a failure, handled above
		}
		if d.Severity == diag.Info {
			// Information names nothing to change: only --verbose prints it.
			if verbose {
				iox.Fprintf(os.Stdout, "  %s\n", d.String())
			}
			continue
		}
		iox.Fprintf(os.Stdout, "  warning: %s\n", d.String())
	}
	ws.AdoptProbeView(outcome.Merged)
	printRefreshedNameDivergences(ws, reported, ws.HasProbeView())
}

// printRefreshedNameDivergences prints the divergence report the load-time one
// could not produce, and stays quiet when it already said the same thing.
//
// Two runs arrive here with different knowledge. One adopted a recorded provider
// view at load time and has already reported what that view showed; it only
// speaks up when the fresh answer disagrees. The other had no view — a workspace
// with no index, or one whose index was rejected — so its load-time report was
// suppressed on purpose, because before any manifest has been read every
// convention-named project looks unaligned. When no provider answered at all the
// lines are still printed, and labeled for what they are: core's own fallback
// identity, not a manifest's.
func printRefreshedNameDivergences(ws *workspacemodel.Workspace, reported []string, verified bool) {
	fresh := reportNameDivergences(ws)
	if len(fresh) == 0 || slices.Equal(fresh, reported) {
		return
	}
	if verified {
		iox.Fprintln(os.Stdout, "\n  Names to align:")
	} else {
		iox.Fprintln(os.Stdout,
			"\n  Names to align (unverified: no provider answered, so the source identity is core's own fallback):")
	}
	for _, line := range fresh {
		iox.Fprintln(os.Stdout, line)
	}
}

// probeCandidatePaths is the directory set providers are asked about: every
// directory the marker scan found, plus every resolved project and the
// workspace root. The union matters — a scan-only directory is how a brand-new
// project becomes visible, and a member with no marker is how core learns a
// provider does NOT claim it.
func probeCandidatePaths(ws *workspacemodel.Workspace, scanned []string) []string {
	paths := make([]string, 0, len(scanned)+len(ws.Projects)+1)
	paths = append(paths, wsproto.ProbeRootPath)
	for _, scan := range scanned {
		if normalized, ok := wsproto.NormalizeProbePath(scan); ok {
			paths = append(paths, normalized)
		}
	}
	for _, project := range ws.Projects {
		if normalized, ok := wsproto.NormalizeProbePath(project.Path); ok {
			paths = append(paths, normalized)
		}
	}
	sort.Strings(paths)

	deduped := paths[:0]
	previous := ""
	for i, value := range paths {
		if i > 0 && value == previous {
			continue
		}
		previous = value
		deduped = append(deduped, value)
	}
	return deduped
}

// printSyncDiff prints the sync change report: discovered/pruned projects and
// the names to align, followed by a one-line summary.
func printSyncDiff(added, removed, nameChanges []string) {
	iox.Fprintln(os.Stdout)
	for _, p := range added {
		iox.Fprintf(os.Stdout, "  + %s\n", p)
	}
	for _, p := range removed {
		iox.Fprintf(os.Stdout, "  - %s\n", p)
	}
	for _, c := range nameChanges {
		iox.Fprintln(os.Stdout, c)
	}
	// "to align", not "aligned": each provider's own sync task writes those
	// manifests, so the count is a report of work the core does not do.
	summary := fmt.Sprintf("\n  %d added, %d removed, %d names to align", len(added), len(removed), len(nameChanges))
	iox.Fprintln(os.Stdout, summary)
}

// allKnownProjects returns a set of all project paths currently declared
// (in root config and all scope configs).
func allKnownProjects(wsRoot string, cfg *wsproto.Config) map[string]bool {
	known := make(map[string]bool)
	for _, p := range workspacemodel.RootProjectPaths(wsRoot, cfg) {
		known[p] = true
	}
	for _, scopePath := range workspacemodel.ScopePaths(wsRoot, cfg) {
		sc := wsproto.ReadScopeConfig(filepath.Join(wsRoot, scopePath))
		if sc == nil {
			continue
		}
		for _, relProj := range sc.IncludePaths() {
			known[filepath.Join(scopePath, relProj)] = true
		}
	}
	return known
}

// partitionByScope splits project paths into per-scope buckets and a root bucket.
// A project belongs to a scope if its path starts with the scope path prefix.
// The longest matching scope wins (most specific).
func partitionByScope(scopes []string, paths []string) (map[string][]string, []string) {
	// Sort scopes by length descending so longest match wins
	sorted := make([]string, len(scopes))
	copy(sorted, scopes)
	sort.Slice(sorted, func(i, j int) bool {
		return len(sorted[i]) > len(sorted[j])
	})

	scopeMap := make(map[string][]string)
	var root []string

	for _, p := range paths {
		matched := false
		for _, scopePath := range sorted {
			if relPath, ok := strings.CutPrefix(p, scopePath+"/"); ok {
				scopeMap[scopePath] = append(scopeMap[scopePath], relPath)
				matched = true
				break
			}
		}
		if !matched {
			root = append(root, p)
		}
	}

	return scopeMap, root
}

// updateScopeProjects adds/removes projects from a scope's config file.
// Project paths are relative to the scope directory.
func updateScopeProjects(wsRoot, scopePath string, added, removed []string) error {
	cfgPath := wsproto.ResolveFile(filepath.Join(wsRoot, scopePath), wsproto.ConfigFilename)
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	var raw map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return err
	}

	var projects []string
	if rawProjects, ok := raw["includes"]; ok {
		if arr, ok := rawProjects.([]any); ok {
			for _, v := range arr {
				if s, ok := v.(string); ok {
					projects = append(projects, s)
				}
			}
		}
	}

	// Remove
	removedSet := make(map[string]bool, len(removed))
	for _, p := range removed {
		removedSet[p] = true
	}
	var filtered []string
	for _, p := range projects {
		if !removedSet[p] {
			filtered = append(filtered, p)
		}
	}

	// Add
	filtered = append(filtered, added...)
	sort.Strings(filtered)

	raw["includes"] = filtered
	out, err := wsproto.RenderConfigFile(raw, data)
	if err != nil {
		return err
	}
	if bytes.Equal(out, data) {
		return nil
	}
	return os.WriteFile(cfgPath, out, 0o644)
}

func updateConfigMembership(wsRoot string, scopes, projects []string) error {
	cfgPath := wsproto.ResolveFile(wsRoot, wsproto.WorkspaceConfigFilename)
	raw, err := jsonutil.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(scopes)+len(projects))
	includes := make([]string, 0, len(scopes)+len(projects))
	for _, path := range append(scopes, projects...) {
		if seen[path] {
			continue
		}
		seen[path] = true
		includes = append(includes, path)
	}
	sort.Strings(includes)
	raw.Set("includes", includes)
	return jsonutil.WriteFile(cfgPath, raw)
}
