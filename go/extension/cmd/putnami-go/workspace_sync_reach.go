package main

import (
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The modules a module-mode `go mod tidy` reads, which bound the replaces sync
// writes.
//
// Go 1.17 prunes the module graph and loads it lazily: a module-mode command
// fetches the go.mod of each module its own go.mod requires, and the source of
// each module that provides a package it loads, and nothing else. A workspace
// module of the transitive require graph that is neither is never fetched and
// needs no replace. A replace of such a module states an edge no build reads:
// the workspace probe still reports it, as a module-graph edge, and an
// architecture contract that counts edges reads it as a dependency the code
// does not have. So sync writes a replace only for a workspace module the
// module requires or whose package tidy loads, and removes one it wrote
// earlier that is neither.
//
// The packages are the ones `go mod tidy` loads: every package of the module,
// tests included, and its tools; the packages they import, recursively, which
// form "all"; and the packages the tests of a package of "all" import, with
// what those import (go.dev/ref/mod#go-mod-tidy: "including tests in other
// modules"). The tests of a package only a test imports are not loaded. Each
// file is read under the rule of module_imports.go: every build configuration
// but `ignore` counts. Two things widen the walk where the tree cannot answer:
//
//   - a module the client generator writes into (goGeneratesClient) imports
//     the generated client's runtime packages, whether the client is built
//     yet or not;
//   - an imported package whose directory holds no Go file, such as a
//     generated package a fresh checkout does not have yet, stands for every
//     package of its module.
//
// When the answer is unknown, the reach is the transitive require graph, the
// closure sync wrote before it read imports, and no replace is removed: a file
// that does not parse, an unreadable directory, and a module whose go
// directive is older than 1.17 or missing, whose module graph Go neither
// prunes nor loads lazily.

// importReach is one module's walk over the workspace packages tidy loads.
type importReach struct {
	root     string
	self     *goWorkMember
	byModule map[string]*goWorkMember
	modules  []string // workspace module paths, for longest-prefix crediting
	fset     *token.FileSet

	reached map[string]bool // workspace modules a loaded package belongs to
	inAll   map[string]bool // packages of "all", whose tests are loaded too
	loaded  map[string]bool // packages loaded only for a test of "all"
	whole   map[string]bool // modules read in full, by phase
	runtime map[string]bool // modules whose generated client's runtime is queued

	all, tested []reachItem // the queues of the two phases
	complete    bool
}

// reachItem is one package path to read, or a whole module when whole is set.
type reachItem struct {
	path  string
	whole bool
}

// reachedWorkspaceModules returns the workspace modules, m excluded, whose
// go.mod or source a module-mode `go mod tidy` of m reads, and whether the
// answer is known. An unknown answer returns nil.
func reachedWorkspaceModules(root string, m *goWorkMember, byModule map[string]*goWorkMember) (map[string]bool, bool) {
	if !goPrunesModuleGraph(m.goVersion) {
		return nil, false
	}
	modules := make([]string, 0, len(byModule))
	for module := range byModule {
		modules = append(modules, module)
	}
	sort.Strings(modules)
	r := &importReach{
		root: root, self: m, byModule: byModule, modules: modules, fset: token.NewFileSet(),
		reached: map[string]bool{}, inAll: map[string]bool{}, loaded: map[string]bool{},
		whole: map[string]bool{}, runtime: map[string]bool{}, complete: true,
	}

	// The module's own packages, tests included, under the tidy rule: what
	// they import is in "all".
	scan := scanModuleImports(m.dir, m.module, m.ignores, modules)
	if !scan.complete {
		return nil, false
	}
	imported := make([]string, 0, len(scan.packages))
	for pkg := range scan.packages {
		imported = append(imported, pkg)
	}
	sort.Strings(imported)
	r.enqueue(true, imported...)
	r.enqueue(true, m.tools...)
	r.enqueueRuntime(m, true)

	// "all" first, so a package a test imports is loaded only when it is not
	// already in "all".
	for len(r.all) > 0 && r.complete {
		item := r.all[0]
		r.all = r.all[1:]
		r.read(item, true)
	}
	for len(r.tested) > 0 && r.complete {
		item := r.tested[0]
		r.tested = r.tested[1:]
		r.read(item, false)
	}
	if !r.complete {
		return nil, false
	}

	// Each module m's go.mod requires has its go.mod read by the module graph.
	for _, module := range workspaceRequires(m, byModule) {
		if module != m.module {
			r.reached[module] = true
		}
	}
	// A reached module that does not prune its own module graph has Go read
	// the go.mod of every module it requires, transitively.
	for _, module := range sortedSet(r.reached) {
		if dependency := byModule[module]; !goPrunesModuleGraph(dependency.goVersion) {
			for _, required := range workspaceRequireClosure(dependency, byModule) {
				if required != m.module {
					r.reached[required] = true
				}
			}
		}
	}
	return r.reached, true
}

// enqueue queues the package paths that belong to another workspace module,
// into "all" or as packages a test of "all" loads.
func (r *importReach) enqueue(inAll bool, paths ...string) {
	for _, pkg := range paths {
		module := longestModuleMatch(pkg, r.modules)
		if module == "" || module == r.self.module || r.inAll[pkg] {
			continue
		}
		if inAll {
			r.inAll[pkg] = true
			r.all = append(r.all, reachItem{path: pkg})
		} else if !r.loaded[pkg] {
			r.loaded[pkg] = true
			r.tested = append(r.tested, reachItem{path: pkg})
		}
	}
}

// enqueueModule queues every package of a workspace module.
func (r *importReach) enqueueModule(module string, inAll bool) {
	key := module + "\x00" + strconv.FormatBool(inAll)
	if _, ok := r.byModule[module]; !ok || module == r.self.module || r.whole[key] {
		return
	}
	r.whole[key] = true
	item := reachItem{path: module, whole: true}
	if inAll {
		r.all = append(r.all, item)
	} else {
		r.tested = append(r.tested, item)
	}
}

// enqueueRuntime queues the runtime packages of the client the generator
// writes into the member, when it writes one.
func (r *importReach) enqueueRuntime(member *goWorkMember, inAll bool) {
	key := member.module + "\x00" + strconv.FormatBool(inAll)
	if r.runtime[key] || !goGeneratesClient(r.root, member.rel) {
		return
	}
	r.runtime[key] = true
	r.enqueue(inAll, goGeneratedClientRuntime...)
}

// read reads one queued item. A package of "all" has its tests read too, and
// what they import is loaded; any other package has only its non-test files
// read. A package with no Go file stands for its whole module.
func (r *importReach) read(item reachItem, inAll bool) {
	module := longestModuleMatch(item.path, r.modules)
	if item.whole {
		module = item.path
	}
	member := r.byModule[module]
	r.reached[module] = true
	r.enqueueRuntime(member, inAll)
	if item.whole {
		r.readModule(member, inAll)
		return
	}
	dir, ok := member.dir, true
	if item.path != module {
		dir, ok = ownPackageDir(member.dir, strings.TrimPrefix(item.path, module+"/"))
	}
	if !ok || !r.readPackageDir(dir, inAll) {
		r.enqueueModule(module, inAll)
	}
}

// readPackageDir reads the Go files of one package directory, its tests only
// for a package of "all", and reports whether it held a non-test Go file.
func (r *importReach) readPackageDir(dir string, inAll bool) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			r.complete = false
		}
		return false
	}
	found := false
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || skipGoFile(name) {
			continue
		}
		test := strings.HasSuffix(name, "_test.go")
		if test && !inAll {
			continue
		}
		found = found || !test
		r.readFile(filepath.Join(dir, name), inAll && !test)
	}
	return found
}

// readModule reads every package of a workspace module under the walk rule of
// the module's own scan.
func (r *importReach) readModule(member *goWorkMember, inAll bool) {
	ignored := newGoIgnoreRule(member.ignores)
	err := filepath.WalkDir(member.dir, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			r.complete = false
			return nil
		}
		if entry.IsDir() {
			return skipGoDirectory(current, member.dir, entry.Name(), ignored)
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || skipGoFile(name) {
			return nil
		}
		test := strings.HasSuffix(name, "_test.go")
		if !test || inAll {
			r.readFile(current, inAll && !test)
		}
		return nil
	})
	if err != nil {
		r.complete = false
	}
}

// readFile queues the imports of one Go file, into "all" or as packages a
// test loads; a file that does not parse leaves the answer unknown.
func (r *importReach) readFile(file string, inAll bool) {
	imports, ok := goFileImports(r.fset, file)
	if !ok {
		r.complete = false
		return
	}
	r.enqueue(inAll, imports...)
}

// goPrunesModuleGraph reports that a go directive of this version prunes the
// module graph (Go 1.17 and later). A missing directive means Go 1.16.
func goPrunesModuleGraph(version string) bool {
	major, minor, _ := strings.Cut(version, ".")
	if end := strings.IndexFunc(minor, func(c rune) bool { return c < '0' || c > '9' }); end >= 0 {
		minor = minor[:end]
	}
	majorN, err := strconv.Atoi(major)
	if err != nil {
		return false
	}
	minorN, err := strconv.Atoi(minor)
	if err != nil {
		return false
	}
	return majorN > 1 || (majorN == 1 && minorN >= 17)
}

// workspaceRequireClosure returns the workspace modules in m's transitive
// require graph, m excluded, sorted.
func workspaceRequireClosure(m *goWorkMember, byModule map[string]*goWorkMember) []string {
	visited := map[string]bool{m.module: true}
	queue := workspaceRequires(m, byModule)
	var closure []string
	for len(queue) > 0 {
		mod := queue[0]
		queue = queue[1:]
		if visited[mod] {
			continue
		}
		visited[mod] = true
		closure = append(closure, mod)
		queue = append(queue, workspaceRequires(byModule[mod], byModule)...)
	}
	sort.Strings(closure)
	return closure
}

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
