package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"go.putnami.dev/go/extension/internal/toolchain"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/procstat"
)

// The Go workspace-sync task.
//
// One mutation moves here from CLI core, and it is the one core could only
// perform by knowing what a Go module is: the WORKSPACE-REPLACE CLOSURE. Every
// go.work member's go.mod must carry its own relative `replace` for every
// workspace module its IMPORT GRAPH reaches, because `go mod tidy` runs in
// module mode where go.work replaces do not apply and the placeholder versions
// (v0.0.0/v0.0.1) exist only in this repository, never on a proxy. A missing
// replace rots in silently as modules gain cross-module dependencies and
// surfaces later as an offline-tidy 404. A replace of a module the import graph
// does not reach is one no module-mode build reads, and an edge the workspace
// probe still reports, so sync writes none and removes the ones it wrote
// (workspace_sync_reach.go).
//
// THIS TASK ALONE OWNS THE CLOSURE: the CLI writes no go.mod.
//
// This task runs on a PREPARED runtime, and in a workspace that builds its
// extensions from source, preparation compiles this module with `GOWORK=off`,
// the mode go.work replaces do not apply in. A replace THIS module's go.mod
// misses does not stop that runtime when a directory of the replace closure
// provides the module: bin/prepare builds from a copy of go.mod that it
// completes from that closure, the source the runtime digest covers, so the
// runtime that repairs the file can be built before the repair. A replace that
// no directory of the closure provides still has to be in go.mod.
//
// What this task deliberately does NOT do is align the `module` line to the
// resolved project name. That is the one place the TypeScript pilot's shape
// does not transfer: a package.json `name` IS the project's source identity, so
// aligning it is correct, but a Go module path is a BUILD-ADDRESSABLE import
// prefix that every importing file spells out. `@putnami/go` is a project name;
// `go.putnami.dev/go/extension` is its module path, and writing the first over
// the second would break every import in the repository. Core never made that
// write either — its guard is `SourceName != Name`, and a Go project's
// SourceName is whatever named it (putnami.json, else the module path), so the
// two can never diverge for a module. Declaring `go.mod` as this adapter's
// marker hands core's writer over; the honest handover is to state, here, that
// the field has no aligner and why.
//
// Idempotence is a requirement, not a nicety: `projects sync` runs on every
// membership change and the tree must converge. A run that changes nothing
// writes nothing, so a no-op sync leaves file mtimes — and therefore every
// downstream cache key that observes them — untouched.

// workspaceSyncChange is one recorded mutation, in the form the caller reports.
type workspaceSyncChange struct {
	// Path is the repo-relative file that changed.
	Path string `json:"path"`
	// Field names what changed in it.
	Field string `json:"field"`
	// Added holds the module paths of appended replace directives, sorted.
	Added []string `json:"added,omitempty"`
	// Removed holds the module paths of removed replace directives, sorted.
	Removed []string `json:"removed,omitempty"`
}

// runWorkspaceSync is the `workspace-sync` job entry point.
func runWorkspaceSync(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	dryRun := ctx.Params.Bool("dryRun", false)

	// FAIL CLOSED on an empty selection. The task declares
	// `activation: workspace-once` precisely so the RESOLVED project selection
	// reaches it; if it did not, that is a wiring bug. Running anyway would
	// mutate go.mod files while reporting on a membership nobody supplied, and
	// the go.work coverage check below — the one that tells a new Go project it
	// is invisible to module-mode tidy — would silently pass by checking
	// nothing. Stopping loudly, having written nothing, is the only safe answer.
	//
	// A RESOLVED empty selection is not that: core says the workspace holds no
	// project, such as after `projects sync --prune` removed the last one, and
	// the task writes that empty membership into go.work.
	if len(ctx.SelectedProjects) == 0 && !resolvedEmptySelection(ctx) {
		return "FAILED", nil, errors.New(
			"workspace-sync received no resolved project selection; refusing to rewrite go.mod workspace " +
				"replaces from an unknown membership (the task must run with activation: workspace-once)")
	}

	// go.work uses the selected Go projects first, so the replace closure
	// below reads the membership this sync settles. Only a selection of the
	// whole workspace drops a use.
	useChange, err := syncGoWorkUses(ctx.WorkspaceRoot, ctx.SelectedProjects, wholeWorkspaceSelection(ctx), dryRun)
	if err != nil {
		return "FAILED", nil, err
	}
	if useChange != nil {
		if len(useChange.Added) > 0 {
			emit.Log("info", fmt.Sprintf("go.work: +%d use (%s)", len(useChange.Added), strings.Join(useChange.Added, ", ")))
		}
		if len(useChange.Removed) > 0 {
			emit.Log("info", fmt.Sprintf("go.work: -%d use (%s)", len(useChange.Removed), strings.Join(useChange.Removed, ", ")))
		}
	}

	changes, err := syncGoWorkspace(ctx.WorkspaceRoot, dryRun)
	if err != nil {
		return "FAILED", nil, err
	}
	for _, change := range changes {
		if len(change.Added) > 0 {
			emit.Log("info", fmt.Sprintf("%s: +%d workspace replaces (%s)",
				change.Path, len(change.Added), strings.Join(change.Added, ", ")))
		}
		if len(change.Removed) > 0 {
			emit.Log("info", fmt.Sprintf("%s: -%d workspace replaces no import reaches (%s)",
				change.Path, len(change.Removed), strings.Join(change.Removed, ", ")))
		}
	}
	for _, orphan := range unmanagedGoProjects(ctx.WorkspaceRoot, ctx.SelectedProjects) {
		emit.Diagnostic("warning", fmt.Sprintf(
			"%s/go.mod is not a go.work member; module-mode `go mod tidy` cannot resolve its workspace "+
				"dependencies — run `putnami deps install` to re-sync go.work", orphan), orphan+"/go.mod", 0)
	}

	// Settle the require lines and go.sum of the modules whose replaces changed so
	// the tree ends tidy-guard clean. Best effort by design: external
	// dependencies may need the network, and a sync that failed because a proxy
	// was unreachable would make `projects sync` — the repair command —
	// unusable offline.
	if !dryRun {
		for _, warning := range settleGoModules(ctx.WorkspaceRoot, changes) {
			emit.Log("warn", warning)
		}
	}

	encoded := make([]any, 0, len(changes)+1)
	if useChange != nil {
		encoded = append(encoded, *useChange)
	}
	for _, change := range changes {
		encoded = append(encoded, change)
	}
	return "OK", map[string]any{"changes": encoded, "dryRun": dryRun}, nil
}

// syncGoWorkspace maintains the workspace-replace closure of every go.work
// member and returns what it changed, in go.work order.
//
// Missing replaces are inserted as single-line directives right after the last
// existing replace, or appended at the end of a go.mod that has none, sorted by
// module path for a stable diff. The only directives removed are the ones sync
// writes, a workspace module replaced by the directory go.work uses for it,
// when the import graph does not reach that module; every other directive is
// never removed, reordered or reformatted, so manually maintained replaces
// survive. The computation is offline and deterministic — no go tooling is
// invoked. With dryRun set the changes are computed and reported but nothing is
// written. A workspace without go.work (or with no members) is a no-op.
func syncGoWorkspace(root string, dryRun bool) ([]workspaceSyncChange, error) {
	members, err := loadGoWorkMembers(root)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, nil
	}

	byModule := make(map[string]*goWorkMember, len(members))
	for _, member := range members {
		byModule[member.module] = member
	}

	var changes []workspaceSyncChange
	for _, member := range members {
		missing, stale := plannedWorkspaceReplaces(root, member, byModule)
		if len(missing) == 0 && len(stale) == 0 {
			continue
		}
		updated, err := editWorkspaceReplaces(member, missing, stale, byModule)
		if err != nil {
			return nil, err
		}
		if !dryRun {
			if err := os.WriteFile(filepath.Join(member.dir, "go.mod"), []byte(updated), 0o644); err != nil {
				return nil, fmt.Errorf("write %s/go.mod: %w", member.rel, err)
			}
		}
		changes = append(changes, workspaceSyncChange{
			Path: member.rel + "/go.mod", Field: "replace", Added: missing, Removed: stale,
		})
	}
	return changes, nil
}

// goWorkMember is one `use` directive of go.work plus the parsed pieces of its
// go.mod that the replace-closure computation needs.
type goWorkMember struct {
	rel        string   // use path relative to root, slash-separated, cleaned
	dir        string   // absolute member directory
	module     string   // module path declared by go.mod
	content    string   // raw go.mod content
	goVersion  string   // the go directive's version
	requires   []string // required module paths (block + single-line, incl. indirect)
	ignores    []string // the ignore directive's paths
	tools      []string // the tool directive's package paths
	replaces   []toolchain.GoModReplace
	replaced   map[string]bool // LHS module paths of existing replace directives
	replaceEnd int             // byte offset past the last replace directive, 0 when none
}

// loadGoWorkMembers parses go.work's use directives and each member's go.mod.
// A missing go.work yields no members; a member whose go.mod is unreadable or
// declares no module is skipped — it cannot participate in the require graph,
// and a replace pointing at it would be broken anyway.
func loadGoWorkMembers(root string) ([]*goWorkMember, error) {
	rels, err := toolchain.ParseGoWorkUses(filepath.Join(root, "go.work"))
	if err != nil {
		return nil, err
	}
	members := make([]*goWorkMember, 0, len(rels))
	for _, rel := range rels {
		dir := filepath.Join(root, filepath.FromSlash(rel))
		data, readErr := os.ReadFile(filepath.Join(dir, "go.mod"))
		if readErr != nil {
			continue
		}
		mod, parseErr := toolchain.ParseGoMod(string(data))
		if parseErr != nil || mod.Module == "" {
			continue
		}
		members = append(members, &goWorkMember{
			rel:        rel,
			dir:        dir,
			module:     mod.Module,
			content:    string(data),
			goVersion:  mod.GoVersion,
			requires:   mod.Requires,
			ignores:    mod.Ignores,
			tools:      mod.Tools,
			replaces:   mod.Replaces,
			replaced:   mod.ReplacedModules(),
			replaceEnd: mod.ReplaceEnd,
		})
	}
	return members, nil
}

// plannedWorkspaceReplaces returns, sorted for a stable diff, the workspace
// modules m's import graph reaches that have no replace directive in m's
// go.mod, and the workspace modules m replaces with the directory go.work uses
// for them that the graph does not reach. When the reach is unknown, the
// modules of m's transitive require graph stand for it and nothing is removed.
// Reachability runs over the whole workspace, so a module that just gained an
// import of X picks up every workspace module X's imported packages reach.
func plannedWorkspaceReplaces(root string, m *goWorkMember, byModule map[string]*goWorkMember) (missing, stale []string) {
	reached, known := reachedWorkspaceModules(root, m, byModule)
	if !known {
		reached = map[string]bool{}
		for _, module := range workspaceRequireClosure(m, byModule) {
			reached[module] = true
		}
	}
	for _, module := range sortedSet(reached) {
		if !m.replaced[module] {
			missing = append(missing, module)
		}
	}
	if !known {
		return missing, nil
	}
	seen := map[string]bool{}
	for _, replace := range m.replaces {
		if reached[replace.Old] || seen[replace.Old] || !syncWrites(m, replace, byModule) {
			continue
		}
		seen[replace.Old] = true
		stale = append(stale, replace.Old)
	}
	sort.Strings(stale)
	return missing, stale
}

// syncWrites reports that a replace directive is one sync writes: it replaces
// another workspace module with the directory go.work uses for that module.
func syncWrites(m *goWorkMember, replace toolchain.GoModReplace, byModule map[string]*goWorkMember) bool {
	target, ok := byModule[replace.Old]
	if !ok || replace.Old == m.module || !replace.NewLocal || filepath.IsAbs(replace.NewPath) {
		return false
	}
	return filepath.Clean(filepath.Join(m.dir, filepath.FromSlash(replace.NewPath))) == filepath.Clean(target.dir)
}

// workspaceRequires filters m's require directives down to workspace members.
func workspaceRequires(m *goWorkMember, byModule map[string]*goWorkMember) []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, req := range m.requires {
		if _, ok := byModule[req]; ok {
			out = append(out, req)
		}
	}
	return out
}

// editWorkspaceReplaces returns m's go.mod with the stale replaces removed and
// the missing ones inserted.
func editWorkspaceReplaces(m *goWorkMember, missing, stale []string, byModule map[string]*goWorkMember) (string, error) {
	if len(stale) == 0 {
		return insertWorkspaceReplaces(m, missing, byModule)
	}
	pruned := removeWorkspaceReplaces(m, stale, byModule)
	if len(missing) == 0 {
		return pruned, nil
	}
	mod, err := toolchain.ParseGoMod(pruned)
	if err != nil {
		return "", fmt.Errorf("parse %s/go.mod after removing replaces: %w", m.rel, err)
	}
	edited := *m
	edited.content, edited.replaceEnd = pruned, mod.ReplaceEnd
	return insertWorkspaceReplaces(&edited, missing, byModule)
}

// removeWorkspaceReplaces removes from m's go.mod every replace directive of a
// stale module that syncWrites recognizes, a single line or an entry of a
// `replace (...)` block. A block left with no entry goes, and one left with a
// single entry becomes a single-line directive, the form `go mod tidy` writes.
// A blank line the removal leaves next to another one, or at the end of the
// file, goes with it; every other byte is kept.
func removeWorkspaceReplaces(m *goWorkMember, stale []string, byModule map[string]*goWorkMember) string {
	staleSet := make(map[string]bool, len(stale))
	for _, module := range stale {
		staleSet[module] = true
	}
	removable := func(entry string) bool {
		replace, ok := parseReplaceEntry(entry)
		return ok && staleSet[replace.Old] && syncWrites(m, replace, byModule)
	}

	lines := strings.SplitAfter(m.content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	removed := make([]bool, len(lines))
	// blockStart is the open line of the replace block being read, -1 outside
	// one; kept lists the block's lines that stay, and pruned reports that one
	// of its entries goes.
	blockStart, pruned := -1, false
	var kept []int
	for i, raw := range lines {
		line := strings.TrimSpace(goModLine(raw))
		if blockStart >= 0 {
			switch {
			case line == ")":
				switch {
				case !pruned:
				case len(kept) == 0:
					for j := blockStart; j <= i; j++ {
						removed[j] = true
					}
				case len(kept) == 1 && strings.TrimSpace(lines[blockStart]) == "replace (" && !strings.Contains(lines[kept[0]], "//"):
					removed[blockStart], removed[i] = true, true
					lines[kept[0]] = "replace " + strings.TrimSpace(lines[kept[0]]) + "\n"
				}
				blockStart = -1
				continue
			case !goModDirectiveLine(line):
				switch {
				case line != "" && removable(line):
					removed[i], pruned = true, true
				case strings.TrimSpace(raw) != "":
					kept = append(kept, i)
				}
				continue
			}
			// A directive ends a block that never closed; its open line stays.
			blockStart = -1
		}
		switch {
		case line == "replace (" || strings.HasPrefix(line, "replace ("):
			blockStart, pruned, kept = i, false, nil
			if line != "replace (" {
				// An entry on the open line stays with it.
				kept = append(kept, i)
			}
		case strings.HasPrefix(line, "replace ") && removable(strings.TrimPrefix(line, "replace ")):
			removed[i] = true
		}
	}

	var b strings.Builder
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if !removed[i] {
			out = append(out, lines[i])
			i++
			continue
		}
		j := i
		for j < len(lines) && removed[j] {
			j++
		}
		if len(out) > 0 && blankLine(out[len(out)-1]) {
			switch {
			case j == len(lines):
				out = out[:len(out)-1]
			case blankLine(lines[j]):
				j++
			}
		}
		i = j
	}
	for _, line := range out {
		b.WriteString(line)
	}
	return b.String()
}

// parseReplaceEntry reads one replace entry, `old [version] => new [version]`,
// with any trailing comment.
func parseReplaceEntry(entry string) (toolchain.GoModReplace, bool) {
	mod, err := toolchain.ParseGoMod("module m\nreplace " + goModLine(entry) + "\n")
	if err != nil || len(mod.Replaces) != 1 {
		return toolchain.GoModReplace{}, false
	}
	return mod.Replaces[0], true
}

// goModLine is a go.mod line without its trailing `//` comment.
func goModLine(raw string) string {
	before, _, _ := strings.Cut(raw, "//")
	return before
}

// goModDirectiveLine reports that a trimmed line opens a top-level go.mod
// directive, which ends a block that never closed.
func goModDirectiveLine(line string) bool {
	for _, keyword := range []string{"module", "go", "toolchain", "godebug", "require", "exclude", "replace", "retract", "tool", "ignore", "use"} {
		if rest, found := strings.CutPrefix(line, keyword); found && rest != "" && strings.ContainsRune(" \t(", rune(rest[0])) {
			return true
		}
	}
	return false
}

func blankLine(line string) bool {
	return strings.TrimSpace(line) == ""
}

// insertWorkspaceReplaces inserts single-line replace directives for the
// missing workspace modules right after m's last replace directive, the place
// `go mod edit -replace` puts a new one, and appends them at the end of a
// go.mod that has none. A replace appended after the require blocks would not
// survive `go mod tidy`: a tidy that drops every require, as one without a
// generated source does, writes them back after the last replace. Existing
// bytes are left untouched. A subsequent `go mod tidy` settles the
// indirect require lines and go.sum; require directives are never emitted here.
func insertWorkspaceReplaces(m *goWorkMember, missing []string, byModule map[string]*goWorkMember) (string, error) {
	head, tail := m.content, ""
	if m.replaceEnd > 0 {
		head, tail = m.content[:m.replaceEnd], m.content[m.replaceEnd:]
	}
	var b strings.Builder
	b.WriteString(head)
	if !strings.HasSuffix(head, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("\n")
	for _, mod := range missing {
		target, err := filepath.Rel(m.dir, byModule[mod].dir)
		if err != nil {
			return "", fmt.Errorf("relative path from %s to %s: %w", m.rel, byModule[mod].rel, err)
		}
		rel := filepath.ToSlash(target)
		// go.mod filesystem replaces must start with ./ or ../ — a sibling
		// module already yields ../x, a nested one needs the explicit ./.
		if !strings.HasPrefix(rel, ".") {
			rel = "./" + rel
		}
		b.WriteString("replace " + mod + " => " + rel + "\n")
	}
	if tail != "" && !strings.HasPrefix(tail, "\n") {
		// The next directive followed the last replace with no blank line;
		// one separates it from the inserted lines.
		b.WriteString("\n")
	}
	b.WriteString(tail)
	return b.String(), nil
}

// unmanagedGoProjects returns the selected project paths that carry a go.mod
// but are not go.work members, sorted.
//
// This is what the resolved selection is FOR: the closure walks go.work, so a
// Go project missing from go.work is invisible to it — its module-mode tidy
// will keep failing to resolve workspace dependencies and nothing in the
// closure report would say why. Reporting it is cheap and turns a confusing
// offline-tidy 404 into a one-line instruction.
func unmanagedGoProjects(root string, selected []pctx.ProjectRef) []string {
	rels, err := toolchain.ParseGoWorkUses(filepath.Join(root, "go.work"))
	if err != nil || len(rels) == 0 {
		// No go.work at all is an ordinary state (a workspace with no Go
		// modules, or one that has not run `deps install` yet); flagging every
		// Go project in it would be noise, not a finding.
		return nil
	}
	members := make(map[string]bool, len(rels))
	for _, rel := range rels {
		members[rel] = true
	}

	var orphans []string
	seen := make(map[string]bool, len(selected))
	for _, ref := range selected {
		rel := filepath.ToSlash(filepath.Clean(ref.Path))
		if rel == "." || rel == "" || rel == "/" || seen[rel] || members[rel] {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel), goWorkspaceMarker)); err != nil {
			continue
		}
		seen[rel] = true
		orphans = append(orphans, rel)
	}
	sort.Strings(orphans)
	return orphans
}

// goModTidy runs `go mod tidy` in one module directory. It is a package
// variable so tests exercise the sync without spawning the toolchain; the
// deterministic replace edit above is the tested core, this pass only settles
// what tidy owns (indirect requires, go.sum).
var goModTidy = func(goBinary, dir string) ([]byte, error) {
	cmd := exec.Command(goBinary, "mod", "tidy")
	cmd.Dir = dir
	// An inherited GOWORK=off (leaked from a parent that built standalone)
	// disables workspace resolution, so each placeholder require escapes to the
	// proxy as a doomed 404. WorkspaceBuildEnv strips the leaked entry
	// and re-points GOWORK at the governing go.work.
	cmd.Env = toolchain.WorkspaceBuildEnv(os.Environ(), dir, goBinary)
	return procstat.CombinedOutput(cmd)
}

// settleGoModules tidies each module whose workspace replaces changed and
// returns the warnings a caller should surface. The pass is skipped entirely
// when the Go toolchain cannot be resolved.
func settleGoModules(root string, changes []workspaceSyncChange) []string {
	if len(changes) == 0 {
		return nil
	}
	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		return []string{"go toolchain unavailable; skipping go mod tidy for updated modules: " + err.Error()}
	}
	var warnings []string
	for _, change := range changes {
		dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(change.Path)))
		if out, err := goModTidy(goBinary, dir); err != nil {
			warnings = append(warnings, fmt.Sprintf("go mod tidy failed in %s: %s",
				filepath.Dir(change.Path), strings.TrimSpace(string(out))))
		}
	}
	return warnings
}
