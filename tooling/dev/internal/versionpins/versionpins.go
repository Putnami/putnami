// Package versionpins is the version pin check of `putnami validate`.
package versionpins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/gitcandidate"
)

// The version pin check, the one step of the workspace-once `validate`
// command of @putnami/dev, so every workspace that loads a language extension
// runs it.
//
// A workspace writes the Putnami version it builds with in several files:
// putnami.workspace.json may pin an extension or a template to one release,
// putnami.lock.json records the release each one resolved to, package.json
// manifests pin @putnami/* npm packages, and go.work replaces go.putnami.dev
// modules with one version. `putnami upgrade` writes the workspace file and
// the lock together, the root package.json and go.work. A pin moved by hand,
// or a copy of a pin in a member manifest that upgrade never moves, leaves
// the workspace building with versions nobody resolved together. Each
// failure names the step that aligns its kind of pin.
//
// This step fails when one pin names more than one version:
//
//   - an extension or template that putnami.workspace.json pins to an exact
//     release and putnami.lock.json records at another release;
//   - an @putnami/* npm package pinned to exact versions that differ across
//     the root package.json (its dependency sections, overrides, resolutions
//     and catalogs) and the package.json of every directory of the workspace;
//   - a go.putnami.dev module replaced with versions that differ across go.work
//     and the go.mod of each module go.work uses.
//
// Only an exact version is a pin. A range, a channel, "latest", an empty
// constraint, a local path, `workspace:*` and `catalog:` are references, never
// compared, so a source workspace passes. A go.mod require is not a pin: in a
// go.work workspace the replace decides, and requirements may differ on
// purpose. Packages and modules may sit at different builds, since a channel
// resolves each one on its own.
//
// The step reads no network. Inside a Git work tree it reads the candidate
// cut, so an ignored file is never read, and it never enters the directories
// the cache key's file walk skips, nor .gen or testdata.

// ErrorCodeVersionPinsDisagree is the finding for one pin that names more than
// one version.
const ErrorCodeVersionPinsDisagree = "dev.version_pins_disagree"

// ErrorCodeVersionPinsUnreadable is the finding for a file that holds pins
// and that the step cannot read or parse.
const ErrorCodeVersionPinsUnreadable = "dev.version_pins_unreadable"

// VersionPinsRule opens the remedy of every disagreement: the one way a pin
// moves.
const VersionPinsRule = "Pins move only through `putnami upgrade`; do not edit a pin by hand."

// versionPinRemedy is the step that aligns a pin of kind, after the rule.
// `putnami upgrade` writes the extension and template pins of the workspace
// file and the lock together, and for the framework dependencies only the
// root package.json and go.work: a pin anywhere else is a copy it never moves.
func versionPinRemedy(kind, name string) string {
	switch kind {
	case VersionPinExtension:
		return VersionPinsRule + " Run `putnami extensions install " + name + "@<version>` to keep one release, or `putnami upgrade --extensions`: each writes putnami.workspace.json and putnami.lock.json together."
	case VersionPinTemplate:
		return VersionPinsRule + " Run `putnami templates update` or `putnami upgrade --extensions`: each writes putnami.workspace.json and putnami.lock.json together."
	case VersionPinNPM:
		return VersionPinsRule + " `putnami upgrade --deps` moves the root package.json pin only: reference " + name + " with `catalog:` in the other manifests, or drop their pin, so the root pin is the only one."
	default:
		return VersionPinsRule + " `putnami upgrade --deps` moves the go.work replace only: drop the replace of " + name + " from each go.mod, which go.work overrides in this workspace."
	}
}

// Kinds of pin.
const (
	VersionPinExtension = "extension"
	VersionPinTemplate  = "template"
	VersionPinNPM       = "npm"
	VersionPinGo        = "go"
)

const (
	lockFile     = "putnami.lock.json"
	goWorkFile   = "go.work"
	goModFile    = "go.mod"
	packageFile  = "package.json"
	npmScope     = "@putnami/"
	goModulePath = "go.putnami.dev/"
)

// versionPinSkippedDirectories are the directories the package.json listing
// never enters: the ones the cache key's file walk skips, .gen and testdata.
var versionPinSkippedDirectories = map[string]bool{
	".gen":         true,
	".git":         true,
	".putnami":     true,
	"dist":         true,
	"node_modules": true,
	"out":          true,
	"testdata":     true,
	"vendor":       true,
}

// VersionPinsReport is the typed data of one version pin judgment.
type VersionPinsReport struct {
	// Files lists the workspace-relative files read, sorted.
	Files []string `json:"files"`
	// Pins counts the exact pins read.
	Pins int `json:"pins"`
	// Conflicts lists each pin that names more than one version.
	Conflicts []VersionPinConflict `json:"conflicts,omitempty"`
	// Diagnostics carries one finding per conflict or unreadable file.
	Diagnostics []diag.Diagnostic `json:"diagnostics,omitempty"`
}

// VersionPinConflict is one pin written with more than one version.
type VersionPinConflict struct {
	Kind  string       `json:"kind"`
	Name  string       `json:"name"`
	Sites []VersionPin `json:"sites"`
}

// VersionPin is one place that pins a version: the file, the member or
// directive inside it, and the version as written.
type VersionPin struct {
	File    string `json:"file"`
	Where   string `json:"where,omitempty"`
	Version string `json:"version"`
}

func (p VersionPin) place() string {
	if p.Where == "" {
		return p.File
	}
	return p.File + "#" + p.Where
}

type pinKey struct{ kind, name string }

type versionPinSet struct {
	report *VersionPinsReport
	sites  map[pinKey][]VersionPin
	files  map[string]bool
}

func (s *versionPinSet) add(kind, name string, pin VersionPin) {
	s.report.Pins++
	key := pinKey{kind, name}
	s.sites[key] = append(s.sites[key], pin)
}

func (s *versionPinSet) unreadable(file string, err error) {
	s.report.Diagnostics = append(s.report.Diagnostics, diag.Errorf(ErrorCodeVersionPinsUnreadable, file,
		"read the version pins of %s: %v", file, err))
}

// maxPinFileBytes bounds the read of one file that holds pins.
const maxPinFileBytes = 8 << 20

// worktree reads the workspace: inside a Git work tree, its candidate cut;
// elsewhere, the disk.
type worktree struct {
	root string
	tree *gitcandidate.Tree
}

// readRegular reads the workspace-relative slash path rel, which must be a
// regular file and, inside a Git work tree, a candidate.
func (w *worktree) readRegular(rel string) ([]byte, error) {
	full := filepath.Join(w.root, filepath.FromSlash(rel))
	if w.tree != nil {
		mode, found := w.tree.Lstat(rel)
		if !found {
			return nil, &fs.PathError{Op: "lstat", Path: full, Err: fs.ErrNotExist}
		}
		if !mode.IsRegular() {
			return nil, errors.New("file is not regular")
		}
	}
	info, err := os.Lstat(full)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("file is not regular")
	}
	file, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxPinFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPinFileBytes {
		return nil, fmt.Errorf("file is over %d bytes", maxPinFileBytes)
	}
	return data, nil
}

func workspaceRelative(root, absolute string) string {
	relative, err := filepath.Rel(root, absolute)
	if err != nil {
		return filepath.ToSlash(absolute)
	}
	return filepath.ToSlash(relative)
}

// read returns the bytes of rel, or nil when the file is absent; any other
// failure is a finding.
func (s *versionPinSet) read(tree *worktree, rel string) []byte {
	data, err := tree.readRegular(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.unreadable(rel, err)
		return nil
	}
	s.files[rel] = true
	return data
}

// Check checks that every Putnami version pin of the workspace at root names
// one version. ctx is the job context, whose candidate cut the check reads
// inside a Git work tree; nil reads the cut from Git.
func Check(ctx *job.Context, root string) (VersionPinsReport, error) {
	report := VersionPinsReport{Files: []string{}}
	root = filepath.Clean(root)
	if ctx == nil {
		ctx = &job.Context{WorkspaceRoot: root}
	}
	cut, err := gitcandidate.OpenFrom(ctx, root)
	if err != nil {
		return report, fmt.Errorf("version pins: list the candidate files of the workspace: %w", err)
	}
	tree := &worktree{root: root, tree: cut}
	set := &versionPinSet{report: &report, sites: map[pinKey][]VersionPin{}, files: map[string]bool{}}
	readExtensionPins(set, tree)
	for _, file := range listPackageManifests(set, tree) {
		readNPMPins(set, tree, file)
	}
	readGoPins(set, tree)

	for file := range set.files {
		report.Files = append(report.Files, file)
	}
	sort.Strings(report.Files)
	keys := make([]pinKey, 0, len(set.sites))
	for key := range set.sites {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].name < keys[j].name
	})
	for _, key := range keys {
		sites := set.sites[key]
		versions := map[string]bool{}
		for _, site := range sites {
			versions[normalizeVersion(site.Version)] = true
		}
		if len(versions) < 2 {
			continue
		}
		sort.SliceStable(sites, func(i, j int) bool { return sites[i].place() < sites[j].place() })
		report.Conflicts = append(report.Conflicts, VersionPinConflict{Kind: key.kind, Name: key.name, Sites: sites})
		report.Diagnostics = append(report.Diagnostics, diag.Errorf(ErrorCodeVersionPinsDisagree, sites[0].File,
			"%s %s is pinned to %d versions: %s. %s", key.kind, key.name, len(versions), describeSites(sites), versionPinRemedy(key.kind, key.name)))
	}
	sort.SliceStable(report.Diagnostics, func(i, j int) bool {
		if report.Diagnostics[i].Field != report.Diagnostics[j].Field {
			return report.Diagnostics[i].Field < report.Diagnostics[j].Field
		}
		return report.Diagnostics[i].Message < report.Diagnostics[j].Message
	})
	if !diag.HasErrors(report.Diagnostics) {
		return report, nil
	}
	var failure strings.Builder
	if len(report.Conflicts) > 0 {
		fmt.Fprintf(&failure, "version pins: %d pin(s) name more than one version:\n", len(report.Conflicts))
		for _, conflict := range report.Conflicts {
			fmt.Fprintf(&failure, "  %s %s: %s\n    %s\n", conflict.Kind, conflict.Name, describeSites(conflict.Sites),
				strings.TrimPrefix(versionPinRemedy(conflict.Kind, conflict.Name), VersionPinsRule+" "))
		}
	}
	for _, d := range report.Diagnostics {
		if d.Code == ErrorCodeVersionPinsUnreadable {
			fmt.Fprintf(&failure, "  %s\n", d.Message)
		}
	}
	if len(report.Conflicts) > 0 {
		failure.WriteString(VersionPinsRule)
	}
	return report, protocolcli.WithResultData(protocolcli.Classify(errors.New(failure.String()), protocolcli.ErrInvalidConfig), report)
}

func describeSites(sites []VersionPin) string {
	parts := make([]string, 0, len(sites))
	for _, site := range sites {
		parts = append(parts, site.place()+" pins "+site.Version)
	}
	return strings.Join(parts, ", ")
}

// exactVersion matches one release of an extension or template: a semantic
// version, optionally with a leading v, and with fewer than three numeric
// parts as the CLI accepts.
var exactVersion = regexp.MustCompile(`^v?\d+(\.\d+){0,2}(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// exactNPMVersion matches one npm release: npm and Bun read "1" or "0.7" as
// ranges, so an exact version has three numeric parts.
var exactNPMVersion = regexp.MustCompile(`^[v=]?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

func isExactVersion(value string) bool { return exactVersion.MatchString(value) }

// normalizeVersion makes "v1.2", "=1.2.0" and "1.2.0" one release.
func normalizeVersion(value string) string {
	value = strings.TrimLeft(value, "v=")
	core, suffix := value, ""
	if i := strings.IndexAny(value, "-+"); i >= 0 {
		core, suffix = value[:i], value[i:]
	}
	for strings.Count(core, ".") < 2 {
		core += ".0"
	}
	return core + suffix
}

func isLocalRef(name string) bool {
	return strings.HasPrefix(name, "/") || strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../")
}

// readExtensionPins compares the exact releases putnami.workspace.json pins
// with the releases putnami.lock.json records. A pin the lock does not record
// is left to `putnami install`.
func readExtensionPins(set *versionPinSet, tree *worktree) {
	config := set.read(tree, wsproto.WorkspaceConfigFilename)
	if config == nil {
		return
	}
	var declared struct {
		Extensions json.RawMessage `json:"extensions"`
		Templates  json.RawMessage `json:"templates"`
	}
	if err := json.Unmarshal(config, &declared); err != nil {
		set.unreadable(wsproto.WorkspaceConfigFilename, err)
		return
	}
	pins := map[pinKey]string{}
	var extensions map[string]any
	if json.Unmarshal(declared.Extensions, &extensions) == nil {
		for name, raw := range extensions {
			if value, ok := raw.(string); ok && !isLocalRef(name) && isExactVersion(value) {
				pins[pinKey{VersionPinExtension, name}] = value
			}
		}
	}
	var templates []any
	if json.Unmarshal(declared.Templates, &templates) == nil {
		// The last entry for a name declares it, as the CLI reads the list.
		last := map[string]string{}
		for _, raw := range templates {
			if entry, ok := raw.(string); ok {
				name, release, _ := strings.Cut(entry, ":")
				last[name] = release
			}
		}
		for name, release := range last {
			if !isLocalRef(name) && isExactVersion(release) {
				pins[pinKey{VersionPinTemplate, name}] = release
			}
		}
	}
	if len(pins) == 0 {
		return
	}
	lock := set.read(tree, lockFile)
	if lock == nil {
		return
	}
	var locked struct {
		Extensions map[string]struct {
			Version string `json:"version"`
		} `json:"extensions"`
		Templates map[string]struct {
			Version string `json:"version"`
		} `json:"templates"`
	}
	if err := json.Unmarshal(lock, &locked); err != nil {
		set.unreadable(lockFile, err)
		return
	}
	for key, release := range pins {
		var recorded string
		var found bool
		member := "extensions"
		if key.kind == VersionPinExtension {
			entry, ok := locked.Extensions[key.name]
			recorded, found = entry.Version, ok
		} else {
			member = "templates"
			entry, ok := locked.Templates[key.name]
			recorded, found = entry.Version, ok
		}
		if !found || recorded == "" {
			continue
		}
		set.add(key.kind, key.name, VersionPin{File: wsproto.WorkspaceConfigFilename, Where: member, Version: release})
		set.add(key.kind, key.name, VersionPin{File: lockFile, Where: member, Version: recorded})
	}
}

// npmPinSections are the package.json members whose values pin a package.
var npmPinSections = []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies", "overrides", "resolutions", "catalog"}

// readNPMPins reads every exact @putnami/* version one package.json pins.
func readNPMPins(set *versionPinSet, tree *worktree, file string) {
	data := set.read(tree, file)
	if data == nil {
		return
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(data, &manifest); err != nil {
		// A manifest that names no package of the scope holds no pin, such
		// as a broken fixture: it is not this step's to judge.
		if strings.Contains(string(data), `"`+npmScope) {
			set.unreadable(file, err)
		}
		return
	}
	section := func(where string, raw json.RawMessage) {
		var entries map[string]any
		if json.Unmarshal(raw, &entries) != nil {
			return
		}
		for name, value := range entries {
			version, ok := value.(string)
			if ok && strings.HasPrefix(name, npmScope) && exactNPMVersion.MatchString(version) {
				set.add(VersionPinNPM, name, VersionPin{File: file, Where: where, Version: version})
			}
		}
	}
	catalogs := func(prefix string, raw json.RawMessage) {
		var named map[string]json.RawMessage
		if json.Unmarshal(raw, &named) != nil {
			return
		}
		for name, entries := range named {
			section(prefix+"catalogs."+name, entries)
		}
	}
	for _, member := range npmPinSections {
		if raw, ok := manifest[member]; ok {
			section(member, raw)
		}
	}
	if raw, ok := manifest["catalogs"]; ok {
		catalogs("", raw)
	}
	// Bun also reads the catalogs under the workspaces object.
	var workspaces map[string]json.RawMessage
	if raw, ok := manifest["workspaces"]; ok && json.Unmarshal(raw, &workspaces) == nil {
		if raw, ok := workspaces["catalog"]; ok {
			section("workspaces.catalog", raw)
		}
		if raw, ok := workspaces["catalogs"]; ok {
			catalogs("workspaces.", raw)
		}
	}
}

// listPackageManifests lists every package.json of the workspace, sorted.
func listPackageManifests(set *versionPinSet, tree *worktree) []string {
	skipped := func(rel string) bool {
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if versionPinSkippedDirectories[path.Base(dir)] {
				return true
			}
		}
		return false
	}
	var files []string
	if tree.tree != nil {
		for _, rel := range tree.tree.Paths() {
			if mode, _ := tree.tree.Lstat(rel); path.Base(rel) == packageFile && mode.IsRegular() && !skipped(rel) {
				files = append(files, rel)
			}
		}
		sort.Strings(files)
		return files
	}
	err := filepath.WalkDir(tree.root, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			set.unreadable(workspaceRelative(tree.root, current), walkErr)
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if current != tree.root && versionPinSkippedDirectories[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == packageFile && entry.Type().IsRegular() {
			files = append(files, workspaceRelative(tree.root, current))
		}
		return nil
	})
	if err != nil {
		set.unreadable("workspace", err)
	}
	sort.Strings(files)
	return files
}

// readGoPins reads the go.putnami.dev replaces of go.work and of the go.mod of
// each module it uses.
func readGoPins(set *versionPinSet, tree *worktree) {
	work := set.read(tree, goWorkFile)
	if work == nil {
		return
	}
	uses, replaces := parseGoDirectives(string(work))
	addGoPins(set, goWorkFile, replaces)
	seen := map[string]bool{}
	for _, use := range uses {
		dir := path.Clean(filepath.ToSlash(use))
		if path.IsAbs(dir) || strings.HasPrefix(dir, "../") || dir == ".." {
			continue
		}
		rel := path.Join(dir, goModFile)
		if seen[rel] {
			continue
		}
		seen[rel] = true
		data := set.read(tree, rel)
		if data == nil {
			continue
		}
		_, modReplaces := parseGoDirectives(string(data))
		addGoPins(set, rel, modReplaces)
	}
}

func addGoPins(set *versionPinSet, file string, replaces []goReplace) {
	for _, r := range replaces {
		if strings.HasPrefix(r.module, goModulePath) {
			set.add(VersionPinGo, r.module, VersionPin{File: file, Where: "replace", Version: r.version})
		}
	}
}

// goReplace is one replace directive whose target is a module version, not a
// directory.
type goReplace struct{ module, version string }

// parseGoDirectives reads the use and replace directives of a go.work or
// go.mod file, in their single-line and block forms. A replace whose target is
// a directory pins no version and is dropped.
func parseGoDirectives(content string) (uses []string, replaces []goReplace) {
	block := ""
	for _, line := range strings.Split(content, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch {
		case block != "" && fields[0] == ")":
			block = ""
		case block != "":
			uses, replaces = applyGoDirective(fields, block, uses, replaces)
		case fields[0] != "use" && fields[0] != "replace":
		case len(fields) == 2 && fields[1] == "(":
			block = fields[0]
		default:
			uses, replaces = applyGoDirective(fields[1:], fields[0], uses, replaces)
		}
	}
	return uses, replaces
}

func applyGoDirective(fields []string, directive string, uses []string, replaces []goReplace) ([]string, []goReplace) {
	for i := range fields {
		fields[i] = strings.Trim(fields[i], "\"`")
	}
	switch directive {
	case "use":
		if len(fields) == 1 {
			uses = append(uses, fields[0])
		}
	case "replace":
		arrow := -1
		for i, f := range fields {
			if f == "=>" {
				arrow = i
			}
		}
		if arrow < 1 || len(fields)-arrow != 3 {
			return uses, replaces
		}
		target := fields[arrow+1]
		if isLocalRef(target) || target == "." || target == ".." {
			return uses, replaces
		}
		replaces = append(replaces, goReplace{module: fields[0], version: fields[arrow+2]})
	}
	return uses, replaces
}
