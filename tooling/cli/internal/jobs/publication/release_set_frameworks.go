package publication

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	ciproto "go.putnami.dev/protocol/ci"
	distribution "go.putnami.dev/protocol/distribution"
	"go.putnami.dev/sdk/extension/releaseset"
)

// The framework versions an image member records (protocols/distribution ADR
// 0008): what the project's module graph resolved for each Go module under
// goFrameworkPrefix and each npm package under packageFrameworkScope. A control
// plane compares them against a framework floor before it runs the image.
const (
	goFrameworkPrefix     = "go.putnami.dev/"
	packageFrameworkScope = "@putnami/"
)

// releaseMemberFrameworks reports whether this publication records, on each
// image member it republishes, the framework versions its project resolved.
// The repository opts in through `distribution.memberFrameworks` in
// putnami.ci.json, and the default is OFF for the reason attribution is: the
// release-set provider and its backend refuse a member field they do not know,
// and an extension built before the field refuses a plan whose carried-over
// member records it.
//
// Like the source tree, the frameworks are the publication's: only a
// republished member records the current ones, and an unchanged or reused
// member keeps its record's whether or not the repository opts in.
func releaseMemberFrameworks(policy *ciproto.Distribution) bool {
	return policy != nil && policy.MemberFrameworks
}

// releaseFrameworkProjects returns, keyed by member, the project directory of
// every image member the plan republishes, the members whose frameworks the
// commit records. A reused member is not republished: it keeps its record.
func releaseFrameworkProjects(plan *releaseset.Plan, candidates map[string]*releaseCandidate, root string) map[string]string {
	projects := make(map[string]string)
	for _, member := range plan.SelectedMembers() {
		key := releaseset.MemberKey(member.Ecosystem, member.Coordinate)
		candidate, ok := candidates[key]
		if !ok || candidate.project == nil {
			continue
		}
		if releaseset.KindFor(candidate.ecosystem, candidate.packageStep, candidate.publishStep) != distribution.KindImage {
			continue
		}
		projects[key] = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(candidate.project.Path, "/")))
	}
	return projects
}

// readReleaseFrameworks reads one project's framework versions. Tests replace
// it, since a fixture project carries no installed packages.
var readReleaseFrameworks = readProjectFrameworks

// recordReleaseFrameworks sets the frameworks of every member in projects,
// read when the set is committed: the package tasks have run, so the module
// graph is the one the image was built from. A project whose graph names no
// framework, or more than the protocol admits, records none.
func recordReleaseFrameworks(set *distribution.ReleaseSet, root string, projects map[string]string) {
	for index := range set.Members {
		member := &set.Members[index]
		dir, ok := projects[releaseset.MemberKey(member.Ecosystem, member.Coordinate)]
		if !ok {
			continue
		}
		frameworks := readReleaseFrameworks(root, dir)
		if len(frameworks) == 0 || len(frameworks) > distribution.MaxFrameworksPerMember {
			continue
		}
		member.Frameworks = frameworks
	}
}

// readProjectFrameworks returns the framework versions the project at dir
// resolves, from its go.mod and from the packages its package.json depends on.
// A module or package the workspace builds from source has no published
// version and is left out. It never fails: an unreadable file records nothing.
func readProjectFrameworks(root, dir string) map[string]string {
	frameworks := make(map[string]string)
	for name, version := range goFrameworks(root, dir) {
		frameworks[name] = version
	}
	for name, version := range packageFrameworks(root, dir) {
		frameworks[name] = version
	}
	for name, version := range frameworks {
		if !recordableFramework(name, version) {
			delete(frameworks, name)
		}
	}
	return frameworks
}

// recordableFramework holds an entry to the bounds the protocol validates, so
// a strange module graph drops an entry instead of failing the publication.
func recordableFramework(name, version string) bool {
	control := func(value string) bool { return strings.IndexFunc(value, unicode.IsControl) >= 0 }
	return name != "" && len(name) <= distribution.MaxFrameworkNameBytes && !control(name) &&
		version != "" && len(version) <= distribution.MaxVersionBytes && !control(version)
}

// goFrameworks returns each goFrameworkPrefix module the project's go.mod
// requires, at the version the build selects. Since Go 1.17 a go.mod lists
// every module that provides a package to the build, indirect ones included.
// Under a go.work the build selects, for each module, the highest version any
// module the go.work uses requires, and applies the replace directives of the
// go.work first, then those of the modules it uses. A replace with a version
// records that version; a replace with a local directory, a replace by another
// module, and a module the go.work uses from a directory record nothing.
func goFrameworks(root, dir string) map[string]string {
	file := readGoModFile(dir)
	if file == nil {
		return nil
	}
	modules := []*modfile.File{file}
	var workReplaces []*modfile.Replace
	local := map[string]bool{}
	if work := readGoWorkspace(root, dir); work != nil {
		modules = append(modules, work.modules...)
		workReplaces, local = work.replaces, work.local
	}
	selected := make(map[string]string)
	for _, module := range modules {
		for _, require := range module.Require {
			path, version := require.Mod.Path, require.Mod.Version
			if strings.HasPrefix(path, goFrameworkPrefix) && semver.Compare(version, selected[path]) > 0 {
				selected[path] = version
			}
		}
	}
	frameworks := make(map[string]string)
	for _, require := range file.Require {
		path := require.Mod.Path
		if !strings.HasPrefix(path, goFrameworkPrefix) || local[path] {
			continue
		}
		version, record, matched := goReplace(path, selected[path], workReplaces)
		for _, module := range modules {
			if matched {
				break
			}
			version, record, matched = goReplace(path, selected[path], module.Replace)
		}
		if record {
			frameworks[path] = version
		}
	}
	return frameworks
}

// goReplace applies the replace directive that matches path at version. It
// returns the version to record, whether to record one, and whether a
// directive matched: a directory or another module is not the published
// framework, so it records none.
func goReplace(path, version string, replaces []*modfile.Replace) (string, bool, bool) {
	for _, replace := range replaces {
		if replace.Old.Path != path || (replace.Old.Version != "" && replace.Old.Version != version) {
			continue
		}
		if replace.New.Version == "" || replace.New.Path != path {
			return "", false, true
		}
		return replace.New.Version, true, true
	}
	return version, true, false
}

// goWorkspace is what the go.work governing a project contributes to its
// build: the modules it uses, their paths, and its replace directives.
type goWorkspace struct {
	modules  []*modfile.File
	local    map[string]bool
	replaces []*modfile.Replace
}

// readGoWorkspace reads the go.work that governs dir, the nearest one in dir
// or a parent up to the workspace root. It returns nil when none governs dir
// or when it does not parse.
func readGoWorkspace(root, dir string) *goWorkspace {
	for current := dir; ; current = filepath.Dir(current) {
		path := filepath.Join(current, "go.work")
		if data, err := os.ReadFile(path); err == nil {
			work, err := modfile.ParseWork(path, data, nil)
			if err != nil {
				return nil
			}
			workspace := &goWorkspace{local: make(map[string]bool, len(work.Use)), replaces: work.Replace}
			for _, use := range work.Use {
				usedDir := use.Path
				if !filepath.IsAbs(usedDir) {
					usedDir = filepath.Join(current, filepath.FromSlash(usedDir))
				}
				if module := readGoModFile(usedDir); module != nil && module.Module != nil {
					workspace.modules = append(workspace.modules, module)
					workspace.local[module.Module.Mod.Path] = true
				}
			}
			return workspace
		}
		if !insideRoot(root, current) || current == filepath.Dir(current) {
			return nil
		}
	}
}

// readGoModFile parses the go.mod of dir, nil when it has none or it does not
// parse. Parse, not ParseLax: ParseLax drops the replace directives.
func readGoModFile(dir string) *modfile.File {
	path := filepath.Join(dir, "go.mod")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	file, err := modfile.Parse(path, data, nil)
	if err != nil {
		return nil
	}
	return file
}

// packageManifest is the part of a package.json the framework reader reads.
type packageManifest struct {
	Name                 string            `json:"name"`
	Version              string            `json:"version"`
	Dependencies         map[string]string `json:"dependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
}

func readPackageManifest(dir string) (packageManifest, bool) {
	var manifest packageManifest
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(data, &manifest) != nil {
		return packageManifest{}, false
	}
	return manifest, true
}

// runtimeDependencies returns the packages a manifest needs at run time,
// sorted: dev dependencies are not in the image.
func (manifest packageManifest) runtimeDependencies() []string {
	var names []string
	for _, deps := range []map[string]string{manifest.Dependencies, manifest.OptionalDependencies, manifest.PeerDependencies} {
		for name := range deps {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}

// packageFrameworks returns each packageFrameworkScope package the image of
// the project at dir holds: the packages its package.json needs at run time,
// transitively through every package of any scope, each at the version of
// the copy Node resolution finds, the nearest node_modules from the requiring
// package up. Only an installed copy, whose real path lies under a
// node_modules directory, records its version; a workspace link resolves to
// source the workspace builds and records nothing, but its own dependencies
// are still read. When the image holds two copies of one package, the lower
// version is recorded (lowestPackageVersion).
func packageFrameworks(root, dir string) map[string]string {
	manifest, ok := readPackageManifest(dir)
	if !ok {
		return nil
	}
	type pending struct{ from, name string }
	queue := make([]pending, 0)
	for _, name := range manifest.runtimeDependencies() {
		queue = append(queue, pending{from: dir, name: name})
	}
	versions := make(map[string][]string)
	visited := make(map[string]bool)
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		resolved := resolveInstalledPackage(root, next.from, next.name)
		if resolved == "" || visited[resolved] {
			continue
		}
		visited[resolved] = true
		installed, ok := readPackageManifest(resolved)
		if !ok {
			continue
		}
		// The copy's own name, not the dependency name: an alias such as
		// "client-old": "npm:@putnami/client@0.5.0" installs a framework
		// package under another name, and its copy is visited only once.
		if strings.HasPrefix(installed.Name, packageFrameworkScope) && underNodeModules(resolved) && installed.Version != "" {
			versions[installed.Name] = append(versions[installed.Name], installed.Version)
		}
		for _, name := range installed.runtimeDependencies() {
			queue = append(queue, pending{from: resolved, name: name})
		}
	}
	frameworks := make(map[string]string, len(versions))
	for name, copies := range versions {
		if version, ok := lowestPackageVersion(copies); ok {
			frameworks[name] = version
		}
	}
	return frameworks
}

// lowestPackageVersion is the lowest of the versions of the copies of one
// package the image holds: a framework floor holds only when every copy meets
// it. Two copies whose versions are not both semantic versions record nothing.
func lowestPackageVersion(versions []string) (string, bool) {
	lowest := versions[0]
	for _, version := range versions[1:] {
		if version == lowest {
			continue
		}
		if !semver.IsValid("v"+version) || !semver.IsValid("v"+lowest) {
			return "", false
		}
		if semver.Compare("v"+version, "v"+lowest) < 0 {
			lowest = version
		}
	}
	return lowest, true
}

// resolveInstalledPackage returns the real directory of package name as Node
// resolves it from dir: dir/node_modules/<name>, then each parent's, up to
// the workspace root. It returns "" when no copy is installed.
func resolveInstalledPackage(root, dir, name string) string {
	stop := ""
	if insideRoot(root, dir) {
		stop = filepath.Clean(root)
	}
	for current := filepath.Clean(dir); ; current = filepath.Dir(current) {
		candidate := filepath.Join(current, "node_modules", filepath.FromSlash(name))
		if info, err := os.Stat(filepath.Join(candidate, "package.json")); err == nil && !info.IsDir() {
			real, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				return ""
			}
			return real
		}
		if current == stop || current == filepath.Dir(current) {
			return ""
		}
	}
}

// underNodeModules reports whether a package's real directory is an installed
// copy rather than workspace source a link points to.
func underNodeModules(dir string) bool {
	return slices.Contains(strings.Split(filepath.ToSlash(dir), "/"), "node_modules")
}

// insideRoot reports whether dir is root or lies under it.
func insideRoot(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
