// Package depsedit is the deps-edit job `putnami deps add`, `deps remove`
// and `deps prune` run for a Go project: it edits the requirements of one or
// more Go modules with `go mod edit`, then tidies each module as the workspace
// resolves it. A failure puts every go.mod and go.sum the job edited back as
// it was.
//
// The core CLI ran these steps itself before the Go extension owned them; the
// job keeps its go arguments, its failure messages and its progress lines. It
// starts no shell: see package workspacejob.
package depsedit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"go.putnami.dev/go/extension/internal/jobs/depsupgrade"
	"go.putnami.dev/go/extension/internal/workspacejob"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// Usage is the job's help line.
const Usage = "Usage: deps-edit --putnamiContext <file>"

const (
	statusOK     = "OK"
	statusFailed = "FAILED"
)

// The actions the job takes. add requires the versions `go list -m` resolves;
// remove and prune drop requirements. prune names each module to drop by the
// directory of the workspace project that declares it.
const (
	actionAdd    = "add"
	actionRemove = "remove"
	actionPrune  = "prune"
)

// edit is the change to the requirements of one Go module.
type edit struct {
	// Project is the name of the workspace project, for the messages.
	Project string `json:"project"`
	// Path is the module directory, relative to the workspace root.
	Path string `json:"path"`
	// Modules are module specs (add), module paths (remove) or the
	// workspace-relative directories of the projects whose module is dropped
	// (prune).
	Modules []string `json:"modules"`
}

// Run is the deps-edit job.
func Run(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	j := workspacejob.New(context.Background(), emit, os.Environ(), ctx.WorkspaceRoot, "")
	defer j.Trap().Disarm()
	return run(j, ctx.Params, depsupgrade.ContextFileArg(os.Args[1:])), nil, nil
}

// run reads the action and the edits from params, edits every module as one
// transaction, and returns the result status.
func run(j *workspacejob.Job, params map[string]json.RawMessage, contextFile string) string {
	action, edits, problem := parseParams(params)
	if problem != "" {
		j.Emit.Diagnostic("error", problem, contextFile, 0)
		return statusFailed
	}
	if action == actionAdd {
		if problem := refuseDropOnAdd(edits); problem != "" {
			j.Emit.Diagnostic("error", problem, "", 0)
			return statusFailed
		}
		// deps add --dev asks for a development dependency, which go.mod
		// cannot hold: every requirement builds the module.
		if dev, _ := workspacejob.Param(params, "dev"); string(dev) == "true" {
			j.Emit.Diagnostic("error", "deps add --dev: a Go module has no development dependencies, since go.mod lists every requirement; "+
				"run deps add without --dev", "", 0)
			return statusFailed
		}
	}
	// An edit resolves module versions and tidy downloads modules.
	if j.OfflineDependencies() {
		j.Emit.Diagnostic("error", "deps "+action+" reaches the network and rewrites go.mod and go.sum, "+
			"so it does not run when dependencies are offline (a hosted run)", "", 0)
		return statusFailed
	}
	opts, ok := depsupgrade.ParseOptions(j, nil, params, contextFile)
	if !ok {
		return statusFailed
	}
	for _, e := range edits {
		if goMod := filepath.Join(j.WorkspaceRoot, e.Path, "go.mod"); !workspacejob.FileExists(goMod) {
			j.Emit.Diagnostic("error", fmt.Sprintf("%s is not a Go module: %s has no go.mod", e.Project, e.Path), "", 0)
			return statusFailed
		}
	}
	// The go the workspace asks for: the go directive of go.work, else the one
	// of the first module. The job installs none: the core resolves the
	// toolchain before it runs the job.
	j.ProjectPath = filepath.Join(j.WorkspaceRoot, edits[0].Path)
	if !j.FindGoBinary() {
		j.Emit.Diagnostic("error", "deps "+action+": no go command is available; run `putnami install`", "", 0)
		return statusFailed
	}
	depsupgrade.SetupModuleEnv(j)

	// A dry run (the param dry-run) makes each edit on a copy of go.mod and
	// go.sum and reports what would change, so it writes no file of the
	// workspace and needs no snapshot. The plan is a summary the CLI always
	// prints, since a deps command hides the job's logs.
	if opts.DryRun {
		var plan []string
		for _, e := range edits {
			lines, err := apply(j, action, e, true)
			if err != nil {
				j.Emit.Diagnostic("error", err.Error()+"; the dry run changed no file", "", 0)
				return statusFailed
			}
			plan = append(plan, lines...)
		}
		plan = append(plan, "Dry run complete; no Go files were changed")
		j.Emit.Log("info", plan[len(plan)-1])
		j.Emit.SummaryWithData(strings.Join(plan, "\n"), map[string]any{"visibility": "always"})
		return statusOK
	}

	var snapshot workspacejob.Snapshot
	for _, e := range edits {
		dir := filepath.Join(j.WorkspaceRoot, e.Path)
		for _, file := range []string{"go.mod", "go.sum"} {
			if err := snapshot.Add(filepath.Join(dir, file)); err != nil {
				j.Emit.Diagnostic("error", err.Error(), "", 0)
				return statusFailed
			}
		}
	}
	restore := func() error { return snapshot.Restore(nil, nil) }
	// A SIGINT or a SIGTERM puts the files back too, then ends the job.
	j.Trap().Arm(func() { _ = restore() })
	var pins []string
	for _, e := range edits {
		lines, err := apply(j, action, e, false)
		pins = append(pins, lines...)
		if err != nil {
			message := err.Error() + "; every file the command edited is back as it was"
			if restoreErr := restore(); restoreErr != nil {
				message = err.Error() + "\n" + restoreErr.Error()
			}
			j.Trap().Disarm()
			j.Emit.Diagnostic("error", message, "", 0)
			return statusFailed
		}
	}
	j.Trap().Disarm()
	// Each go.work pin a tidy read, and each added module the tidy would have
	// dropped, is a summary the CLI always prints.
	if len(pins) > 0 {
		j.Emit.SummaryWithData(strings.Join(pins, "\n"), map[string]any{"visibility": "always"})
	}
	return statusOK
}

// parseParams reads the action and the edits, or names what is wrong with
// them.
func parseParams(params map[string]json.RawMessage) (string, []edit, string) {
	action := workspacejob.ParamText(params, "action")
	if action != actionAdd && action != actionRemove && action != actionPrune {
		return "", nil, fmt.Sprintf("deps-edit needs params.action to be add, remove or prune, not %q", action)
	}
	raw, _ := workspacejob.Param(params, "edits")
	var edits []edit
	if err := json.Unmarshal(raw, &edits); err != nil || len(edits) == 0 {
		return "", nil, "deps-edit needs params.edits: a non-empty array of {project, path, modules}"
	}
	for _, e := range edits {
		if e.Path == "" || !filepath.IsLocal(e.Path) {
			return "", nil, fmt.Sprintf("deps-edit needs the directory of %q relative to the workspace root, not %q", e.Project, e.Path)
		}
		if len(e.Modules) == 0 {
			return "", nil, fmt.Sprintf("deps %s requires at least one module (e.g. `putnami deps %s golang.org/x/text@latest`)", action, action)
		}
	}
	return action, edits, ""
}

// refuseDropOnAdd names the specs of an add whose version is none, which `go
// get` read as "drop this module", and the deps remove that drops them.
func refuseDropOnAdd(edits []edit) string {
	var dropped []string
	for _, e := range edits {
		for _, spec := range e.Modules {
			if path, version, ok := strings.Cut(spec, "@"); ok && version == "none" {
				dropped = append(dropped, path)
			}
		}
	}
	if len(dropped) == 0 {
		return ""
	}
	return fmt.Sprintf("deps add does not drop a module: %s names the version none; deps remove drops it: putnami deps remove %s",
		strings.Join(dropped, ", "), strings.Join(dropped, " "))
}

// apply edits the requirements of one module, then tidies it (tidyModule).
// add requires each module spec with `go mod edit -require` (addEdits); remove
// and prune run `go mod edit -droprequire=<module>`.
//
// None of them runs `go get`. `go get` loads the module graph, which resolves
// every version go.mod requires through the module proxy, whatever the edit
// is. A requirement no proxy serves, such as `require example.com/lib v0.0.0`,
// the placeholder a workspace module keeps after its local `replace` is gone or
// that only go.work satisfies, then fails the very add or remove that would
// fix it.
//
// A run returns one line per go.work pin the tidy read for a version no proxy
// serves and one per added module nothing imports yet, which go.mod keeps
// although the tidy dropped it (tidyModule). A dry run makes the same edit and the same tidy on a
// copy of go.mod and go.sum (planEdit), logs what would change in them and
// those pins, and returns those lines.
func apply(j *workspacejob.Job, action string, e edit, dryRun bool) ([]string, error) {
	dir := filepath.Join(j.WorkspaceRoot, e.Path)
	modules := e.Modules
	if action == actionPrune {
		var err error
		if modules, err = prunedModules(j.WorkspaceRoot, e); err != nil {
			return nil, err
		}
	}
	verb := map[string]string{actionAdd: "Adding", actionRemove: "Removing", actionPrune: "Removing"}[action]
	if dryRun {
		verb = map[string]string{actionAdd: "Planning to add", actionRemove: "Planning to remove", actionPrune: "Planning to remove"}[action]
	}
	j.Emit.Log("info", fmt.Sprintf("%s %s in %s...", verb, strings.Join(modules, " "), e.Project))

	var editArgs []string
	if action == actionAdd {
		edits, err := addEdits(j, dir, modules)
		if err != nil {
			return nil, err
		}
		editArgs = edits
	} else {
		for _, m := range modules {
			// A version the caller gave is not part of the requirement to drop.
			path, _, _ := strings.Cut(m, "@")
			editArgs = append(editArgs, "-droprequire="+path)
		}
	}
	if dryRun {
		lines, err := planEdit(j, dir, e, editArgs)
		if err != nil {
			return nil, err
		}
		for _, line := range lines {
			j.Emit.Log("info", line)
		}
		return lines, nil
	}
	if err := editModule(j, dir, "", editArgs); err != nil {
		return nil, err
	}
	pins, err := tidyModule(j, dir, filepath.Join(dir, "go.mod"), requiredPaths(editArgs))
	if err != nil {
		return nil, err
	}
	for _, pin := range pins {
		j.Emit.Log("info", pin)
	}
	j.Emit.Log("info", "✓ updated "+filepath.ToSlash(filepath.Join(e.Path, "go.mod")))
	return pins, nil
}

// requiredPaths are the module paths the -require arguments of editArgs
// name: the modules an add requires, which the tidy keeps (tidyModule). A
// remove or a prune requires none.
func requiredPaths(editArgs []string) []string {
	var paths []string
	for _, arg := range editArgs {
		if spec, ok := strings.CutPrefix(arg, "-require="); ok {
			path, _, _ := strings.Cut(spec, "@")
			paths = append(paths, path)
		}
	}
	return paths
}

// editModule runs `go mod edit` with editArgs on the go.mod of the module in
// dir, or on modFile, a copy of it, when modFile is not empty.
func editModule(j *workspacejob.Job, dir, modFile string, editArgs []string) error {
	args := append([]string{"-C", dir, "mod", "edit"}, editArgs...)
	if modFile != "" {
		args = append(args, modFile)
	}
	if out, err := j.Combined(goWorkEnv(dir), j.GoBinary, args...); err != nil {
		return fmt.Errorf("go mod edit: %w%s", err, workspacejob.OutputExcerpt(out))
	}
	return nil
}

// planEdit makes the edit of e, editArgs, and the tidy on a copy of the
// go.mod and go.sum of the module in dir, then reports each requirement and
// replace directive the edit adds, drops or changes in go.mod, and the lines
// it changes in go.sum (planLines), then each go.work pin the tidy read for a
// version no proxy serves. It writes no file of the workspace.
func planEdit(j *workspacejob.Job, dir string, e edit, editArgs []string) ([]string, error) {
	scratch, err := os.MkdirTemp("", "putnami-deps-plan-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	before, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, err
	}
	sumBefore, err := os.ReadFile(filepath.Join(dir, "go.sum"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	copyMod := filepath.Join(scratch, "go.mod")
	if err := os.WriteFile(copyMod, before, 0o600); err != nil {
		return nil, err
	}
	if sumBefore != nil {
		if err := os.WriteFile(filepath.Join(scratch, "go.sum"), sumBefore, 0o600); err != nil {
			return nil, err
		}
	}
	if err := editModule(j, dir, copyMod, editArgs); err != nil {
		return nil, err
	}
	pins, err := tidyModule(j, dir, copyMod, requiredPaths(editArgs))
	if err != nil {
		return nil, err
	}
	after, err := os.ReadFile(copyMod)
	if err != nil {
		return nil, err
	}
	sumAfter, err := os.ReadFile(filepath.Join(scratch, "go.sum"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	lines, err := planLines(filepath.ToSlash(e.Path)+"/go.mod", before, after, sumBefore, sumAfter)
	if err != nil {
		return nil, err
	}
	return append(lines, pins...), nil
}

// planLines states the changes from before to after, the go.mod at goMod:
// one line per requirement or replace directive, then the number of go.sum
// lines the edit adds and drops.
func planLines(goMod string, before, after, sumBefore, sumAfter []byte) ([]string, error) {
	changes, err := goModChanges(goMod, before, after)
	if err != nil {
		return nil, err
	}
	added, dropped := lineChanges(sumBefore, sumAfter)
	if len(changes) == 0 && added == 0 && dropped == 0 {
		return []string{"Planned edit: " + goMod + " and its go.sum would not change"}, nil
	}
	lines := make([]string, 0, len(changes)+2)
	lines = append(lines, "Planned edit of "+goMod+":")
	for _, change := range changes {
		lines = append(lines, "  "+change)
	}
	if added > 0 || dropped > 0 {
		lines = append(lines, fmt.Sprintf("  go.sum: %d line(s) added, %d removed", added, dropped))
	}
	return lines, nil
}

// goModChanges lists, sorted, each requirement and each replace directive
// after adds (+), drops (-) or changes (~) from before. A requirement that
// becomes or stops being indirect is a change.
func goModChanges(name string, before, after []byte) ([]string, error) {
	from, err := modfile.Parse(name, before, nil)
	if err != nil {
		return nil, err
	}
	to, err := modfile.Parse(name, after, nil)
	if err != nil {
		return nil, err
	}
	requirement := func(r *modfile.Require) string {
		if r.Indirect {
			return r.Mod.Version + " // indirect"
		}
		return r.Mod.Version
	}
	requires := func(file *modfile.File) map[string]string {
		m := map[string]string{}
		for _, r := range file.Require {
			m[r.Mod.Path] = requirement(r)
		}
		return m
	}
	replaces := func(file *modfile.File) map[string]string {
		m := map[string]string{}
		for _, r := range file.Replace {
			m[strings.TrimSpace(r.Old.Path+" "+r.Old.Version)] = strings.TrimSpace(r.New.Path + " " + r.New.Version)
		}
		return m
	}
	changes := mapChanges("require", " ", requires(from), requires(to))
	return append(changes, mapChanges("replace", " => ", replaces(from), replaces(to))...), nil
}

// mapChanges lists, sorted by key, each entry of to that from lacks (+), each
// entry of from that to lacks (-) and each entry whose value differs (~), as
// "<sign> <kind> <key><sep><value>".
func mapChanges(kind, sep string, from, to map[string]string) []string {
	keys := make([]string, 0, len(from)+len(to))
	for key := range from {
		keys = append(keys, key)
	}
	for key := range to {
		if _, ok := from[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	var changes []string
	for _, key := range keys {
		old, hadOld := from[key]
		value, hasNew := to[key]
		switch {
		case !hadOld:
			changes = append(changes, "+ "+kind+" "+key+sep+value)
		case !hasNew:
			changes = append(changes, "- "+kind+" "+key+sep+old)
		case old != value:
			changes = append(changes, "~ "+kind+" "+key+sep+old+" -> "+value)
		}
	}
	return changes
}

// lineChanges counts the lines after holds that before does not (added) and
// the lines before holds that after does not (dropped), each line counted as
// often as it repeats.
func lineChanges(before, after []byte) (added, dropped int) {
	count := map[string]int{}
	for line := range strings.Lines(string(before)) {
		count[strings.TrimRight(line, "\r\n")]++
	}
	for line := range strings.Lines(string(after)) {
		count[strings.TrimRight(line, "\r\n")]--
	}
	for _, n := range count {
		if n > 0 {
			dropped += n
		} else {
			added -= n
		}
	}
	return added, dropped
}

// prunedModules are the module paths the go.mod of each pruned project
// declares, sorted. A project's name is not its module path: a putnami.json
// name replaces both.
func prunedModules(workspaceRoot string, e edit) ([]string, error) {
	modules := make([]string, 0, len(e.Modules))
	for _, target := range e.Modules {
		module := ""
		if filepath.IsLocal(target) {
			module = modulePath(filepath.Join(workspaceRoot, target))
		}
		if module == "" {
			return nil, fmt.Errorf("cannot name the module of %s to remove it from %s", target, e.Project)
		}
		modules = append(modules, module)
	}
	slices.Sort(modules)
	return modules, nil
}

// modulePath is the module path the go.mod in dir declares, or "" when dir
// holds no readable go.mod.
func modulePath(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return ""
	}
	return modfile.ModulePath(data)
}

// addEdits returns the `go mod edit` arguments that add specs to the module in
// dir: one -require per spec, in spec order, then one -replace per go.work
// member go.mod does not replace yet.
//
// A bare spec that names the module of a go.work member requires the member
// from the tree (memberModules), so an unpublished workspace module is added
// with no registry query. Every other spec resolves through `go list -m`
// (resolveModules), which does not run when no spec is left for it.
func addEdits(j *workspacejob.Job, dir string, specs []string) ([]string, error) {
	members, err := memberModules(j.WorkspaceRoot, dir, specs)
	if err != nil {
		return nil, err
	}
	var published []string
	for i, spec := range specs {
		if _, ok := members[i]; !ok {
			published = append(published, spec)
		}
	}
	var resolved []workspacejob.Module
	if len(published) > 0 {
		if resolved, err = resolveModules(j, dir, published); err != nil {
			return nil, err
		}
	}
	var requires, replaces []string
	for i := range specs {
		m, ok := members[i]
		if !ok {
			requires = append(requires, "-require="+resolved[0].Spec())
			resolved = resolved[1:]
			continue
		}
		requires = append(requires, "-require="+m.Path+"@"+m.Version)
		if m.Replace == "" {
			j.Emit.Log("info", fmt.Sprintf("%s is the go.work member %s: requiring %s, keeping the replace go.mod states",
				m.Path, m.Member, m.Version))
			continue
		}
		replaces = append(replaces, "-replace="+m.Path+"="+m.Replace)
		j.Emit.Log("info", fmt.Sprintf("%s is the go.work member %s: requiring %s, replaced by %s",
			m.Path, m.Member, m.Version, m.Replace))
	}
	return append(requires, replaces...), nil
}

// resolveModules returns the module version each spec names, from one `go
// list -m` in dir. A spec without a version asks for what `go get` asks for,
// @upgrade: @latest, unless go.mod already requires the module at a newer
// version, which is kept (keepNewerRequired).
//
// @upgrade is not queried itself: it reads the version go.mod requires, so it
// loads the module graph. @latest and an exact version load no graph, so they
// resolve a spec in a module that requires a version no proxy serves.
//
// GOWORK=off keeps the query out of the workspace build list, which resolves
// that version and fails; a version query reads no replace directive, so
// go.work changes no answer. -mod=readonly keeps go list from writing go.mod
// or go.sum, and in a module with a vendor directory it lets the query reach
// the proxy.
func resolveModules(j *workspacejob.Job, dir string, specs []string) ([]workspacejob.Module, error) {
	args := make([]string, 0, 6+len(specs))
	args = append(args, "-C", dir, "list", "-m", "-json", "-mod=readonly")
	bare := make([]bool, len(specs))
	for i, spec := range specs {
		if !strings.Contains(spec, "@") {
			bare[i] = true
			spec += "@latest"
		}
		args = append(args, spec)
	}
	out, errOut, err := j.Split([]string{"GOWORK=off"}, j.GoBinary, args...)
	if err != nil {
		return nil, fmt.Errorf("go list -m: %w (a spec names a module path, not a package path)%s", err, workspacejob.OutputExcerpt(errOut))
	}
	var resolved []workspacejob.Module
	for decoder := json.NewDecoder(strings.NewReader(out)); decoder.More(); {
		var listed workspacejob.Module
		if err := decoder.Decode(&listed); err != nil {
			return nil, fmt.Errorf("go list -m: read the go list output: %w", err)
		}
		if listed.Path == "" || listed.Version == "" {
			return nil, fmt.Errorf("go list -m: go list gave no version for %q", listed.Path)
		}
		resolved = append(resolved, listed)
	}
	if len(resolved) != len(specs) {
		return nil, fmt.Errorf("go list -m: go list resolved %d of %d modules", len(resolved), len(specs))
	}
	return keepNewerRequired(resolved, bare, requiredModules(dir)), nil
}

// keepNewerRequired returns resolved with, for each module whose spec named no
// version (bare), the version go.mod requires when that is semver-greater than
// the latest one: @upgrade never downgrades a module.
func keepNewerRequired(resolved []workspacejob.Module, bare []bool, required map[string]string) []workspacejob.Module {
	for i, m := range resolved {
		if have, ok := required[m.Path]; ok && bare[i] && semver.Compare(have, m.Version) > 0 {
			resolved[i].Version = have
		}
	}
	return resolved
}

// requiredModules returns the version of each module the go.mod in dir
// requires, by module path. A go.mod that is missing or does not parse
// requires none: go reports it.
func requiredModules(dir string) map[string]string {
	required := map[string]string{}
	goModPath := filepath.Join(dir, "go.mod")
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return required
	}
	file, err := modfile.Parse(goModPath, data, nil)
	if err != nil {
		return required
	}
	for _, require := range file.Require {
		required[require.Mod.Path] = require.Mod.Version
	}
	return required
}
