package next

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/tooling/observe/detect/nodeworkspace"
)

// AppsDir is the directory a root app moves under: the workspace root is never
// a project, so an app there becomes one once it lives in apps/<name>.
const AppsDir = "apps"

// repositoryFiles are the root entries that stay at the workspace root when a
// root app moves: the repository's own files, its CI and editor settings, the
// toolchain pins, the package manager's workspace files, and what Putnami and
// the agent hosts write there.
var repositoryFiles = []string{
	".git", ".gitignore", ".gitattributes", ".gitmodules", ".github", ".gitlab", ".gitlab-ci.yml",
	".circleci", ".buildkite", ".travis.yml", "azure-pipelines.yml", "bitbucket-pipelines.yml", "Jenkinsfile",
	".vscode", ".idea", ".editorconfig", ".devcontainer", ".husky", ".mailmap", ".git-blame-ignore-revs",
	"CODEOWNERS", "renovate.json", "renovate.json5", ".renovaterc", ".renovaterc.json", ".renovaterc.json5", ".changeset",
	".pre-commit-config.yaml", "lefthook.yml", "lefthook.yaml", "lefthook.toml", "lefthook.json",
	".lefthook.yml", ".lefthook.yaml", ".lefthook.toml", ".lefthook.json",
	"lefthook-local.yml", "lefthook-local.yaml", ".lefthook-local.yml", ".lefthook-local.yaml", "patches",
	".tool-versions", "mise.toml", ".mise.toml", ".nvmrc", ".node-version",
	".putnami", ".gen", "node_modules", "putnamiw", "decisions", migrationDir,
	".agents", ".claude", ".codex", ".cursor", ".mcp.json", "AGENTS.md", "CLAUDE.md",
	"pnpm-workspace.yaml", ".npmrc", ".yarnrc", ".yarnrc.yml", ".yarn", ".pnp.cjs", ".pnp.loader.mjs", "bunfig.toml",
	"README.md", "LICENSE", "LICENSE.md", "CHANGELOG.md", "CONTRIBUTING.md", "SECURITY.md", "CODE_OF_CONDUCT.md",
}

// migrationDir is the folder of the migration's notes, kept at the root and
// named in the report, since an app may hold a folder of that name too.
const migrationDir = "migration"

// rootFields are the package.json members a workspace root's package.json
// carries, the module type its suites were written for included: they are copied to the new root package.json. The app's
// package.json keeps them, which its package manager ignores below the root;
// under Yarn it only gains a version, which Yarn classic requires of a member.
var rootFields = []string{"type", "packageManager", "engines", "overrides", "resolutions", "pnpm"}

// Move is one root entry a root app's move renames.
type Move struct{ From, To string }

// RootMove is the move of the app at the workspace root under apps/<name>.
type RootMove struct {
	// Dir is the app's new workspace-relative directory.
	Dir string
	// Moves are the root entries it renames, sorted.
	Moves []Move
	// Manager is the app's package manager, whose install the move asks for.
	Manager string
	// PNPMPackages reports whether pnpm-workspace.yaml lists packages
	// already: the app is added to that list unless a pattern holds it.
	PNPMPackages bool
	// Members are the other packages of that pnpm workspace, which stay.
	Members []string
	// Kept are the root entries kept as not the app's, such as migration/.
	Kept []string
	// E2ESuite are the root entries of the end-to-end suite, which stay.
	E2ESuite []string
	// E2EMoves are the suites that leave a root folder the app takes, each
	// for a root folder of its own, renamed before the app moves.
	E2EMoves []Move
	// E2EEdits are the suite files whose relative paths into what moves are
	// rewritten, at their place once moved, with their new bytes.
	E2EEdits []FileEdit
	// E2EEnv are the root .env files the suite reads, which stay at the root
	// and which the app gets a copy of.
	E2EEnv []string
	// AppEdits are the files of the app whose paths into a folder of a
	// workspace package that stays are rewritten, at their place once moved,
	// with their new bytes.
	AppEdits []FileEdit
	// NamingRoot are the files that stay at the root and name a folder the
	// app takes, and NamingApp the app's files that still name a folder of a
	// workspace package that stays, both where they lie once moved.
	NamingRoot, NamingApp []string
	// E2EScripts are the scripts that run the suite, which move to the root
	// package.json.
	E2EScripts []string
	// E2EForwarded are the app's other scripts, which the root package.json
	// runs in the app.
	E2EForwarded []string
	// E2EDependencies are the packages the suite needs at the root, with
	// their versions.
	E2EDependencies map[string]any
	// E2EReferences are the files the suite may read that leave with the
	// app: the relative paths its config names, and the .env files.
	E2EReferences []string
	// Shared are the tool configs that move with the app which the other
	// packages of the workspace may have read from the root.
	Shared []string
}

// PlanRootMove answers the move of the app at the workspace root, or ok false
// when the root holds no Next.js app with a build, lint or test script. The
// app moves under apps/<name>, name being its package name without a scope,
// else the root directory's name. Every root entry goes with it but the
// repository's own files, the lockfiles, Putnami's files (putnami.* and the
// others repositoryFiles names, such as the migration/ folder of the
// migration's notes) and the directories that hold a package or a project of
// their own. A root app that is also the root of a pnpm workspace moves the
// same way: its members stay where they are, and the packages of
// pnpm-workspace.yaml list the app. A root app that is the root of an npm or
// Yarn workspace is not moved: its package.json, which lists the members,
// would go with it.
func PlanRootMove(root string) (RootMove, bool, error) {
	app, ok, err := ReadApp(root, wsproto.ProbeRootPath)
	if err != nil || !ok || len(app.Scripts) == 0 {
		return RootMove{}, false, err
	}
	pnpmFile, _ := os.ReadFile(filepath.Join(root, nodeworkspace.PNPMWorkspace)) //nolint:gosec // the workspace's own pnpm-workspace.yaml
	pnpmText := strings.TrimPrefix(string(pnpmFile), "\ufeff")
	pnpmPackages := pnpmPackagesKey.MatchString(pnpmText)
	if pnpmPackages {
		if _, _, ok := pnpmPackagesEnd(pnpmText); !ok {
			return RootMove{}, false, errors.New("the Next.js app at the workspace root is the root of a pnpm workspace whose packages in pnpm-workspace.yaml are not a block list, which the move does not edit: move the app under a directory of its own by hand, list it under packages, then run putnami projects sync")
		}
	} else if ws, isWorkspace, _ := nodeworkspace.Read(root); isWorkspace {
		return RootMove{}, false, fmt.Errorf("the Next.js app at the workspace root is also the root of a %s workspace (%s), so moving it would move its members inside it: move the app under a directory of its own by hand, then run putnami projects sync", ws.Manager, ws.Source)
	}
	name := directoryName(app.Name)
	if name == "" {
		name = directoryName(filepath.Base(root))
	}
	if name == "" {
		name = "web"
	}
	dir := path.Join(AppsDir, name)
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(dir))); err == nil {
		return RootMove{}, false, fmt.Errorf("the Next.js app at the workspace root moves to %s, which exists: move it by hand, then run putnami projects sync", dir)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return RootMove{}, false, err
	}
	move := RootMove{Dir: dir, Manager: PackageManager(root), PNPMPackages: pnpmPackages}
	if pnpmPackages {
		// A pnpm-workspace.yaml that lists packages makes a pnpm workspace,
		// whatever lockfile it holds yet.
		move.Manager = ManagerPNPM
	} else if _, ok := pnpmInsertAt(pnpmText); move.Manager == ManagerPNPM && !ok {
		return RootMove{}, false, errors.New("the Next.js app at the workspace root cannot be listed in pnpm-workspace.yaml, whose form the move does not edit (a directive, a flow mapping or a tagged document): move the app under a directory of its own by hand, list it under packages, then run putnami projects sync")
	}
	if pnpmPackages {
		move.Members = workspaceMembers(root)
	}
	if err := move.planE2E(root, entries); err != nil {
		return RootMove{}, false, err
	}
	move.E2EEnv = suiteEnvFiles(root, move.suiteSources(), entries)
	for _, e := range entries {
		if slices.Contains(move.E2ESuite, e.Name()) || slices.Contains(move.E2EEnv, e.Name()) {
			continue
		}
		if e.Name() == migrationDir {
			move.Kept = append(move.Kept, migrationDir)
		}
		if keepsAtRoot(e.Name()) || holdsOwnPackage(root, e) {
			continue
		}
		if len(move.Members) > 0 && sharedConfig(e.Name()) {
			move.Shared = append(move.Shared, e.Name())
		}
		move.Moves = append(move.Moves, Move{From: e.Name(), To: path.Join(dir, e.Name())})
	}
	sort.Slice(move.Moves, func(i, j int) bool { return move.Moves[i].From < move.Moves[j].From })
	move.E2EReferences = move.movedReferences(root)
	if move.E2EEdits, err = move.suiteEdits(root); err != nil {
		return RootMove{}, false, err
	}
	if move.AppEdits, err = move.appEdits(root); err != nil {
		return RootMove{}, false, err
	}
	move.NamingRoot, move.NamingApp = move.namingFiles(root), move.stillNaming(root)
	if pnpmPackages {
		if err := move.checkMembers(root); err != nil {
			return RootMove{}, false, err
		}
	}
	return move, true, nil
}

// tsconfigExtends matches the extends member of a tsconfig, a string or a
// list of strings; a tsconfig may hold comments, so it is not parsed as JSON.
var tsconfigExtends = regexp.MustCompile(`"extends"\s*:\s*("[^"]*"|\[[^\]]*\])`)

// quoted matches a JSON string.
var quoted = regexp.MustCompile(`"([^"]*)"`)

// sharedConfigs are the root tool configs the packages of a pnpm workspace
// may share with a root app: the linters and formatters, which search upward
// from the file they check, Turborepo's, which lives at the root, and a
// TypeScript base. They move with the app, which reads them relative to its
// own directory, and the report names them, so the packages get their own.
var sharedConfigs = regexp.MustCompile(`^(eslint\.config\.[cm]?[jt]s|\.eslintrc(\.(js|cjs|json|ya?ml))?|\.eslintignore|\.prettierrc(\.(json5?|ya?ml|toml|[cm]?js|ts))?|prettier\.config\.[cm]?[jt]s|\.prettierignore|biome\.jsonc?|turbo\.json|tsconfig\.base\.json|\.stylelintrc(\.(json|ya?ml|[cm]?js))?|stylelint\.config\.[cm]?[jt]s)$`)

// sharedConfig reports whether a root entry is a shared tool config.
func sharedConfig(name string) bool {
	return sharedConfigs.MatchString(name)
}

// workspaceMembers are the packages of the workspace at root but the root
// itself.
func workspaceMembers(root string) []string {
	ws, _, _ := nodeworkspace.Read(root)
	var members []string
	for _, member := range ws.Members {
		if member != "." && member != "" {
			members = append(members, member)
		}
	}
	return members
}

// checkMembers refuses the move when a tsconfig at the root of a package of
// the workspace extends a root file the move takes, which would leave the
// package without its base.
func (m RootMove) checkMembers(root string) error {
	moved := map[string]bool{}
	for _, mv := range m.Moves {
		moved[mv.From] = true
	}
	for _, member := range m.Members {
		configs, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(member), "tsconfig*.json"))
		for _, config := range configs {
			data, err := os.ReadFile(config) //nolint:gosec // a tsconfig of the workspace
			if err != nil {
				continue
			}
			for _, found := range tsconfigExtends.FindAllStringSubmatch(string(data), -1) {
				for _, ref := range quoted.FindAllStringSubmatch(found[1], -1) {
					if !strings.HasPrefix(ref[1], ".") {
						continue
					}
					first, _, _ := strings.Cut(path.Clean(path.Join(member, ref[1])), "/")
					// TypeScript resolves an extends without an extension
					// to its .json file.
					if !moved[first] && moved[first+".json"] {
						first += ".json"
					}
					if moved[first] {
						rel := path.Join(member, filepath.Base(config))
						return fmt.Errorf("the Next.js app at the workspace root takes %s with it to %s, which %s extends: move the options they share to a package of the workspace, such as packages/tsconfig with a package.json and a tsconfig.json, which stays where it is, and extend it from both, or move the app by hand; then run putnami projects sync", first, m.Dir, rel)
					}
				}
			}
		}
	}
	return nil
}

// keepsAtRoot reports whether a root entry stays at the root.
func keepsAtRoot(name string) bool {
	return slices.Contains(repositoryFiles, name) || slices.Contains(lockfiles, name) ||
		strings.HasPrefix(name, "putnami.") || name == AppsDir
}

// holdsOwnPackage reports whether a root entry is a directory that holds a
// package.json, a putnami.json or a putnami.extension.json at any depth:
// another package, a project or a local extension of the workspace, which
// stays where it is.
func holdsOwnPackage(root string, e os.DirEntry) bool {
	if !e.IsDir() {
		return false
	}
	found := false
	_ = filepath.WalkDir(filepath.Join(root, e.Name()), func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".next") {
			return filepath.SkipDir
		}
		if !d.IsDir() && (d.Name() == nodeworkspace.PackageJSON || d.Name() == wsproto.ConfigFilename || d.Name() == "putnami.extension.json") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

var nonName = regexp.MustCompile(`[^a-z0-9._-]+`)

// directoryName is a package or directory name made a directory name: no
// scope, lower case, other characters replaced by a dash.
func directoryName(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return strings.Trim(nonName.ReplaceAllString(strings.ToLower(name), "-"), "-.")
}

// Apply renames each entry of the move, gives the app's .gitignore the
// patterns the root one anchors at the root, which would no longer reach it,
// copies the .env files the suite reads into the app, and writes a
// root package.json with the members a workspace root carries and the app as
// the workspace's member: its workspaces, or the packages of
// pnpm-workspace.yaml under pnpm. A failure puts back what it moved.
func (m RootMove) Apply(root string) (err error) {
	appDir := filepath.Join(root, filepath.FromSlash(m.Dir))
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	var done []Move
	// edited are the bytes of each file before its rewrite, by its
	// place once moved.
	edited := map[string][]byte{}
	// envCopies are the .env copies written into the app, and ignoreWritten
	// reports a write of the app's .gitignore, which held ignoreBefore.
	var envCopies []string
	var ignoreWritten bool
	var ignoreBefore []byte
	pnpmFile := filepath.Join(root, nodeworkspace.PNPMWorkspace)
	pnpmBefore, pnpmErr := os.ReadFile(pnpmFile) //nolint:gosec // the workspace's own pnpm-workspace.yaml
	defer func() {
		if err == nil {
			return
		}
		for file, data := range edited {
			_ = os.WriteFile(filepath.Join(root, filepath.FromSlash(file)), data, 0o644) //nolint:gosec // a file of the app's own suite
		}
		for _, copied := range envCopies {
			_ = os.Remove(copied)
		}
		if ignoreWritten && ignoreBefore != nil {
			_ = os.WriteFile(filepath.Join(appDir, ".gitignore"), ignoreBefore, 0o644) //nolint:gosec // a public repository file
		} else if ignoreWritten {
			_ = os.Remove(filepath.Join(appDir, ".gitignore"))
		}
		if pnpmErr == nil {
			_ = os.WriteFile(pnpmFile, pnpmBefore, 0o644) //nolint:gosec // a public workspace file
		} else {
			_ = os.Remove(pnpmFile)
		}
		for i := len(done) - 1; i >= 0; i-- {
			_ = os.Rename(filepath.Join(root, filepath.FromSlash(done[i].To)), filepath.Join(root, filepath.FromSlash(done[i].From)))
		}
		_ = os.Remove(appDir)
		_ = os.Remove(filepath.Join(root, AppsDir))
	}()
	// A suite leaves the folder the app takes before the app moves.
	for _, mv := range append(slices.Clone(m.E2EMoves), m.Moves...) {
		if err := os.Rename(filepath.Join(root, filepath.FromSlash(mv.From)), filepath.Join(root, filepath.FromSlash(mv.To))); err != nil {
			return fmt.Errorf("move %s to %s: %w", mv.From, mv.To, err)
		}
		done = append(done, mv)
	}
	for _, edit := range append(slices.Clone(m.E2EEdits), m.AppEdits...) {
		file := filepath.Join(root, filepath.FromSlash(edit.Path))
		before, err := os.ReadFile(file) //nolint:gosec // a file of the app or its suite
		if err != nil {
			return err
		}
		edited[edit.Path] = before
		if err := os.WriteFile(file, edit.Data, 0o644); err != nil { //nolint:gosec // a file of the app or its suite
			return err
		}
	}
	if ignoreWritten, ignoreBefore, err = m.writeAnchoredIgnore(root, appDir); err != nil {
		return err
	}
	if envCopies, err = copyEnvFiles(root, appDir, m.E2EEnv); err != nil {
		return err
	}
	return m.writeRootPackage(root, appDir, edited[path.Join(m.Dir, nodeworkspace.PackageJSON)])
}

// writeRootPackage writes the root package.json: a private workspace root
// with the members of the app's package.json a workspace root carries, and
// the app as its member. Under pnpm the member goes in pnpm-workspace.yaml:
// in a new packages list, or at the end of the list it holds when no pattern
// of that list holds the app yet. original is the app's package.json before its
// paths were rewritten, nil when none was: a path of a member the root takes
// starts at the root, as it did.
func (m RootMove) writeRootPackage(root, appDir string, original []byte) error {
	app, err := readRaw(filepath.Join(appDir, nodeworkspace.PackageJSON))
	if err != nil {
		return err
	}
	before := app
	if original != nil {
		before = nil
		if err := json.Unmarshal(original, &before); err != nil {
			return err
		}
	}
	pkg := map[string]any{"name": path.Base(m.Dir) + "-workspace", "private": true}
	for _, field := range rootFields {
		if value, ok := before[field]; ok {
			pkg[field] = value
		}
	}
	// The packages that stay ran the tools of the root devDependencies, which
	// pnpm puts on their scripts' PATH: the new root keeps them.
	if value, ok := before["devDependencies"]; ok && len(m.Members) > 0 {
		pkg["devDependencies"] = value
	}
	if len(m.E2ESuite) > 0 {
		m.addE2EToRoot(pkg, app)
	}
	switch m.Manager {
	case ManagerPNPM:
		file := filepath.Join(root, nodeworkspace.PNPMWorkspace)
		if m.PNPMPackages {
			if err := appendPNPMPackage(root, file, m.Dir); err != nil {
				return err
			}
			break
		}
		if err := addPNPMPackages(file, m.Dir); err != nil {
			return err
		}
	default:
		pkg["workspaces"] = []string{m.Dir}
	}
	if err := writeJSON(filepath.Join(root, nodeworkspace.PackageJSON), pkg); err != nil {
		return err
	}
	// The app's package.json is written last, once, so a failure leaves it
	// as it was: the end-to-end scripts leave it, and under Yarn, which
	// ignores a member without a version, it gains one.
	_, hasVersion := app["version"]
	addsVersion := m.Manager == ManagerYarn && !hasVersion
	if len(m.E2EScripts) == 0 && !addsVersion {
		return nil
	}
	file := filepath.Join(appDir, nodeworkspace.PackageJSON)
	data, err := os.ReadFile(file) //nolint:gosec // the app's own package.json
	if err != nil {
		return err
	}
	text, err := removeScripts(string(data), m.E2EScripts)
	if err != nil {
		return err
	}
	if addsVersion {
		if text, err = addVersion(text); err != nil {
			return err
		}
	}
	return os.WriteFile(file, []byte(text), 0o644) //nolint:gosec // a package.json is public
}

// addPNPMPackages adds a packages list that names dir to pnpm-workspace.yaml,
// creating the file when there is none, where pnpmInsertAt says.
// PlanRootMove has checked that the file declares no packages and that the
// list has a place.
func addPNPMPackages(file, dir string) error {
	data, err := os.ReadFile(file) //nolint:gosec // the workspace's own pnpm-workspace.yaml
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	at, ok := pnpmInsertAt(text)
	if !ok {
		return fmt.Errorf("%s: no place for a packages list", file)
	}
	return os.WriteFile(file, []byte(text[:at]+"packages:\n  - "+dir+"\n"+text[at:]), 0o644) //nolint:gosec // a public workspace file
}

// appendPNPMPackage adds dir at the end of the packages list of
// pnpm-workspace.yaml, keeping every other byte, unless a pattern of the list
// holds it already, such as ** or apps/*.
func appendPNPMPackage(root, file, dir string) (err error) {
	if ws, ok, _ := nodeworkspace.Read(root); ok && slices.Contains(ws.Members, dir) {
		return nil
	}
	defer func() {
		if err != nil {
			return
		}
		// A negated pattern before the new entry, such as !apps/**, may
		// still exclude it.
		if ws, ok, _ := nodeworkspace.Read(root); ok && !slices.Contains(ws.Members, dir) {
			err = fmt.Errorf("a pattern of the packages of pnpm-workspace.yaml excludes %s: list it there by hand, then run putnami projects sync", dir)
		}
	}()
	data, err := os.ReadFile(file) //nolint:gosec // the workspace's own pnpm-workspace.yaml
	if err != nil {
		return err
	}
	text := string(data)
	bom := len(text) - len(strings.TrimPrefix(text, "\ufeff"))
	at, indent, ok := pnpmPackagesEnd(text[bom:])
	if !ok {
		return fmt.Errorf("%s: the packages list is not a block list", file)
	}
	at += bom
	item := indent + "- " + dir + "\n"
	if at > 0 && text[at-1] != '\n' {
		item = "\n" + item
	}
	return os.WriteFile(file, []byte(text[:at]+item+text[at:]), 0o644) //nolint:gosec // a public workspace file
}

// pnpmPackagesLine is the packages key of pnpm-workspace.yaml at the top
// level with no value on its line: the start of a block list.
var pnpmPackagesLine = regexp.MustCompile(`^["']?packages["']?\s*:\s*(#.*)?$`)

// pnpmPackagesEnd answers the byte offset just after the last item of the
// block list under the packages key, and the indent of its items. A key with
// no item answers the end of its line and two spaces. ok is false when no
// packages key at the top level starts a block list, such as a flow list.
func pnpmPackagesEnd(text string) (at int, indent string, ok bool) {
	offset := 0
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		offset += len(line)
		if !pnpmPackagesLine.MatchString(strings.TrimRight(line, "\r\n")) {
			continue
		}
		at, indent = offset, "  "
		itemIndent := -1
		for _, next := range lines[i+1:] {
			trimmed := strings.TrimSpace(next)
			depth := len(next) - len(strings.TrimLeft(next, " "))
			isItem := trimmed == "-" || strings.HasPrefix(trimmed, "- ")
			switch {
			case trimmed == "" || strings.HasPrefix(trimmed, "#"):
			case itemIndent < 0 && isItem:
				itemIndent, indent = depth, next[:depth]
				at = offset + len(next)
			case itemIndent >= 0 && (depth > itemIndent || depth == itemIndent && isItem):
				at = offset + len(next)
			default:
				return at, indent, true
			}
			offset += len(next)
		}
		return at, indent, true
	}
	return 0, "", false
}

// documentMarker is a YAML document start with nothing after it but a
// comment.
var documentMarker = regexp.MustCompile(`^---\s*(#.*)?$`)

// blockKey is a plain or quoted block mapping key at the top level.
var blockKey = regexp.MustCompile(`^["']?[A-Za-z_][\w.-]*["']?\s*:`)

// pnpmInsertAt answers the byte offset where a packages list goes in the text
// of pnpm-workspace.yaml: after its blank and comment lines and a document
// marker, before its first block mapping key, or at the end when the file
// holds nothing else. ok is false for a form the move does not edit: a
// directive, a flow mapping, a tagged document or a second document.
func pnpmInsertAt(text string) (int, bool) {
	offset := 0
	marker := false
	for _, line := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case !marker && documentMarker.MatchString(trimmed):
			marker = true
		case blockKey.MatchString(trimmed) && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t"):
			return offset, true
		default:
			return 0, false
		}
		offset += len(line)
	}
	if len(text) > 0 && !strings.HasSuffix(text, "\n") {
		return 0, false
	}
	return len(text), true
}

// pnpmPackagesKey matches a packages key, quoted or not, at the top level of
// pnpm-workspace.yaml.
var pnpmPackagesKey = regexp.MustCompile(`(?m)^["']?packages["']?\s*:`)

// addVersion gives the text of a package.json a version, after its opening
// brace, keeping every other byte.
func addVersion(text string) (string, error) {
	i := strings.Index(text, "{")
	if i < 0 {
		return "", errors.New("the app's package.json holds no JSON object")
	}
	return text[:i+1] + "\n  \"version\": \"0.0.0\"," + text[i+1:], nil
}

// writeJSON writes a package.json, its keys sorted, with no HTML escaping.
func writeJSON(file string, doc map[string]any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	return os.WriteFile(file, buf.Bytes(), 0o644) //nolint:gosec // a package.json is public
}

func readRaw(file string) (map[string]any, error) {
	data, err := os.ReadFile(file) //nolint:gosec // the app's own package.json
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return doc, nil
}

// AdoptJob is the job name of the task init --from next runs before its
// first sync: it moves an app at the workspace root under apps/<name>.
const AdoptJob = "next-adopt-root"

// Diagnostic codes of the adoption task.
const (
	// CodeAdoptFailed is an adoption task that could not move the root app.
	CodeAdoptFailed = "next.adopt_failed"
	// CodeRootMoved is the move of the root app, reported as a warning so a
	// task that passes still shows it.
	CodeRootMoved = "next.root_moved"
)

// RunAdoptRoot is the job of the adoption task: it moves the Next.js app at
// the workspace root under apps/<name> and reports the move as a warning, or
// with the dryRun parameter reports it and writes nothing. A root that holds
// no app passes with nothing to do.
func RunAdoptRoot(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	lines, err := moveRootApp(ctx.WorkspaceRoot, ctx.Params.Bool("dryRun", false))
	if err != nil {
		emit.DiagnosticWithCode("error", err.Error(), "", 0, 0, CodeAdoptFailed)
		return "FAILED", nil, errors.New(CodeAdoptFailed)
	}
	for _, line := range lines {
		emit.DiagnosticWithCode("warning", line, "", 0, 0, CodeRootMoved)
	}
	return "OK", map[string]any{"moved": len(lines) > 0}, nil
}

// moveRootApp moves the Next.js app at the workspace root under apps/<name>,
// since the workspace root is never a project, and answers what it moved, one
// line, for the adoption task to report. A dry run moves nothing and answers
// what it would move. A root that holds no app answers nothing.
func moveRootApp(root string, dry bool) ([]string, error) {
	move, ok, err := PlanRootMove(root)
	if err != nil || !ok {
		return nil, err
	}
	verb := "would move"
	if !dry {
		if err := move.Apply(root); err != nil {
			return nil, err
		}
		verb = "moved"
	}
	return []string{move.report(verb)}, nil
}

// report is the line the adoption task reports for the move, verb being
// "moved" or "would move".
func (m RootMove) report(verb string) string {
	froms := make([]string, len(m.Moves))
	for i, mv := range m.Moves {
		froms[i] = mv.From
	}
	line := fmt.Sprintf("the Next.js app at the workspace root, which is never a project, %s to %s: %s; then run %s install at the workspace root and commit the move alone", verb, m.Dir, strings.Join(froms, ", "), m.Manager)
	if len(m.Members) > 0 {
		line += fmt.Sprintf("; the workspace's packages stay at the root (%s): pnpm-workspace.yaml lists %s beside them, the root package.json keeps the app's devDependencies for them, and a path of the app that reached one from the root now starts in %s", strings.Join(m.Members, ", "), m.Dir, m.Dir)
	}
	line += m.e2eReport(verb)
	if len(m.NamingRoot) > 0 {
		line += fmt.Sprintf("; these files stay at the root and name a folder the app takes, which now starts in %s: %s", m.Dir, strings.Join(m.NamingRoot, ", "))
	}
	if len(m.AppEdits) > 0 {
		files := make([]string, len(m.AppEdits))
		for i, edit := range m.AppEdits {
			files[i] = edit.Path
		}
		line += fmt.Sprintf("; the paths these files of the app name into a workspace package that stays at the root %s: %s", rewrittenVerb(verb), strings.Join(files, ", "))
	}
	if len(m.NamingApp) > 0 {
		line += fmt.Sprintf("; these files of the app still name a folder of a workspace package, which %s reaches as ../../: edit by hand: %s", m.Dir, strings.Join(m.NamingApp, ", "))
	}
	if len(m.Shared) > 0 {
		line += fmt.Sprintf("; these configs moved with the app, so a package that read them from the root needs its own, or a shared config package: %s", strings.Join(m.Shared, ", "))
	}
	if len(m.Kept) > 0 {
		line += "; kept at the root, as not the app's: " + strings.Join(m.Kept, ", ")
	}
	return line
}
