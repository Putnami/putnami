package configcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	ciproto "go.putnami.dev/protocol/ci"
	protocfg "go.putnami.dev/protocol/config"
	wsproto "go.putnami.dev/protocol/workspace"
)

// ConfigProject is what an environment's workload rules are matched against:
// the project's physical workspace-relative path, its putnami.json name and
// the tags its putnami.json declares. Tags is nil when putnami.json has no
// tags key, and empty when it declares none: the CLI then uses those tags
// exactly, and reads other sources only when the key is absent.
type ConfigProject struct {
	Path string
	Name string
	Tags []string
}

// ConfigEnvironments returns the environments a project publishes a native
// Config member for, and a note for each choice it could not make exactly.
// prod is always first and never depends on putnami.ci.json. Each other
// environment of putnami.ci.json follows, in name order, when it selects the
// project.
//
// The CLI resolves a workload rule against the whole workspace graph; this
// extension sees only the project, putnami.workspace.json and the document. It
// follows the CLI's grammar where that grammar needs nothing else, and
// declares the member when a selector depends on what it cannot read: a
// group: or scope: selector, an alias or a group of putnami.workspace.json or
// of any putnami.json, a tag when the project's putnami.json has no tags key,
// or a name when it declares no name. An
// extra member costs its values; a missing one fails the deploy. Each such
// choice is reported in the notes.
//
// An environment name is read the way Putnami Cloud reads it
// (configEnvironment): production is prod, so it adds no member. A values file
// named after an alias, such as conf/.env.production.yaml, is never published,
// and each one gets a note.
//
// It never fails: a document that does not parse, an environment named local
// or with a config segment, and a name that is not one canonical path segment
// leave that environment out with a note. The workspace probe and the package
// step both call it, so they always agree on the members.
func ConfigEnvironments(workspaceRoot string, project ConfigProject) ([]string, []string) {
	return ConfigEnvironmentsWith(workspaceRoot, project, NewWorkspaceTargets(workspaceRoot))
}

// ConfigEnvironmentsWith is ConfigEnvironments with the workspace's targets
// shared between calls, so a probe over many projects reads them once.
func ConfigEnvironmentsWith(workspaceRoot string, project ConfigProject, workspace *WorkspaceTargets) ([]string, []string) {
	notes := aliasValuesFileNotes(filepath.Join(workspaceRoot, filepath.FromSlash(project.Path)), project.Path)
	data, err := os.ReadFile(filepath.Join(workspaceRoot, ciproto.Filename))
	if errors.Is(err, os.ErrNotExist) {
		return []string{AuthoredConfigEnvironment}, notes
	}
	if err != nil {
		return []string{AuthoredConfigEnvironment}, append(notes, fmt.Sprintf("%s could not be read, so only the prod Config member is declared: %v", ciproto.Filename, err))
	}
	document, err := ciproto.Parse(data)
	if err != nil {
		return []string{AuthoredConfigEnvironment}, append(notes, fmt.Sprintf("%s does not parse, so only the prod Config member is declared: %v", ciproto.Filename, err))
	}
	names := make([]string, 0, len(document.Envs))
	for name := range document.Envs {
		names = append(names, name)
	}
	slices.Sort(names)
	var others []string
	for _, name := range names {
		environment := configEnvironment(name)
		if environment == AuthoredConfigEnvironment {
			continue
		}
		selects, unresolved := environmentSelects(document.Envs[name], project, workspace)
		if !selects {
			continue
		}
		if reason := reservedEnvironment(environment); reason != "" {
			notes = append(notes, fmt.Sprintf("%s environment %q selects %s but gets no Config member: %s", ciproto.Filename, name, project.Path, reason))
			continue
		}
		for _, selector := range unresolved {
			notes = append(notes, fmt.Sprintf("%s environment %q selector %q is not resolved by the Cloud extension, so %s gets a %s Config member; select the workload by its project id, such as \"/%s\", to declare it exactly",
				ciproto.Filename, name, selector, project.Path, environment, logicalPath(project.Path)))
		}
		if !slices.Contains(others, environment) {
			others = append(others, environment)
		}
	}
	slices.Sort(others)
	return append([]string{AuthoredConfigEnvironment}, others...), notes
}

// configEnvironment is the environment a name of putnami.ci.json, --env or the
// Cloud link names, in the form Putnami Cloud reads it: an alias, such as
// production, and any spelling of prod are their canonical name
// (protocfg.CanonicalEnvironment). Another name is kept as written, so
// reservedEnvironment still refuses one that is not canonical.
func configEnvironment(name string) string {
	canonical := protocfg.CanonicalEnvironment(name)
	if canonical == AuthoredConfigEnvironment || canonical != strings.ToLower(strings.TrimSpace(name)) {
		return canonical
	}
	return name
}

// aliasValuesFileNotes reports each values file of the project in projectDir
// that is named after an environment alias, such as conf/.env.production.yaml:
// no Config member reads it, since the alias names its canonical environment.
// A runtime that reads its files by that name, as the TypeScript runtime of an
// image does, still reads it, so the note says what is not published and
// where the member's values go. A note names each file under projectPath, the
// project's workspace-relative path.
func aliasValuesFileNotes(projectDir, projectPath string) []string {
	aliases := protocfg.EnvironmentAliases()
	names := make([]string, 0, len(aliases))
	for alias := range aliases {
		names = append(names, alias)
	}
	slices.Sort(names)
	var notes []string
	for _, alias := range names {
		canonical := aliases[alias]
		for _, prefix := range []string{"env.", ".env."} {
			file := path.Join(projectPath, "conf", prefix+alias+".yaml")
			if _, err := os.Stat(filepath.Join(projectDir, "conf", prefix+alias+".yaml")); err != nil {
				continue
			}
			notes = append(notes, fmt.Sprintf("%s is not published in a Config member: Putnami Cloud reads the %s environment as %s, whose member reads %s; write there the values the deploy reads from Config",
				file, alias, canonical, path.Join(projectPath, "conf", prefix+canonical+".yaml")))
		}
	}
	return notes
}

// reservedEnvironment says why an environment name names no Config member,
// or "". local is the name of the machine-local overrides, .env.local.yaml.
// A config segment could make two members share a coordinate: project a in
// environment b-config and project a-config-b in prod would both publish
// a-config-b-config.
func reservedEnvironment(name string) string {
	switch {
	case name == "local":
		return "local is reserved for the machine-local overrides of conf/.env.local.yaml"
	case slices.Contains(strings.Split(name, "-"), "config"):
		return "a name with a config segment could give two projects the same Config coordinate; rename the environment"
	case !nativeConfigPart.MatchString(name):
		return "the name is not one canonical native path segment"
	}
	return ""
}

// WorkspaceTargets holds the bare words the workspace gives a meaning other
// than a project name: the projectAliases and groups keys of
// putnami.workspace.json and of every putnami.json, which is where the CLI's
// scope index reads them (wsproto.ScanAllScopes). It walks the workspace once,
// on the first bare-word target any selector checks, and answers every later
// check from that walk.
type WorkspaceTargets struct {
	root    string
	targets map[string]bool
}

// NewWorkspaceTargets returns the targets of the workspace at root, read on
// first use.
func NewWorkspaceTargets(root string) *WorkspaceTargets {
	return &WorkspaceTargets{root: root}
}

func (w *WorkspaceTargets) has(word string) bool {
	if w.targets == nil {
		w.targets = readWorkspaceTargets(w.root)
	}
	return w.targets[word]
}

// workspaceTargetSkips are directories no scope configuration lives in.
var workspaceTargetSkips = map[string]bool{"node_modules": true, "vendor": true, "dist": true, "target": true, "venv": true}

func readWorkspaceTargets(workspaceRoot string) map[string]bool {
	targets := map[string]bool{}
	collect := func(file string) {
		data, err := os.ReadFile(file)
		if err != nil {
			return
		}
		var config struct {
			ProjectAliases map[string]json.RawMessage `json:"projectAliases"`
			Groups         map[string]json.RawMessage `json:"groups"`
		}
		if json.Unmarshal(data, &config) != nil {
			return
		}
		for name := range config.ProjectAliases {
			targets[name] = true
		}
		for name := range config.Groups {
			targets[name] = true
		}
	}
	collect(filepath.Join(workspaceRoot, wsproto.WorkspaceConfigFilename))
	_ = filepath.WalkDir(workspaceRoot, func(file string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if file != workspaceRoot && (strings.HasPrefix(entry.Name(), ".") || workspaceTargetSkips[entry.Name()]) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == wsproto.ConfigFilename {
			collect(file)
		}
		return nil
	})
	return targets
}

// environmentSelects reports whether an environment selects the project:
// exactly, or because a selector depends on what the extension cannot read,
// which it then lists.
func environmentSelects(environment ciproto.Environment, project ConfigProject, workspace *WorkspaceTargets) (bool, []string) {
	if len(environment.Workloads) == 0 {
		return true, nil
	}
	var unresolved []string
	for _, rule := range environment.Workloads {
		for _, selector := range rule.Select {
			switch selectorSelects(selector, project, workspace) {
			case selectionYes:
				return true, nil
			case selectionUnknown:
				if !slices.Contains(unresolved, selector) {
					unresolved = append(unresolved, selector)
				}
			}
		}
	}
	return len(unresolved) > 0, unresolved
}

type selection int

const (
	selectionNo selection = iota
	selectionYes
	selectionUnknown
)

// selectorSelects follows the CLI's selector grammar (wsproto.ParseSelector,
// then workspace.ResolveTarget) as far as the project alone answers it.
func selectorSelects(raw string, project ConfigProject, workspace *WorkspaceTargets) selection {
	selector, err := wsproto.ParseSelector(raw)
	if err != nil {
		return selectionNo
	}
	switch selector.Kind {
	case wsproto.SelectorTag:
		// The CLI trims each declared tag before it compares.
		if slices.ContainsFunc(project.Tags, func(tag string) bool { return strings.TrimSpace(tag) == selector.Value }) {
			return selectionYes
		}
		if project.Tags != nil {
			// putnami.json declares the project's tags: the CLI uses them
			// exactly.
			return selectionNo
		}
		// Without the key, the CLI reads the tags of the language providers
		// and of the project's scope, which the extension does not see.
		return selectionUnknown
	case wsproto.SelectorGroup, wsproto.SelectorScope:
		return selectionUnknown
	}
	// A union of targets, each one either included or, with a leading -,
	// subtracted: the project is selected when an included target selects it
	// and no subtracted one does.
	included, excluded := selectionNo, selectionNo
	for _, part := range strings.Split(selector.Value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, "-") {
			excluded = either(excluded, targetSelects(strings.TrimSpace(strings.TrimPrefix(part, "-")), project, workspace))
			continue
		}
		included = either(included, targetSelects(part, project, workspace))
	}
	switch {
	case included == selectionNo || excluded == selectionYes:
		return selectionNo
	case included == selectionYes && excluded == selectionNo:
		return selectionYes
	}
	return selectionUnknown
}

// either combines two answers for "one of them selects": yes wins, then
// unknown.
func either(first, second selection) selection {
	if first == selectionYes || second == selectionYes {
		return selectionYes
	}
	if first == selectionUnknown || second == selectionUnknown {
		return selectionUnknown
	}
	return selectionNo
}

// targetSelects answers one target of a project selector, the way
// workspace.ResolveTarget resolves it: a project id or an id pattern, a
// relative path, an alias or a group, then a name, a path or a basename.
func targetSelects(target string, project ConfigProject, workspace *WorkspaceTargets) selection {
	id := wsproto.ProjectIDFromPath(project.Path)
	switch {
	case target == "." || strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../"):
		// The CLI resolves a relative path from the workspace root, the
		// directory it resolves deploy selectors in.
		return relativeSelects(target, project.Path)
	case strings.HasPrefix(target, "/") || strings.HasPrefix(target, ".../"):
		if idMatches(id, target) {
			return selectionYes
		}
		return selectionNo
	}
	name := strings.TrimSuffix(target, "/")
	if name == project.Path || (project.Path != "" && name == path.Base(project.Path)) || (project.Name != "" && name == project.Name) {
		if workspace.has(target) {
			// An alias or a group of the same name wins in the CLI.
			return selectionUnknown
		}
		return selectionYes
	}
	if workspace.has(target) || project.Name == "" {
		// An alias or a group needs the workspace graph; without a
		// putnami.json name, the CLI names the project from a language
		// provider's manifest.
		return selectionUnknown
	}
	return selectionNo
}

// relativeSelects resolves "." and a "./" or "../" path from the workspace
// root, on the physical project path, with a trailing "/..." for every
// project under it.
func relativeSelects(target, projectPath string) selection {
	wildcard := strings.HasSuffix(target, "/...")
	base := path.Clean(strings.TrimSuffix(target, "/..."))
	if base == ".." || strings.HasPrefix(base, "../") {
		// A path that climbs out of the root can come back into the
		// workspace through its own directory name, which this function
		// does not read.
		return selectionUnknown
	}
	if base == "." {
		base = ""
	}
	switch {
	case projectPath == base:
		return selectionYes
	case wildcard && (base == "" || strings.HasPrefix(projectPath, base+"/")):
		return selectionYes
	}
	return selectionNo
}

// idMatches mirrors the CLI's project id patterns: an exact id, "/path/..."
// for a prefix, ".../name" for a suffix and ".../infix/..." for an infix.
func idMatches(id, pattern string) bool {
	prefixWild := strings.HasPrefix(pattern, ".../")
	suffixWild := strings.HasSuffix(pattern, "/...")
	switch {
	case prefixWild && suffixWild:
		return len(pattern) > 8 && strings.Contains(id, "/"+pattern[4:len(pattern)-4]+"/")
	case prefixWild:
		return strings.HasSuffix(id, "/"+pattern[4:])
	case suffixWild:
		prefix := strings.TrimSuffix(pattern, "...")
		return strings.HasPrefix(id, prefix) || id+"/" == prefix
	}
	return id == pattern
}

func logicalPath(projectPath string) string {
	return strings.TrimPrefix(wsproto.ProjectIDFromPath(projectPath), "/")
}

// AuthoredConfigEnvironmentCoordinate is the Put coordinate of a project's
// Config member for one environment: the prod member keeps
// AuthoredConfigCoordinate, <namespace>/<project>-config, and another
// environment's is <namespace>/<project>-config-<env>. An environment that
// reservedEnvironment refuses has none, which keeps every coordinate unique.
// An alias names its canonical environment's member: production is prod.
func AuthoredConfigEnvironmentCoordinate(namespace, project, environment string) (string, error) {
	environment = configEnvironment(environment)
	coordinate, err := AuthoredConfigCoordinate(namespace, project)
	if err != nil || environment == AuthoredConfigEnvironment {
		return coordinate, err
	}
	if reason := reservedEnvironment(environment); reason != "" {
		return "", fmt.Errorf("Config environment %q has no member: %s", environment, reason)
	}
	if !nativeConfigPart.MatchString(strings.TrimPrefix(coordinate, namespace+"/") + "-" + environment) {
		return "", fmt.Errorf("Config environment %q does not map to a native Put package", environment)
	}
	return coordinate + "-" + environment, nil
}

// configProjectAt reads the project the Config member belongs to: its
// physical workspace-relative path, its putnami.json name and tags.
func configProjectAt(workspaceRoot, project string) (ConfigProject, error) {
	dir, err := clicore.FindAppDir(workspaceRoot, project)
	if err != nil {
		return ConfigProject{}, err
	}
	resolvedRoot := workspaceRoot
	if evaluated, err := filepath.EvalSymlinks(workspaceRoot); err == nil {
		resolvedRoot = evaluated
	}
	relative, err := filepath.Rel(resolvedRoot, dir)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return ConfigProject{}, clicore.NewError("Config project is outside the workspace", clicore.ExitUsage)
	}
	if relative == "." {
		relative = ""
	}
	data, err := os.ReadFile(filepath.Join(dir, "putnami.json"))
	if err != nil {
		return ConfigProject{}, fmt.Errorf("read %s manifest: %w", project, err)
	}
	var manifest struct {
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return ConfigProject{}, fmt.Errorf("parse %s manifest: %w", project, err)
	}
	return ConfigProject{Path: filepath.ToSlash(relative), Name: manifest.Name, Tags: manifest.Tags}, nil
}
