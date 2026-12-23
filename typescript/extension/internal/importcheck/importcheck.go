// Package importcheck is the `validate` task that holds the boundaries
// between workspace projects: a TypeScript project reads another workspace
// project only through what that project's package.json exports, and only a
// project the project graph or a workspace: specifier of its package.json
// declares. A validate flag, imports, turns the check off.
//
// A project can also hold the folders inside its own src/ to the same idea: with
// the imports-through-index option, a file outside a folder that has an index
// file imports the folder, not a file inside it (folders.go).
//
// Without the check, a bundler that resolves every workspace package from the
// root node_modules lets any file of one project import any file of another,
// and module boundaries hold only by discipline. Each import the check fails
// names the importing file and line, the specifier, and what to change.
//
// The check reads the project's own sources: the walk covers the project
// directory and skips what an install or a build writes (every node_modules,
// and dist, build and coverage at the project root), every file and directory
// whose name starts with "." (.gen, .putnami, .api-application.gen.ts) and
// every nested project: a directory with its own package.json or putnami.json.
// It parses no TypeScript: a small lexer
// skips comments, template literals, regular expressions and the text of
// string literals, so an import written in a comment or a string is not read.
//
// An import that stays on purpose, such as a white-box test of another
// project's internals, carries a reviewed exception on its line, or on a
// comment line of its own just above its statement:
//
//	// putnami:allow-import <reason>
//
// The exception keeps validate green and is reported as a warning, so the
// review stays visible. An exception without a reason is an error.
package importcheck

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	job "go.putnami.dev/protocol/job"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// Diagnostic codes of the kinds of boundary violation.
const (
	// DeepCode is an import of a path another project does not export.
	DeepCode = "import-boundary-deep"
	// UndeclaredCode is an import of a project the importer does not declare.
	UndeclaredCode = "import-boundary-undeclared"
	// RelativeCode is a relative import that reaches into another project.
	RelativeCode = "import-boundary-relative"
	// FolderCode is an import of a file inside a folder that has an index.
	FolderCode = "import-boundary-folder"
)

// phase is the phase the task reports.
const phase = "import-boundaries"

// manifestName is the file that names a package and its public surface.
const manifestName = "package.json"

// Project is one workspace project as the check sees it.
type Project struct {
	// ID is the project's id in the workspace graph.
	ID string
	// Name is the project's Putnami name.
	Name string
	// Dir is the project's absolute directory.
	Dir string
	// Dependencies are the ids of the projects the graph says it depends on.
	Dependencies []string
}

// Violation is one import that crosses a boundary.
type Violation struct {
	// Code is DeepCode, UndeclaredCode, RelativeCode or FolderCode.
	Code string
	// File is the importing file, absolute.
	File string
	// Line is the 1-based line of the import.
	Line int
	// Specifier is the module specifier as written.
	Specifier string
	// Message says what is wrong and how to fix it.
	Message string
	// Allowed is the reason of a reviewed exception, when the import carries
	// one: the check reports it as a warning and does not fail.
	Allowed string
	// MissingReason reports an exception directive written without a reason,
	// which does not allow the import.
	MissingReason bool
}

// Directive marks a reviewed exception, on the import's line or on a comment
// line just above its statement. The rest of the comment is its reason.
const Directive = "putnami:allow-import"

// manifest is what the check reads of a package.json.
type manifest struct {
	Name                 string            `json:"name"`
	Exports              json.RawMessage   `json:"exports"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
}

// pkg is a workspace project that is an npm package.
type pkg struct {
	project Project
	exports json.RawMessage
}

// Run is the task body.
func Run(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	emit.PhaseStart(phase)
	if len(ctx.WorkspaceProjects) == 0 {
		emit.Info("the CLI passed no workspace membership, so no import is checked")
		emit.PhaseEnd(phase, "skipped")
		return "SKIP", nil, nil
	}
	self := absolute(ctx.WorkspaceRoot, ctx.Project.FullPath)
	projects := projectsOf(ctx.WorkspaceRoot, ctx.WorkspaceProjects)
	violations, files, err := Check(self, projects, ctx.Params.Bool(FoldersOption, false))
	if err != nil {
		emit.PhaseEnd(phase, "failed")
		return "FAILED", nil, fmt.Errorf("check the imports of %s: %w", ctx.Project.Name, err)
	}
	failing, allowed := 0, 0
	for _, violation := range reportOrder(violations) {
		file := violation.File
		if rel, relErr := filepath.Rel(ctx.WorkspaceRoot, file); relErr == nil {
			file = filepath.ToSlash(rel)
		}
		switch {
		case violation.Allowed != "":
			allowed++
			emit.DiagnosticWithCode("warning", fmt.Sprintf("%s; allowed: %s", violation.Message, violation.Allowed),
				file, violation.Line, 0, violation.Code)
		case violation.MissingReason:
			failing++
			emit.DiagnosticWithCode("error", fmt.Sprintf("%s; the %s exception needs a reason", violation.Message, Directive),
				file, violation.Line, 0, violation.Code)
		default:
			failing++
			emit.DiagnosticWithCode("error", fmt.Sprintf("%s, or mark a reviewed exception with // %s <reason>", violation.Message, Directive),
				file, violation.Line, 0, violation.Code)
		}
	}
	data := map[string]any{"files": files, "violations": failing, "allowed": allowed}
	if failing > 0 {
		emit.PhaseEnd(phase, "failed")
		return "FAILED", data, fmt.Errorf("%d import%s of %s cross%s a boundary",
			failing, plural(failing), ctx.Project.Name, singularVerb(failing))
	}
	emit.Info(fmt.Sprintf("%d source file%s import other workspace projects only through what they export and declare, with %d reviewed exception%s",
		files, plural(files), allowed, plural(allowed)))
	emit.PhaseEnd(phase, "success")
	return "OK", data, nil
}

// reportOrder puts the imports that fail before the reviewed exceptions,
// each group in file and line order: a report a reader cuts after its first
// lines must still show what fails.
func reportOrder(violations []Violation) []Violation {
	ordered := slices.Clone(violations)
	slices.SortStableFunc(ordered, func(a, b Violation) int {
		aAllowed, bAllowed := a.Allowed != "", b.Allowed != ""
		switch {
		case aAllowed == bAllowed:
			return 0
		case aAllowed:
			return 1
		default:
			return -1
		}
	})
	return ordered
}

// projectsOf maps the workspace membership the CLI passes.
func projectsOf(root string, refs []job.ProjectRef) []Project {
	projects := make([]Project, 0, len(refs))
	for _, ref := range refs {
		projects = append(projects, Project{
			ID:           ref.ID,
			Name:         ref.Name,
			Dir:          absolute(root, ref.FullPath),
			Dependencies: ref.Dependencies,
		})
	}
	return projects
}

// absolute returns path, joined with root when it is relative.
func absolute(root, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(root, path)
}

// Check walks the project at selfDir and returns each import that crosses the
// boundary of another of projects, sorted by file and line, and the number of
// source files it read. With folders, it also returns each import that goes past
// the index of a folder of the project's own src/ (folderViolation).
func Check(selfDir string, projects []Project, folders bool) ([]Violation, int, error) {
	selfDir = filepath.Clean(selfDir)
	var self *Project
	byID := make(map[string]Project, len(projects))
	packages := make(map[string]pkg)
	roots := make(map[string]bool, len(projects))
	for i := range projects {
		project := projects[i]
		project.Dir = filepath.Clean(project.Dir)
		byID[project.ID] = project
		roots[project.Dir] = true
		if project.Dir == selfDir {
			self = &projects[i]
		}
	}
	for _, project := range projects {
		m, ok, err := readManifest(project.Dir)
		if err != nil {
			return nil, 0, err
		}
		if !ok || m.Name == "" || project.Dir == selfDir {
			continue
		}
		// Two projects with one package name cannot both be resolved; the
		// workspace install reports that. Keep the first, in membership order.
		if _, seen := packages[m.Name]; !seen {
			packages[m.Name] = pkg{project: project, exports: m.Exports}
		}
	}

	selfManifest, _, err := readManifest(selfDir)
	if err != nil {
		return nil, 0, err
	}
	declared := declaredNames(selfManifest)
	selfProject := filepath.Base(selfDir)
	if self != nil && self.Name != "" {
		selfProject = self.Name
	}
	if self != nil {
		for _, id := range self.Dependencies {
			dependency, ok := byID[id]
			if !ok {
				continue
			}
			if m, ok, _ := readManifest(dependency.Dir); ok && m.Name != "" {
				declared[m.Name] = true
			}
		}
	}

	var violations []Violation
	files := 0
	walkErr := filepath.WalkDir(selfDir, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return skipDirectory(current, selfDir, entry.Name(), roots)
		}
		// A file whose name starts with "." is generated, as a directory
		// whose name does: .api-application.gen.ts.
		if strings.HasPrefix(entry.Name(), ".") || !isSource(entry.Name()) {
			return nil
		}
		data, err := os.ReadFile(current) //nolint:gosec // a source file under the checked project
		if err != nil {
			return err
		}
		files++
		var lines []string
		for _, imp := range Imports(data) {
			violation, ok := judge(current, imp, selfDir, selfManifest.Name, selfProject, declared, packages, projects)
			if !ok && folders {
				violation, ok = folderViolation(current, imp, selfDir)
			}
			if !ok {
				continue
			}
			if lines == nil {
				lines = strings.Split(string(data), "\n")
			}
			violation.Allowed, violation.MissingReason = exception(lines, imp)
			violations = append(violations, violation)
		}
		return nil
	})
	if walkErr != nil {
		return nil, files, walkErr
	}
	slices.SortStableFunc(violations, func(a, b Violation) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	return violations, files, nil
}

// judge returns the violation one import makes, if any.
func judge(file string, imp Import, selfDir, selfName, selfProject string, declared map[string]bool,
	packages map[string]pkg, projects []Project,
) (Violation, bool) {
	specifier := imp.Specifier
	at := Violation{File: file, Line: imp.Line, Specifier: specifier}
	if isRelative(specifier) {
		target := filepath.Join(filepath.Dir(file), filepath.FromSlash(specifier))
		// The deepest project holding the target owns it: a project nested
		// under this one is another project, and a project this one is nested
		// under does not own this one's files.
		owner := owningProject(target, projects)
		if owner == nil || owner.Dir == selfDir || (within(target, selfDir) && !within(owner.Dir, selfDir)) {
			return Violation{}, false
		}
		at.Code = RelativeCode
		at.Message = fmt.Sprintf("%q reaches into project %s by path; import it by its package name, through what it exports, and declare the dependency",
			specifier, owner.Name)
		return at, true
	}
	name, subpath := splitSpecifier(specifier)
	if name == "" || name == selfName {
		return Violation{}, false
	}
	target, ok := packages[name]
	if !ok {
		return Violation{}, false
	}
	if !declared[name] {
		at.Code = UndeclaredCode
		at.Message = fmt.Sprintf("%q imports workspace project %s, which this project does not declare; link it with a workspace: dependency in its package.json (putnami deps add %s --projects %s)",
			specifier, target.project.Name, name, selfProject)
		return at, true
	}
	if !Exported(target.exports, subpath) {
		at.Code = DeepCode
		at.Message = fmt.Sprintf("%q imports %s, which %s does not export; import what its package.json exports declare%s",
			specifier, subpath, name, exportsHint(target.exports))
		return at, true
	}
	return Violation{}, false
}

// exception reads the reviewed exception of an import: a directive comment on
// any line of its statement, or on the comment line just above it. found
// without a reason reports missing.
func exception(lines []string, imp Import) (reason string, missing bool) {
	first := imp.StartLine
	if first <= 0 || first > imp.Line {
		first = imp.Line
	}
	candidates := make([]string, 0, imp.Line-first+2)
	if first >= 2 {
		if above := strings.TrimSpace(lines[first-2]); strings.HasPrefix(above, "//") {
			candidates = append(candidates, above)
		}
	}
	for line := first; line <= imp.Line && line <= len(lines); line++ {
		candidates = append(candidates, lines[line-1])
	}
	for _, text := range candidates {
		comment := strings.Index(text, "//")
		if comment < 0 {
			continue
		}
		body := strings.TrimSpace(text[comment+2:])
		if !strings.HasPrefix(body, Directive) {
			continue
		}
		rest := body[len(Directive):]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			continue
		}
		if reason := strings.TrimSpace(rest); reason != "" {
			return reason, false
		}
		missing = true
	}
	return "", missing
}

// exportsHint lists the subpaths a package exports, for a failure message.
func exportsHint(exports json.RawMessage) string {
	keys := subpathKeys(exports)
	if len(keys) == 0 {
		return " (it exports only its root; declare \"exports\" to publish more)"
	}
	const shown = 8
	if len(keys) > shown {
		return fmt.Sprintf(" (%s, and %d more)", strings.Join(keys[:shown], ", "), len(keys)-shown)
	}
	return fmt.Sprintf(" (%s)", strings.Join(keys, ", "))
}

// readManifest reads dir/package.json; ok is false when it does not exist.
func readManifest(dir string) (manifest, bool, error) {
	var m manifest
	data, err := os.ReadFile(filepath.Join(dir, manifestName)) //nolint:gosec // a workspace project's manifest
	if err != nil {
		if os.IsNotExist(err) {
			return m, false, nil
		}
		return m, false, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, false, fmt.Errorf("read %s: %w", filepath.Join(dir, manifestName), err)
	}
	return m, true, nil
}

// declaredNames are the package names a manifest links with a workspace:
// specifier in any dependency field. A range that is not workspace: names a
// registry release, not the workspace project, even when the package manager
// happens to link the member.
func declaredNames(m manifest) map[string]bool {
	names := map[string]bool{}
	for _, field := range []map[string]string{m.Dependencies, m.DevDependencies, m.PeerDependencies, m.OptionalDependencies} {
		for name, specifier := range field {
			if strings.HasPrefix(specifier, "workspace:") {
				names[name] = true
			}
		}
	}
	return names
}

// skipDirectory keeps the walk on the project's own committed sources.
func skipDirectory(current, selfDir, name string, roots map[string]bool) error {
	if current == selfDir {
		return nil
	}
	if name == "node_modules" {
		return fs.SkipDir
	}
	// What a build or a test run writes sits at the project root; a source
	// directory named build deeper down is source.
	switch name {
	case "dist", "build", "coverage":
		if filepath.Dir(current) == selfDir {
			return fs.SkipDir
		}
	}
	if strings.HasPrefix(name, ".") || roots[current] {
		return fs.SkipDir
	}
	// A directory with its own package.json or putnami.json is another
	// project, even one the workspace does not list, such as a fixture: the
	// task's inputs stop at nested project roots, and so does the walk.
	for _, marker := range []string{manifestName, "putnami.json"} {
		if info, err := os.Stat(filepath.Join(current, marker)); err == nil && !info.IsDir() {
			return fs.SkipDir
		}
	}
	return nil
}

// sourceExtensions are the files the check reads.
var sourceExtensions = map[string]bool{
	".ts": true, ".tsx": true, ".mts": true, ".cts": true,
	".js": true, ".jsx": true, ".mjs": true, ".cjs": true,
}

// isSource reports whether a file name is a source file the check reads.
func isSource(name string) bool {
	return sourceExtensions[strings.ToLower(filepath.Ext(name))]
}

// isRelative reports whether a specifier is a relative path.
func isRelative(specifier string) bool {
	return specifier == "." || specifier == ".." ||
		strings.HasPrefix(specifier, "./") || strings.HasPrefix(specifier, "../")
}

// within reports whether path is dir or under it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// owningProject is the deepest project whose directory holds path.
func owningProject(path string, projects []Project) *Project {
	var owner *Project
	for i := range projects {
		if !within(path, projects[i].Dir) {
			continue
		}
		if owner == nil || len(projects[i].Dir) > len(owner.Dir) {
			owner = &projects[i]
		}
	}
	return owner
}

// splitSpecifier splits a bare specifier into its package name and the
// subpath it reads, "." for the package root. A specifier that names no
// package (a URL, a node: builtin, an absolute path) gives an empty name.
func splitSpecifier(specifier string) (string, string) {
	if specifier == "" || strings.HasPrefix(specifier, "/") || strings.Contains(specifier, ":") {
		return "", ""
	}
	parts := strings.SplitN(specifier, "/", 3)
	nameParts := 1
	if strings.HasPrefix(specifier, "@") {
		if len(parts) < 2 || parts[1] == "" {
			return "", ""
		}
		nameParts = 2
	}
	name := strings.Join(parts[:nameParts], "/")
	rest := strings.TrimPrefix(specifier, name)
	if rest == "" || rest == "/" {
		return name, "."
	}
	return name, "." + rest
}

// Exported reports whether a package whose package.json declares exports
// exports subpath ("." or "./x"), the way Node resolves a package's exports:
// an exact key, else the matching single-"*" pattern with the longest prefix
// (then the longest key), whose "*" matches at least one character; a target
// of null exports nothing. A package that declares no exports, or exports a
// string, an array or a condition object, exports "." alone: its public
// surface is its entry. An empty exports object exports nothing.
func Exported(exports json.RawMessage, subpath string) bool {
	trimmed := strings.TrimSpace(string(exports))
	if trimmed == "" || trimmed == "null" {
		return subpath == "."
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(exports, &object) == nil && object != nil && len(object) == 0 {
		// An empty object, whatever its whitespace, exports nothing.
		return false
	}
	targets, ok := subpathMap(exports)
	if !ok {
		// A string, an array or a condition object: the root alone.
		return subpath == "."
	}
	if target, ok := targets[subpath]; ok {
		return !isNull(target)
	}
	keys := make([]string, 0, len(targets))
	for key := range targets {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, patternKeyCompare)
	for _, key := range keys {
		prefix, suffix, pattern := strings.Cut(key, "*")
		if !pattern || strings.Contains(suffix, "*") {
			continue
		}
		if strings.HasPrefix(subpath, prefix) && strings.HasSuffix(subpath, suffix) &&
			len(subpath) >= len(key) {
			return !isNull(targets[key])
		}
	}
	return false
}

// patternKeyCompare orders exports keys as Node's PATTERN_KEY_COMPARE does:
// the longer part before "*" first, then the longer key, then the key itself,
// so the order never depends on map iteration.
func patternKeyCompare(a, b string) int {
	baseA, baseB := strings.Index(a, "*"), strings.Index(b, "*")
	if baseA < 0 {
		baseA = len(a)
	}
	if baseB < 0 {
		baseB = len(b)
	}
	if baseA != baseB {
		return baseB - baseA
	}
	if len(a) != len(b) {
		return len(b) - len(a)
	}
	return strings.Compare(a, b)
}

// subpathMap returns the subpath keys of an exports object, when its keys are
// subpaths.
func subpathMap(exports json.RawMessage) (map[string]json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(exports, &object); err != nil || len(object) == 0 {
		return nil, false
	}
	for key := range object {
		if !strings.HasPrefix(key, ".") {
			return nil, false
		}
	}
	return object, true
}

// subpathKeys lists the exported subpaths, sorted, for a message.
func subpathKeys(exports json.RawMessage) []string {
	targets, ok := subpathMap(exports)
	if !ok {
		return nil
	}
	keys := make([]string, 0, len(targets))
	for key, target := range targets {
		if !isNull(target) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// isNull reports whether a JSON value is null.
func isNull(value json.RawMessage) bool {
	return strings.TrimSpace(string(value)) == "null"
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func singularVerb(n int) string {
	if n == 1 {
		return "es"
	}
	return ""
}
